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
import com.verba.interpretation.protocol.AgentEvent
import com.verba.interpretation.history.LocalHistoryRepository
import com.verba.interpretation.history.LocalHistorySaveController
import com.verba.interpretation.history.LocalHistoryTurnOwnership
import com.verba.interpretation.history.LocalHistoryTurnSaver
import com.verba.interpretation.protocol.TranslationSessionEndReason
import java.util.concurrent.Executors
import java.util.concurrent.atomic.AtomicLong
import kotlinx.coroutines.Job
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.launch
import kotlinx.coroutines.delay

class FaceToFaceViewModel @JvmOverloads constructor(
    application: Application,
    private val runtime: FaceToFaceRuntime = AndroidFaceToFaceRuntime(application),
    cloudSessionCoordinator: TranslationSessionCoordinator? = null,
    historySaver: LocalHistoryTurnSaver? = null,
    private val playbackExecutor: java.util.concurrent.ExecutorService = Executors.newSingleThreadExecutor { task ->
        Thread(task, "verba-face-tts").apply { isDaemon = true }
    },
    /** Serializes capture/socket I/O side effects off actionLock so the playback pump
     *  is never starved by a slow stopCapture (AudioRecord release can join ~1s). */
    private val effectsExecutor: java.util.concurrent.ExecutorService = Executors.newSingleThreadExecutor { task ->
        Thread(task, "verba-face-effects").apply { isDaemon = true }
    },
) : AndroidViewModel(application) {
    internal val microphonePermissionPolicy = MicrophonePermissionPolicy()
    private val coordinator = FaceToFaceCoordinator<FaceToFaceSocket>()
    private val mutableState = MutableStateFlow(coordinator.state())
    val state: StateFlow<FaceToFaceState> = mutableState.asStateFlow()
    private val cloudSessions = cloudSessionCoordinator ?: TranslationSessionCoordinator(
        CloudApi(CloudEndpointSettings(application), KeystoreTokenStore(application), SharedPreferencesInstallationIdStore(application)),
        viewModelScope,
    )
    private val mutableCloudSessionCloseFailure = MutableStateFlow<CloudSessionFailureCode?>(null)
    val cloudSessionCloseFailure: StateFlow<CloudSessionFailureCode?> = mutableCloudSessionCloseFailure.asStateFlow()
    private val actionLock = Any()
    private val localHistory = LocalHistorySaveController(
        historySaver ?: LocalHistoryRepository.create(application).let { history -> LocalHistoryTurnSaver { history.recordCompletedTurn(it) } },
        accountEpoch = { userId -> if (historySaver == null) LocalHistoryRepository.captureAccountEpoch(application, userId) else 0L },
    )
    private val completedTransports = mutableSetOf<Long>()
    private val terminalTransports = mutableSetOf<Long>()
    private var transcriptAccount: String? = null
    private val localTurnOwnership = mutableMapOf<Long, LocalHistoryTurnOwnership>()
    private val playbackGeneration = AtomicLong()
    private val captureGeneration = AtomicLong()
    private var autoRunning = false
    private var timerJob: Job? = null
    private var cloudGrant: TranslationSessionGrant? = null
    private var pendingGrantOpen: OpenHandle? = null
    private var operationGeneration = 0L
    private var nextTurnId = 1L
    private val connectingTurns = mutableSetOf<Long>()
    @Volatile private var captureRunning = false

    init {
        observeFaceToFaceCloudSessionFailures(
            cloudSessions.endFailures,
            viewModelScope,
            mutableCloudSessionCloseFailure,
        )
        viewModelScope.launch {
            localHistory.state.collect { saveState ->
                synchronized(actionLock) { publishState() }
            }
        }
    }

    fun setMode(mode: FaceToFaceMode) = synchronized(actionLock) {
        if (pendingGrantOpen == null && connectingTurns.isEmpty() && coordinator.setMode(mode)) publishState()
    }

    fun setView(view: FaceToFaceView) = synchronized(actionLock) {
        invalidatePendingGrantOpen()
        val transition = coordinator.setView(view)
        if (transition.accepted) {
            if (transition.stopCapture) autoRunning = false
            applyTransition(transition)
        } else publishState()
    }

    fun setLanguages(leftLanguage: String, rightLanguage: String) = synchronized(actionLock) {
        if (pendingGrantOpen == null && connectingTurns.isEmpty() && coordinator.setLanguages(leftLanguage, rightLanguage)) publishState()
    }

    fun swapLanguages() = synchronized(actionLock) {
        val state = coordinator.state()
        if (pendingGrantOpen == null && connectingTurns.isEmpty() && coordinator.setLanguages(state.rightLanguage, state.leftLanguage)) publishState()
    }

    fun manualPress(side: FaceToFaceSide) = startWithCloudGrant(
        side = side,
        canStart = {
            val state = coordinator.state()
            state.mode == FaceToFaceMode.MANUAL &&
                state.phase in setOf(FaceToFacePhase.IDLE, FaceToFacePhase.PROCESSING) &&
                !state.captureActive
        },
    ) { created -> applyTransition(coordinator.manualPress(created.turnId, side, created.socket)) }

    fun manualRelease() = synchronized(actionLock) {
        invalidatePendingGrantOpen()
        val transition = coordinator.endManualInput()
        applyTransition(transition)
        if (transition.accepted && transition.cancelSessions.isNotEmpty()) endCloudSession()
    }

    fun isAccountBound(userId: String): Boolean = synchronized(actionLock) { transcriptAccount == userId }

    fun bindAccount(userId: String?) = synchronized(actionLock) {
        if (transcriptAccount != userId) {
            cancel()
            coordinator.clearTranscript()
            completedTransports.clear()
            terminalTransports.clear()
            transcriptAccount = userId
            publishState()
        }
    }

    fun saveCurrentToHistory() = synchronized(actionLock) {
        coordinator.state().turns.filter { it.finished }.forEach { captureCompletedTurn(it.id) }
        localHistory.retryFailed()
        localHistory.explainIfNoCompletedContent()
        publishState()
    }

    fun retryHistorySave() { localHistory.retryFailed() }

    /** Pointer cancellation must discard only the pressed, unfinished manual turn. */
    fun manualCancel() = synchronized(actionLock) {
        invalidatePendingGrantOpen()
        val transition = coordinator.cancelManualInput()
        applyTransition(transition)
        if (transition.accepted && transition.closeCloudSession) endCloudSession()
    }

    /** Switches from manual only after the permission intent has completed successfully. */
    fun enableAndStartAuto() = synchronized(actionLock) {
        if (coordinator.state().mode != FaceToFaceMode.MANUAL || coordinator.state().phase != FaceToFacePhase.IDLE) return
        if (coordinator.setMode(FaceToFaceMode.AUTO)) publishState()
        startAuto()
    }

    fun startAuto() = startWithCloudGrant(
        side = FaceToFaceSide.LEFT,
        canStart = { coordinator.state().mode == FaceToFaceMode.AUTO && coordinator.state().phase == FaceToFacePhase.IDLE },
    ) { created ->
        val transition = coordinator.startAuto(created.turnId, created.socket)
        if (transition.accepted) autoRunning = true
        applyTransition(transition)
    }

    // Continuous translation keeps an explicit active side and supports takeover.
    fun pressRightAuto() {
        if (!coordinator.state().automaticLanguageDetection) switchAuto(FaceToFaceSide.RIGHT)
    }

    fun releaseRightAuto() {
        if (!coordinator.state().automaticLanguageDetection) switchAuto(FaceToFaceSide.LEFT)
    }

    fun cancelRightAuto() {
        if (coordinator.state().automaticLanguageDetection) return
        startWithCloudGrant(
            side = FaceToFaceSide.LEFT,
            canStart = {
                val snapshot = coordinator.state()
                snapshot.mode == FaceToFaceMode.AUTO && snapshot.phase == FaceToFacePhase.LISTENING &&
                    snapshot.captureActive && snapshot.activeSide == FaceToFaceSide.RIGHT
            },
        ) { created -> applyTransition(coordinator.cancelAutoTakeover(created.turnId, created.socket)) }
    }

    fun pauseAuto() = synchronized(actionLock) {
        autoRunning = false
        invalidatePendingGrantOpen()
        applyTransition(coordinator.pauseAuto())
    }

    fun resumeAuto() = startWithCloudGrant(
        side = FaceToFaceSide.LEFT,
        canStart = { coordinator.state().mode == FaceToFaceMode.AUTO && coordinator.state().phase == FaceToFacePhase.PAUSED },
    ) { created ->
        val transition = coordinator.resumeAuto(created.turnId, created.socket)
        if (transition.accepted) autoRunning = true
        applyTransition(transition)
    }

    fun stopAuto() = synchronized(actionLock) {
        autoRunning = false
        localHistory.finishConversation()
        invalidatePendingGrantOpen()
        applyTransition(coordinator.stopAuto())
        closeCloudSessionIfDrained()
    }

    fun runMicrophoneAction(action: MicrophonePermissionAction) {
        when (action) {
            is MicrophonePermissionAction.Manual -> manualPress(action.side)
            MicrophonePermissionAction.ContinuousEnable -> enableAndStartAuto()
            MicrophonePermissionAction.ContinuousStart -> startAuto()
            MicrophonePermissionAction.ContinuousResume -> resumeAuto()
            MicrophonePermissionAction.ContinuousTakeover -> pressRightAuto()
        }
    }

    fun microphonePermissionResult(granted: Boolean) {
        val result = microphonePermissionPolicy.consumeResult(granted) ?: return
        if (result.granted) runMicrophoneAction(result.action) else microphonePermissionDenied()
    }

    fun microphonePermissionDenied() = fail("未授予麦克风权限。")

    fun newConversation() = synchronized(actionLock) {
        cancel()
        coordinator.clearTranscript()
        completedTransports.clear()
        terminalTransports.clear()
        publishState()
    }

    fun clearError() = synchronized(actionLock) {
        coordinator.clearError()
        publishState()
    }

    /** Navigation, ON_STOP and fatal errors discard all background work instead of draining it. */
    fun cancel() = synchronized(actionLock) {
        autoRunning = false
        invalidatePendingGrantOpen()
        playbackGeneration.incrementAndGet()
        connectingTurns.clear()
        applyTransition(coordinator.cancelAll())
        localHistory.endConversation()
        localTurnOwnership.clear()
        endCloudSession()
        runtime.stopPlayback()
    }

    private fun switchAuto(side: FaceToFaceSide) = startWithCloudGrant(
        side = side,
        canStart = {
            val snapshot = coordinator.state()
            snapshot.mode == FaceToFaceMode.AUTO && snapshot.phase == FaceToFacePhase.LISTENING &&
                snapshot.captureActive && snapshot.activeSide != side
        },
    ) { created -> applyTransition(coordinator.switchAuto(created.turnId, side, created.socket)) }

    private data class CreatedSession(val turnId: Long, val side: FaceToFaceSide, val socket: FaceToFaceSocket)

    private fun startWithCloudGrant(
        side: FaceToFaceSide,
        canStart: () -> Boolean,
        onCreated: (CreatedSession) -> Unit,
    ) = synchronized(actionLock) {
        if (!canStart()) return
        val existing = cloudGrant
        if (existing != null) {
            if (canStart()) createAndStart(side, existing, onCreated)
            return
        }
        if (pendingGrantOpen != null) return
        val generation = operationGeneration
        var completed = false
        val handle = cloudSessions.open(
            onGranted = { grant -> synchronized(actionLock) {
                completed = true
                if (generation != operationGeneration) {
                    cloudSessions.end(grant.sessionId)
                    return@synchronized
                }
                pendingGrantOpen = null
                if (!canStart()) {
                    cloudSessions.end(grant.sessionId)
                    return@synchronized
                }
                cloudGrant = grant
                createAndStart(side, grant, onCreated)
            } },
            onFailure = { message -> synchronized(actionLock) {
                completed = true
                if (generation == operationGeneration) {
                    pendingGrantOpen = null
                    fail(message)
                }
            } },
        )
        if (!completed) pendingGrantOpen = handle
        publishState()
    }

    private fun createAndStart(side: FaceToFaceSide, grant: TranslationSessionGrant, onCreated: (CreatedSession) -> Unit) {
        val created = createSession(side)
        if (startSocket(created, grant)) {
            localHistory.bindTurn(created.turnId.toString())?.let { localTurnOwnership[created.turnId] = it }
            onCreated(created)
        } else created.socket.cancel()
    }

    private fun createSession(side: FaceToFaceSide): CreatedSession {
        val turnId = nextTurnId++
        val userId = cloudGrant?.userId
        if (userId != null && localHistory.currentConversation()?.userId != userId) {
            localHistory.startConversation(userId, "face_to_face")
            localTurnOwnership.clear()
        }
        val segmentTurns = mutableMapOf<Long, Long>()
        fun logicalTurnId(segmentId: Long?): Long {
            if (segmentId == null) return turnId
            return segmentTurns.getOrPut(segmentId) {
                if (segmentId == 1L) turnId else nextTurnId++
            }
        }
        lateinit var socket: FaceToFaceSocket
        socket = runtime.createSocket(
            onEvent = { event -> synchronized(actionLock) {
                handleEvent(logicalTurnId(event.segmentIdOrNull()), event, socket)
            } },
            onTts = { pcm, segmentId, _ -> synchronized(actionLock) {
                queuePlayback(coordinator.offerTts(logicalTurnId(segmentId), pcm))
                publishState()
            } },
            onFailure = { message -> synchronized(actionLock) { handleSessionFailure(turnId, message) } },
        )
        return CreatedSession(turnId, side, socket)
    }

    private fun startSocket(created: CreatedSession, grant: TranslationSessionGrant): Boolean {
        val state = coordinator.state()
        val source = if (created.side == FaceToFaceSide.LEFT) state.leftLanguage else state.rightLanguage
        val target = if (created.side == FaceToFaceSide.LEFT) state.rightLanguage else state.leftLanguage
        connectingTurns += created.turnId
        if (created.socket.start(source, target, grant)) return true
        connectingTurns -= created.turnId
        fail("无法创建翻译会话。")
        return false
    }

    private fun applyTransition(transition: FaceToFaceCoordinator.Transition<FaceToFaceSocket>) {
        val captureEpoch = if (transition.startCapture || transition.stopCapture) captureGeneration.incrementAndGet() else captureGeneration.get()
        if (transition.cancelTimer) {
            timerJob?.cancel()
            timerJob = null
        }
        transition.timer?.let(::scheduleTimer)
        if (transition.closeCloudSession) endCloudSession()
        publishState()
        // Socket/capture I/O can block (AudioRecord join, websocket teardown). Keeping it
        // under actionLock starves the playback pump between chunks and audibly stalls TTS.
        effectsExecutor.execute {
            // Segment boundaries must stop the microphone before Finish so a frame from
            // the next speaker cannot be queued on the direction that just completed.
            if (transition.stopCapture) {
                runtime.stopCapture()
                captureRunning = false
            }
            transition.cancelSessions.forEach { it.cancel() }
            transition.finishSessions.forEach { it.finish() }
            if (transition.startCapture && captureGeneration.get() == captureEpoch && coordinator.state().captureActive) {
                startCapture(captureEpoch)
            }
            synchronized(actionLock) { publishState() }
        }
    }

    private fun startCapture(epoch: Long) {
        val result = runtime.startCapture(
            onPacket = { packet ->
                // During AUTO side hand-off an outgoing turn may close between this 80 ms
                // capture frame and its terminal callback. That tail frame is not an audio
                // fault; drop it and let the socket terminal event settle the turn.
                synchronized(actionLock) {
                    if (captureGeneration.get() == epoch) coordinator.sendToActive { it.sendAudio(packet) }
                }
            },
            onError = { message ->
                synchronized(actionLock) {
                    if (captureGeneration.get() == epoch) fail(message)
                }
            },
            onLevel = { level ->
                synchronized(actionLock) {
                    if (captureGeneration.get() == epoch && coordinator.updateCaptureLevel(level)) publishState()
                }
            },
        )
        synchronized(actionLock) {
            if (captureGeneration.get() != epoch) return
            when (result) {
                CaptureResult.Started -> captureRunning = true
                CaptureResult.AlreadyRunning -> fail("麦克风已在录音。")
                CaptureResult.Stopped -> fail("麦克风未启动。")
                is CaptureResult.Error -> fail(result.message)
            }
        }
    }

    private fun scheduleTimer(intent: FaceToFaceCoordinator.TimerIntent) {
        timerJob?.cancel()
        timerJob = viewModelScope.launch {
            delay(intent.delayMillis)
            synchronized(actionLock) { applyTransition(coordinator.endManualInput(intent.turnId)) }
        }
    }

    private fun handleEvent(turnId: Long, event: AgentEvent, socket: FaceToFaceSocket?) {
        when (event) {
            AgentEvent.Ready -> {
                connectingTurns -= turnId
                publishState()
            }
            is AgentEvent.DetectedLanguage -> {
                // A segmented provider event names a logical segment. It is never
                // inferred from subtitle text; one transport can create many turns.
                val transport = socket ?: return
                val isNewSegment = !coordinator.containsTurn(turnId)
                if (isNewSegment && !coordinator.beginContinuousAutoSegment(turnId, transport)) return
                if (isNewSegment) {
                    localHistory.bindTurn(turnId.toString())?.let { localTurnOwnership[turnId] = it }
                }
                nextTurnId = maxOf(nextTurnId, turnId + 1)
                if (!coordinator.resolveAutoDirection(turnId, event.language, event.targetLanguage)) {
                    runtime.stopCapture()
                    captureRunning = false
                }
                publishState()
            }
            AgentEvent.Finished -> {
                val beforeFinish = coordinator.state()
                if (autoRunning && beforeFinish.captureActive && beforeFinish.activeTurnId == turnId &&
                    beforeFinish.activeSide == FaceToFaceSide.LEFT
                ) {
                    fail("翻译连接提前结束，请重新开始。")
                    return
                }
                connectingTurns -= turnId
                terminalTransports += turnId
                // A continuous transport owns many logical turns. They are persisted
                // only at their final-pair boundary, never again at transport finish.
                val work = coordinator.transportFinished(socket ?: return)
                captureCompletedTurn(turnId)
                queuePlayback(work)
                closeCloudSessionIfDrained()
                publishState()
            }
            is AgentEvent.TtsSegment -> {
                if (event.startsPlayback) {
                    val transition = coordinator.beginContinuousTtsPlayback(turnId)
                    applyTransition(transition)
                    if (transition.accepted) captureCompletedTurn(turnId)
                }
                publishState()
            }
            is AgentEvent.Subtitle -> {
                if (!coordinator.containsTurn(turnId)) return
                val updated = coordinator.updateSubtitle(turnId, event.kind.toSubtitleKind(), event.text)
                if (updated && event.kind in setOf(AgentEvent.Subtitle.Kind.TRANSLATION_FINAL, AgentEvent.Subtitle.Kind.SOURCE_FINAL)) {
                    applyTransition(coordinator.completeAutoSegmentAfterFinalPair(turnId))
                    captureCompletedTurn(turnId)
                } else publishState()
            }
            is AgentEvent.TurnCompleted -> {
                val turn = coordinator.state().turns.firstOrNull { it.id == turnId } ?: return
                val ownership = localTurnOwnership[turnId] ?: return
                completedTransports += turnId
                localHistory.saveTurn(ownership.copy(turnId = "${ownership.turnId}:${event.completionId}"),
                    turn.sourceLanguage, turn.targetLanguage, event.sourceText, event.translatedText, System.currentTimeMillis())
                publishState()
            }
            is AgentEvent.SessionTerminated -> terminateSession(event.reason)
            is AgentEvent.Error -> handleSessionFailure(turnId, "${event.code}: ${event.message}")
        }
    }

    /** Finished is the durable boundary: never persist a partial or unmatched final pair. */
    private fun captureCompletedTurn(turnId: Long) {
        if (turnId in completedTransports || turnId !in terminalTransports) return
        val turn = coordinator.state().turns.firstOrNull { it.id == turnId } ?: return
        if (!turn.finished) return
        // Legacy servers have no sentence identity: archive the entire completed
        // transport as one block, never zip independently segmented final arrays.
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
        mutableState.value = mutableState.value.copy(localHistorySave = localHistory.state.value)
    }


    private fun handleSessionFailure(turnId: Long, message: String) {
        connectingTurns -= turnId
        if (coordinator.isActiveTurn(turnId) || (autoRunning && coordinator.containsTurn(turnId))) {
            fail(message)
            return
        }
        queuePlayback(coordinator.sessionFinished(turnId))
        closeCloudSessionIfDrained()
        publishState()
    }

    private fun queuePlayback(first: FaceToFaceCoordinator.PlaybackWork?) {
        if (first == null) return
        val generation = playbackGeneration.get()
        playbackExecutor.execute {
            var work: FaceToFaceCoordinator.PlaybackWork? = first
            while (work != null && playbackGeneration.get() == generation) {
                val current = work ?: break
                val result = when (current) {
                    is FaceToFaceCoordinator.PlaybackWork.Chunk -> runtime.play(current.pcm, current.route)
                    is FaceToFaceCoordinator.PlaybackWork.Drain -> runtime.awaitDrained()
                }
                val drained = current is FaceToFaceCoordinator.PlaybackWork.Drain
                synchronized(actionLock) {
                    if (playbackGeneration.get() != generation) return@execute
                    if (result.isFailure) {
                        fail(result.exceptionOrNull()?.message ?: "TTS 播放失败。")
                        return@execute
                    }
                    work = coordinator.playbackWorkFinished(current.turnId, drained)
                    if (drained) applyTransition(coordinator.resumeContinuousCaptureAfterDrain(current.turnId))
                    closeCloudSessionIfDrained()
                    publishState()
                }
            }
        }
    }

    private fun terminateSession(reason: TranslationSessionEndReason) = synchronized(actionLock) {
        autoRunning = false
        val transition = coordinator.terminateAll(reason)
        if (!transition.accepted) return
        invalidatePendingGrantOpen()
        connectingTurns.clear()
        playbackGeneration.incrementAndGet()
        applyTransition(transition)
        endCloudSession()
        runtime.stopPlayback()
    }

    private fun fail(message: String) = synchronized(actionLock) {
        autoRunning = false
        if (coordinator.state().sessionEndReason != null) return
        invalidatePendingGrantOpen()
        playbackGeneration.incrementAndGet()
        connectingTurns.clear()
        applyTransition(coordinator.cancelAll(message))
        localHistory.endConversation()
        localTurnOwnership.clear()
        endCloudSession()
        runtime.stopPlayback()
    }

    private fun closeCloudSessionIfDrained() {
        if (!coordinator.canCloseCloudSession()) return
        if (autoRunning && coordinator.state().mode == FaceToFaceMode.AUTO) {
            // Reopen only after the previous transport and audible playback are
            // drained. Reuse the governed Cloud grant, not a new account session.
            startAuto()
        } else endCloudSession()
    }

    private fun invalidatePendingGrantOpen() {
        microphonePermissionPolicy.clear()
        operationGeneration += 1
        pendingGrantOpen?.cancel()
        pendingGrantOpen = null
    }

    private fun endCloudSession() {
        val sessionId = cloudGrant?.sessionId
        cloudGrant = null
        cloudSessions.end(sessionId)
    }

    private fun publishState() {
        val snapshot = coordinator.state()
        connectingTurns.retainAll(snapshot.turns.filterNot { it.finished }.map { it.id }.toSet())
        val connecting = pendingGrantOpen != null || connectingTurns.isNotEmpty()
        mutableState.value = snapshot.copy(
            localHistorySave = localHistory.state.value,
            configurationEditable = snapshot.configurationEditable && !connecting,
            connectionPending = connecting || (snapshot.captureActive && !captureRunning),
        )
    }

    override fun onCleared() {
        cancel()
        playbackExecutor.shutdownNow()
        super.onCleared()
    }
}

private fun AgentEvent.segmentIdOrNull(): Long? = when (this) {
    is AgentEvent.DetectedLanguage -> segmentId
    is AgentEvent.Subtitle -> segmentId
    is AgentEvent.TtsSegment -> segmentId
    else -> null
}

private fun AgentEvent.Subtitle.Kind.toSubtitleKind(): SubtitleKind = when (this) {
    AgentEvent.Subtitle.Kind.SOURCE_PARTIAL -> SubtitleKind.SOURCE_PARTIAL
    AgentEvent.Subtitle.Kind.SOURCE_FINAL -> SubtitleKind.SOURCE_FINAL
    AgentEvent.Subtitle.Kind.TRANSLATION_PARTIAL -> SubtitleKind.TRANSLATION_PARTIAL
    AgentEvent.Subtitle.Kind.TRANSLATION_FINAL -> SubtitleKind.TRANSLATION_FINAL
}
