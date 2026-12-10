package com.verba.interpretation.ui

import android.app.Application
import androidx.lifecycle.AndroidViewModel
import androidx.lifecycle.viewModelScope
import com.verba.interpretation.audio.CaptureResult
import com.verba.interpretation.cloud.CloudApi
import com.verba.interpretation.cloud.CloudEndpointSettings
import com.verba.interpretation.cloud.CloudSessionFailureCode
import com.verba.interpretation.cloud.KeystoreTokenStore
import com.verba.interpretation.cloud.SharedPreferencesInstallationIdStore
import com.verba.interpretation.cloud.TranslationSessionCoordinator
import com.verba.interpretation.cloud.TranslationSessionCoordinator.OpenHandle
import com.verba.interpretation.cloud.TranslationSessionGrant
import com.verba.interpretation.audio.PlaybackRoute
import com.verba.interpretation.protocol.AgentEvent
import com.verba.interpretation.history.LocalHistoryRepository
import com.verba.interpretation.history.LocalHistorySaveController
import com.verba.interpretation.history.LocalHistoryTurnOwnership
import com.verba.interpretation.history.LocalHistoryTurnSaver
import com.verba.interpretation.protocol.TranslationSessionEndReason
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.launch

class InterpretationViewModel @JvmOverloads constructor(
    application: Application,
    private val runtime: FaceToFaceRuntime = AndroidFaceToFaceRuntime(application),
    cloudSessionCoordinator: TranslationSessionCoordinator? = null,
    historySaver: LocalHistoryTurnSaver? = null,
) : AndroidViewModel(application) {
    private val mutableState = MutableStateFlow(InterpretationUiState())
    val state: StateFlow<InterpretationUiState> = mutableState.asStateFlow()
    private val cloudSessions = cloudSessionCoordinator ?: TranslationSessionCoordinator(
        CloudApi(CloudEndpointSettings(application), KeystoreTokenStore(application), SharedPreferencesInstallationIdStore(application)),
        viewModelScope,
    )
    private val mutableCloudSessionCloseFailure = MutableStateFlow<CloudSessionFailureCode?>(null)
    val cloudSessionCloseFailure: StateFlow<CloudSessionFailureCode?> = mutableCloudSessionCloseFailure.asStateFlow()
    private val sessions = TurnSessionCoordinator<FaceToFaceSocket>()
    private val history by lazy { LocalHistoryRepository.create(application) }
    private val localHistory = LocalHistorySaveController(
        historySaver ?: LocalHistoryTurnSaver { history.recordCompletedTurn(it) },
        accountEpoch = { userId -> if (historySaver == null) LocalHistoryRepository.captureAccountEpoch(application, userId) else 0L },
    )
    private val completedTransports = mutableSetOf<Long>()
    private var transcriptAccount: String? = null
    private val localTurnOwnership = mutableMapOf<Long, LocalHistoryTurnOwnership>()
    private val actionLock = Any()
    private var cloudGrant: TranslationSessionGrant? = null
    private var pendingGrantOpen: OpenHandle? = null
    private var operationGeneration = 0L
    private var nextTurnId = 1L

    init {
        observeInterpretationCloudSessionFailures(
            cloudSessions.endFailures,
            viewModelScope,
            mutableCloudSessionCloseFailure,
        )
        viewModelScope.launch {
            localHistory.state.collect { saveState ->
                mutableState.update { it.copy(localHistorySave = saveState) }
            }
        }
    }

    fun setLanguages(sourceLanguage: String, targetLanguage: String) {
        if (mutableState.value.phase != SessionPhase.IDLE || !supportsTranslationPair(sourceLanguage, targetLanguage)) return
        mutableState.update { it.copy(sourceLanguage = sourceLanguage, targetLanguage = targetLanguage) }
    }

    fun swapLanguages() {
        val snapshot = mutableState.value
        setLanguages(snapshot.targetLanguage, snapshot.sourceLanguage)
    }

    fun setRoute(route: PlaybackRoute) { mutableState.update { it.copy(route = route) } }

    fun start() = synchronized(actionLock) {
        if (mutableState.value.phase != SessionPhase.IDLE) return
        viewModelScope.launch {
            val userId = cloudGrant?.userId
            if (userId != null && history.quotaExceeded(userId)) {
                mutableState.update { it.copy(error = "历史记录已达上限，请先在历史页删除记录后继续。") }
                return@launch
            }
            mutableState.update { it.copy(phase = SessionPhase.STARTING, turns = emptyList(), error = null, sessionEndReason = null, localHistorySave = localHistory.state.value) }
            openTurn(isResume = false)
        }
        Unit
    }

    fun pause() {
        if (mutableState.value.phase != SessionPhase.RUNNING && mutableState.value.phase != SessionPhase.STARTING) return
        runtime.stopCapture()
        sessions.pauseAndFinishSessions().forEach { it.finish() }
        localHistory.pauseConversation()
        mutableState.update { it.copy(phase = SessionPhase.PAUSED, localHistorySave = localHistory.state.value) }
    }

    fun resume() {
        if (mutableState.value.phase != SessionPhase.PAUSED) return
        localHistory.resumeConversation()
        mutableState.update { it.copy(phase = SessionPhase.STARTING, error = null, localHistorySave = localHistory.state.value) }
        val grant = cloudGrant ?: run {
            fail("云端翻译会话已失效，请重新开始。")
            return
        }
        openTurn(isResume = true, grant = grant)
    }

    fun finish() {
        val phase = mutableState.value.phase
        if (phase == SessionPhase.IDLE || phase == SessionPhase.STOPPING) return
        runtime.stopCapture()
        mutableState.update { it.copy(phase = SessionPhase.STOPPING) }
        sessions.stopAndFinishSessions().forEach { it.finish() }
        becomeIdleIfDrained()
    }

    fun newConversation() = synchronized(actionLock) {
        cancel()
        mutableState.update { it.copy(turns = emptyList()) }
    }

    fun clearError() {
        cancel()
    }

    fun cancel() = synchronized(actionLock) {
        invalidatePendingGrantOpen()
        runtime.stopCapture()
        cancelAllSessions()
        endCloudSession()
        runtime.stopPlayback()
        localHistory.endConversation()
        localTurnOwnership.clear()
        mutableState.update { it.copy(phase = SessionPhase.IDLE, error = null, sessionEndReason = null, localHistorySave = localHistory.state.value) }
    }

    fun microphonePermissionDenied() {
        fail("未授予麦克风权限。")
    }

    private fun startMicrophone(isResume: Boolean) {
        when (val result = runtime.startCapture(
            onPacket = { packet ->
                if (!sessions.sendToActive { it.sendAudio(packet) }) {
                    fail("音频包无法发送，连接尚未就绪或已断开。")
                }
            },
            onError = ::fail,
            onLevel = {},
        )) {
            CaptureResult.Started -> Unit
            CaptureResult.AlreadyRunning -> fail("麦克风已在录音。")
            CaptureResult.Stopped -> fail(if (isResume) "麦克风无法恢复。" else "麦克风未启动。")
            is CaptureResult.Error -> fail(result.message)
        }
    }

    /** Creates and starts the replacement before atomically routing input to it and finishing the old Turn. */
    private fun openTurn(isResume: Boolean, grant: TranslationSessionGrant? = null) {
        val existing = grant ?: cloudGrant
        if (existing != null) {
            startTurn(isResume, existing)
            return
        }
        if (pendingGrantOpen != null) return
        val generation = operationGeneration
        pendingGrantOpen = cloudSessions.open(
            onGranted = { created -> synchronized(actionLock) {
                pendingGrantOpen = null
                if (generation != operationGeneration || mutableState.value.phase != SessionPhase.STARTING) {
                    cloudSessions.end(created.sessionId)
                    return@synchronized
                }
                cloudGrant = created
                startTurn(isResume, created)
            } },
            onFailure = { message -> synchronized(actionLock) {
                pendingGrantOpen = null
                if (generation == operationGeneration) fail(message)
            } },
        )
    }

    private fun startTurn(isResume: Boolean, grant: TranslationSessionGrant) {
        if (mutableState.value.phase != SessionPhase.STARTING) {
            cloudSessions.end(grant.sessionId)
            if (cloudGrant?.sessionId == grant.sessionId) cloudGrant = null
            return
        }
        if (localHistory.currentConversation()?.userId != grant.userId) {
            localHistory.startConversation(grant.userId, "solo")
        }
        val snapshot = mutableState.value
        val turn = SubtitleTurn(nextTurnId++, snapshot.sourceLanguage, snapshot.targetLanguage)
        lateinit var socket: FaceToFaceSocket
        socket = runtime.createSocket(
            onEvent = { event -> handleEvent(turn.id, event) },
            onTts = { pcm, _, _ -> playQueued(sessions.offerTts(turn.id, pcm)) },
            onFailure = { message -> handleSessionFailure(turn.id, message) },
        )
        sessions.add(turn.id, socket)
        localHistory.bindTurn(turn.id.toString())?.let { ownership -> localTurnOwnership[turn.id] = ownership }
        mutableState.update { it.copy(turns = it.turns + turn) }
        if (!socket.start(snapshot.sourceLanguage, snapshot.targetLanguage, grant)) {
            socket.cancel()
            fail("无法创建翻译会话。")
            return
        }
        val activation = sessions.activate(turn.id) ?: run {
            socket.cancel()
            return
        }
        activation.previous?.finish()
        if (activation.ready) markRunningIfStarting()
        startMicrophone(isResume)
    }

    private fun handleEvent(turnId: Long, event: AgentEvent): Unit = synchronized(actionLock) {
        if (!sessions.contains(turnId)) return
        when (event) {
            AgentEvent.Ready -> if (sessions.markReady(turnId)) markRunningIfStarting()
            is AgentEvent.DetectedLanguage, is AgentEvent.TtsSegment -> Unit
            is AgentEvent.TurnCompleted -> synchronized(actionLock) {
                val turn = mutableState.value.turns.firstOrNull { it.id == turnId } ?: return
                val ownership = localTurnOwnership[turnId] ?: return
                completedTransports += turnId
                localHistory.saveTurn(ownership.copy(turnId = "${ownership.turnId}:${event.completionId}"),
                    turn.sourceLanguage, turn.targetLanguage, event.sourceText, event.translatedText, System.currentTimeMillis())
            }
            AgentEvent.Finished -> {
                captureCompletedTurn(turnId)
                markTurnFinished(turnId)
                playQueued(sessions.sessionFinished(turnId))
                becomeIdleIfDrained()
            }
            is AgentEvent.Subtitle -> mutableState.update { current ->
                current.copy(turns = current.turns.map { turn ->
                    if (turn.id == turnId) turn.withSubtitle(event.kind.toSubtitleKind(), event.text) else turn
                })
            }
            is AgentEvent.SessionTerminated -> terminateSession(event.reason)
            is AgentEvent.Error -> handleSessionFailure(turnId, "${event.code}: ${event.message}")
        }
    }

    private fun playQueued(first: TurnSessionCoordinator.Playback?) {
        var playback = first
        while (playback != null) {
            val result = runtime.play(playback.pcm, mutableState.value.route)
            if (result.isFailure) {
                fail(result.exceptionOrNull()?.message ?: "TTS 播放失败。")
                return
            }
            playback = sessions.playbackFinished()
        }
        becomeIdleIfDrained()
    }

    private fun handleSessionFailure(turnId: Long, message: String): Unit = synchronized(actionLock) {
        if (sessions.isActive(turnId)) {
            fail(message)
            return
        }
        markTurnFinished(turnId)
        playQueued(sessions.sessionFinished(turnId))
        becomeIdleIfDrained()
    }

    private fun markRunningIfStarting() {
        mutableState.update {
            it.copy(phase = if (it.phase == SessionPhase.STARTING) SessionPhase.RUNNING else it.phase)
        }
    }

    fun isAccountBound(userId: String): Boolean = synchronized(actionLock) { transcriptAccount == userId }

    fun bindAccount(userId: String?) = synchronized(actionLock) {
        if (transcriptAccount != userId) {
            cancel()
            mutableState.update { it.copy(turns = emptyList()) }
            completedTransports.clear()
            transcriptAccount = userId
        }
    }

    fun saveCurrentToHistory() = synchronized(actionLock) {
        mutableState.value.turns.filter { it.finished }.forEach { captureCompletedTurn(it.id) }
        localHistory.retryFailed()
        localHistory.explainIfNoCompletedContent()
    }

    fun retryHistorySave() { localHistory.retryFailed() }

    private fun captureCompletedTurn(turnId: Long) {
        if (turnId in completedTransports) return
        val turn = mutableState.value.turns.firstOrNull { it.id == turnId } ?: return
        val sourceText = turn.sourceFinals.joinToString(" ").trim()
        val translatedText = turn.translationFinals.joinToString(" ").trim()
        if (sourceText.isBlank() || translatedText.isBlank()) return
        val ownership = localTurnOwnership[turnId] ?: return
        localHistory.saveTurn(
            ownership,
            turn.sourceLanguage,
            turn.targetLanguage,
            sourceText,
            translatedText,
            System.currentTimeMillis(),
        )
        mutableState.update { it.copy(localHistorySave = localHistory.state.value) }
    }

    private fun markTurnFinished(turnId: Long) {
        mutableState.update { current ->
            current.copy(turns = current.turns.map { if (it.id == turnId) it.copy(finished = true) else it })
        }
    }

    private fun becomeIdleIfDrained() {
        if (!sessions.canBecomeIdle()) return
        if (mutableState.value.phase == SessionPhase.STOPPING) localHistory.finishConversation()
        runtime.stopPlayback()
        mutableState.update { current ->
            if (current.phase == SessionPhase.STOPPING) current.copy(phase = SessionPhase.IDLE) else current
        }
        endCloudSession()
    }

    private fun terminateSession(reason: TranslationSessionEndReason) = synchronized(actionLock) {
        if (mutableState.value.sessionEndReason != null) return
        invalidatePendingGrantOpen()
        runtime.stopCapture()
        cancelAllSessions()
        endCloudSession()
        runtime.stopPlayback()
        mutableState.update { it.withTerminatedSession(reason) }
    }

    private fun fail(message: String) = synchronized(actionLock) {
        if (mutableState.value.sessionEndReason != null) return
        invalidatePendingGrantOpen()
        runtime.stopCapture()
        cancelAllSessions()
        endCloudSession()
        runtime.stopPlayback()
        localHistory.endConversation()
        localTurnOwnership.clear()
        mutableState.update { it.copy(phase = SessionPhase.ERROR, error = message, sessionEndReason = null, localHistorySave = localHistory.state.value) }
    }

    private fun cancelAllSessions() {
        sessions.cancelAll().forEach { it.cancel() }
    }

    private fun invalidatePendingGrantOpen() {
        operationGeneration += 1
        pendingGrantOpen?.cancel()
        pendingGrantOpen = null
    }

    private fun endCloudSession() {
        val sessionId = cloudGrant?.sessionId
        cloudGrant = null
        cloudSessions.end(sessionId)
    }

    override fun onCleared() {
        cancel()
        super.onCleared()
    }
}

private fun AgentEvent.Subtitle.Kind.toSubtitleKind(): SubtitleKind = when (this) {
    AgentEvent.Subtitle.Kind.SOURCE_PARTIAL -> SubtitleKind.SOURCE_PARTIAL
    AgentEvent.Subtitle.Kind.SOURCE_FINAL -> SubtitleKind.SOURCE_FINAL
    AgentEvent.Subtitle.Kind.TRANSLATION_PARTIAL -> SubtitleKind.TRANSLATION_PARTIAL
    AgentEvent.Subtitle.Kind.TRANSLATION_FINAL -> SubtitleKind.TRANSLATION_FINAL
}
