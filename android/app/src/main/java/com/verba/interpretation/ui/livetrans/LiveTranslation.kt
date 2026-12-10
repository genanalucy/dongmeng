package com.verba.interpretation.ui.livetrans

import androidx.activity.compose.BackHandler
import androidx.compose.animation.AnimatedVisibility
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.rounded.Subject
import androidx.compose.material.icons.outlined.FolderOpen
import androidx.compose.material.icons.rounded.Check
import androidx.compose.material.icons.rounded.Close
import androidx.compose.material.icons.rounded.GraphicEq
import androidx.compose.material.icons.rounded.MoreHoriz
import androidx.compose.material.icons.rounded.Pause
import androidx.compose.material.icons.rounded.PersonOutline
import androidx.compose.material.icons.rounded.PlayArrow
import androidx.compose.material.icons.rounded.Stop
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.derivedStateOf
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.rotate
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalConfiguration
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.clearAndSetSemantics
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import com.verba.interpretation.audio.PlaybackRoute
import com.verba.interpretation.export.ConversationExportAction
import com.verba.interpretation.export.ConversationExportMenuItems
import com.verba.interpretation.export.exportSnapshot
import com.verba.interpretation.history.HistorySession
import com.verba.interpretation.ui.FaceToFaceMode
import com.verba.interpretation.ui.FaceToFacePhase
import com.verba.interpretation.ui.FaceToFaceSide
import com.verba.interpretation.ui.FaceToFaceView
import com.verba.interpretation.ui.FaceToFaceViewModel
import com.verba.interpretation.ui.InterpretationViewModel
import com.verba.interpretation.ui.MicrophonePermissionAction
import com.verba.interpretation.ui.SessionPhase
import com.verba.interpretation.ui.design.LiveAccent
import com.verba.interpretation.ui.design.LiveIconButton
import com.verba.interpretation.ui.design.LiveMark
import com.verba.interpretation.ui.design.LivePrimary
import com.verba.interpretation.ui.design.LiveRow
import com.verba.interpretation.ui.design.LiveSerif
import com.verba.interpretation.ui.history.LocalHistorySaveFeedback
import com.verba.interpretation.ui.interpretation.InterpretationDisplayBubble
import com.verba.interpretation.protocol.TranslationSessionEndReason
import java.time.LocalTime
import kotlinx.coroutines.launch

private data class LiveCaption(
    val key: String,
    val source: String?,
    val translation: String?,
    val side: FaceToFaceSide? = null,
)

private enum class WorkbenchConfirmation { SOLO, FACE, NEW_CONVERSATION }

@Composable
internal fun LiveTranslation(
    faceToFace: Boolean,
    solo: InterpretationViewModel,
    face: FaceToFaceViewModel,
    active: Boolean,
    startSolo: () -> Unit,
    requestMicrophone: (MicrophonePermissionAction) -> Unit,
    onModeChange: (Boolean) -> Unit,
    onArchive: (String?) -> Unit,
    onAccount: () -> Unit,
    recentSessions: List<HistorySession>,
    accountId: String?,
    documentExport: ConversationExportAction?,
    preferences: LivePreferences,
    modifier: Modifier = Modifier,
) {
    val soloState by solo.state.collectAsStateWithLifecycle()
    val faceState by face.state.collectAsStateWithLifecycle()
    val colors = MaterialTheme.colorScheme
    var drawer by rememberSaveable { mutableStateOf(false) }
    var more by remember { mutableStateOf(false) }
    var confirmation by remember { mutableStateOf<WorkbenchConfirmation?>(null) }
    val faceBusy = faceState.connectionPending || faceState.phase in setOf(FaceToFacePhase.LISTENING,
        FaceToFacePhase.PAUSED, FaceToFacePhase.PROCESSING, FaceToFacePhase.STOPPING)
    val soloBusy = soloState.phase in setOf(SessionPhase.STARTING, SessionPhase.RUNNING, SessionPhase.PAUSED, SessionPhase.STOPPING)
    val busy = if (faceToFace) faceBusy else soloBusy
    val paused = if (faceToFace) faceState.phase == FaceToFacePhase.PAUSED else soloState.phase == SessionPhase.PAUSED
    val recording = if (faceToFace) faceState.captureActive else soloState.phase == SessionPhase.RUNNING
    val source = if (faceToFace) faceState.leftLanguage else soloState.sourceLanguage
    val target = if (faceToFace) faceState.rightLanguage else soloState.targetLanguage
    val editable = if (faceToFace) faceState.configurationEditable else soloState.phase == SessionPhase.IDLE
    val bothSides = faceToFace && faceState.view == FaceToFaceView.FACE_TO_FACE
    val mode = faceState.mode
    val captions = remember(faceToFace, soloState.turns, faceState.turns) {
        if (faceToFace) {
            faceState.turns.flatMap { turn ->
                InterpretationDisplayBubble.map(turn.id, turn.sourceFinals, turn.sourcePartial, turn.translationFinals, turn.translationPartial)
                    .map { LiveCaption(it.key, it.sourceText, it.translationText, turn.side) }
            }
        } else {
            soloState.turns.flatMap { turn ->
                InterpretationDisplayBubble.map(turn.id, turn.sourceFinals, turn.sourcePartial, turn.translationFinals, turn.translationPartial)
                    .map { LiveCaption(it.key, it.sourceText, it.translationText) }
            }
        }
    }
    fun selectMode(value: Boolean) {
        if (!active || faceToFace == value) return
        if (busy) confirmation = if (value) WorkbenchConfirmation.FACE else WorkbenchConfirmation.SOLO
        else onModeChange(value)
    }
    fun stop() {
        if (faceToFace) {
            face.microphonePermissionPolicy.clear()
            if (mode == FaceToFaceMode.AUTO) face.stopAuto()
            else if (faceState.captureActive) face.manualRelease() else face.cancel()
        } else solo.finish()
    }
    fun toggleSolo() {
        when (soloState.phase) {
            SessionPhase.ERROR -> solo.clearError()
            SessionPhase.IDLE -> startSolo()
            SessionPhase.RUNNING -> solo.pause()
            SessionPhase.PAUSED -> solo.resume()
            SessionPhase.STARTING, SessionPhase.STOPPING -> Unit
        }
    }
    fun toggleAuto() {
        when (faceState.phase) {
            FaceToFacePhase.ERROR -> face.clearError()
            FaceToFacePhase.IDLE -> requestMicrophone(MicrophonePermissionAction.ContinuousStart)
            FaceToFacePhase.LISTENING -> face.pauseAuto()
            FaceToFacePhase.PAUSED -> requestMicrophone(MicrophonePermissionAction.ContinuousResume)
            FaceToFacePhase.PROCESSING, FaceToFacePhase.STOPPING -> Unit
        }
    }
    fun manualHold(side: FaceToFaceSide) = RecordHold(
        press = { requestMicrophone(MicrophonePermissionAction.Manual(side)) },
        release = { face.microphonePermissionPolicy.clear(); face.manualRelease() },
        cancel = { face.microphonePermissionPolicy.clear(); face.manualCancel() },
    )
    fun manualTap(side: FaceToFaceSide) {
        when {
            faceState.phase == FaceToFacePhase.ERROR -> face.clearError()
            faceState.captureActive && faceState.activeSide == side -> face.manualRelease()
            !faceState.captureActive -> requestMicrophone(MicrophonePermissionAction.Manual(side))
        }
    }
    val faceManualInput = faceToFace && mode == FaceToFaceMode.MANUAL
    val manualCanPress = active && !faceState.connectionPending && !faceState.captureActive &&
        faceState.phase in setOf(FaceToFacePhase.IDLE, FaceToFacePhase.PROCESSING)
    val error = if (faceToFace) faceState.error?.let { safeTranslationError(it, faceState.sessionEndReason) }
        else soloState.error?.let { safeTranslationError(it, soloState.sessionEndReason) }
    val recordingLabel = when {
        error != null -> "重新开始翻译"
        faceManualInput -> "我方按住说"
        paused -> "继续翻译"
        recording -> "暂停翻译"
        else -> "开始翻译"
    }
    val saveState = if (faceToFace) faceState.localHistorySave else soloState.localHistorySave
    val status = when {
        paused -> "已暂停"
        recording -> "录音中"
        if (faceToFace) faceState.connectionPending else soloState.phase == SessionPhase.STARTING -> "正在连接"
        if (faceToFace) faceState.phase == FaceToFacePhase.STOPPING else soloState.phase == SessionPhase.STOPPING -> "正在结束"
        busy -> "翻译中"
        else -> null
    }
    BackHandler(active && drawer) { drawer = false }

    Box(modifier.fillMaxSize().background(colors.background).testTag(if (faceToFace) "live-face" else "live-solo")) {
        val landscape = LocalConfiguration.current.screenWidthDp > LocalConfiguration.current.screenHeightDp
        val main: @Composable () -> Unit = {
            val showTwoPanels = bothSides && (captions.isNotEmpty() || busy)
            val showPeerMicrophone = faceToFace && error == null && (faceManualInput || faceState.phase == FaceToFacePhase.LISTENING)
            Box(Modifier.fillMaxSize()) {
                when {
                    showTwoPanels -> Column(Modifier.fillMaxSize()) {
                        val far = captions.filter { it.side == FaceToFaceSide.RIGHT }
                        val near = captions.filter { it.side == FaceToFaceSide.LEFT }
                        Box(Modifier.weight(1f).fillMaxWidth().rotate(180f)) {
                            LiveCaptionList(far, preferences, Modifier.fillMaxSize().padding(bottom = if (showPeerMicrophone) 54.dp else 0.dp), reverseReading = true)
                        }
                        HorizontalDivider(Modifier.padding(horizontal = 21.dp), color = colors.outlineVariant)
                        LiveCaptionList(near, preferences, Modifier.weight(1f).fillMaxWidth())
                    }
                    captions.isNotEmpty() -> LiveCaptionList(captions, preferences,
                        Modifier.fillMaxSize().padding(bottom = if (showPeerMicrophone) 52.dp else 0.dp))
                    else -> Box(Modifier.fillMaxSize(), contentAlignment = Alignment.Center) { LiveGreeting(busy = busy) }
                }
                // Keep the same node across idle/listening/first caption; relocating a held
                // pointer to a new composable would cancel that user's first utterance.
                if (showPeerMicrophone) {
                    val otherSide = FaceToFaceSide.RIGHT
                    val peerIsRecording = faceState.captureActive && faceState.activeSide == otherSide
                    val action = MicrophonePermissionAction.ContinuousTakeover
                    LiveRecordButton(
                        label = "对方按住说",
                        recording = peerIsRecording,
                        enabled = if (faceManualInput) manualCanPress || peerIsRecording else active,
                        onClick = {
                            if (faceManualInput) manualTap(otherSide)
                            else if (peerIsRecording) face.releaseRightAuto()
                            else requestMicrophone(action)
                        },
                        modifier = Modifier.align(if (bothSides) Alignment.TopStart else Alignment.BottomEnd)
                            .padding(horizontal = 16.dp, vertical = 4.dp).rotate(if (bothSides) 180f else 0f),
                        diameter = 48.dp,
                        hold = if (faceManualInput) manualHold(otherSide) else RecordHold(
                            press = { requestMicrophone(action) },
                            release = { face.microphonePermissionPolicy.clear(); face.releaseRightAuto() },
                            cancel = { face.microphonePermissionPolicy.clear(); face.cancelRightAuto() },
                        ),
                    )
                }
            }
        }
        val dock: @Composable () -> Unit = {
            LiveLanguageDock(faceToFace, source, target, editable && active,
                { left, right -> if (faceToFace) face.setLanguages(left, right) else solo.setLanguages(left, right) },
                { if (faceToFace) face.swapLanguages() else solo.swapLanguages() }, ::selectMode, { onArchive(null) },
                record = { position, diameter ->
                    val enabled = when {
                        error != null -> active
                        faceManualInput -> manualCanPress || faceState.activeSide == FaceToFaceSide.LEFT
                        faceToFace -> active && !faceState.connectionPending && faceState.phase in setOf(FaceToFacePhase.IDLE, FaceToFacePhase.PAUSED, FaceToFacePhase.LISTENING)
                        else -> active && soloState.phase !in setOf(SessionPhase.STARTING, SessionPhase.STOPPING)
                    }
                    LiveRecordButton(recordingLabel, recording && (!faceManualInput || faceState.activeSide == FaceToFaceSide.LEFT),
                        enabled, { if (faceManualInput) manualTap(FaceToFaceSide.LEFT) else if (faceToFace) toggleAuto() else toggleSolo() },
                        position, diameter, paused, if (faceManualInput && error == null) manualHold(FaceToFaceSide.LEFT) else null)
                })
        }
        Column(Modifier.fillMaxSize().then(if (drawer) Modifier.clearAndSetSemantics { } else Modifier)) {
            Row(Modifier.fillMaxWidth().padding(horizontal = 18.dp, vertical = 12.dp), verticalAlignment = Alignment.CenterVertically) {
                LiveIconButton(Icons.AutoMirrored.Rounded.Subject, "打开侧边菜单", { drawer = true }, diameter = 48.dp)
                Spacer(Modifier.weight(1f))
                if (status != null) {
                    LiveSessionCapsule(status, recording, paused, canControl = !faceManualInput && (paused || recording),
                        onToggle = { if (faceToFace) toggleAuto() else toggleSolo() }, onStop = ::stop)
                    Spacer(Modifier.width(6.dp))
                }
                Box {
                    LiveIconButton(Icons.Rounded.MoreHoriz, "翻译选项", { more = true })
                    DropdownMenu(more, { more = false }) {
                        if (faceToFace) {
                            DropdownMenuItem({ Text(if (mode == FaceToFaceMode.MANUAL) "开始连续翻译" else "切换为按住说") },
                                { more = false; if (mode == FaceToFaceMode.MANUAL) requestMicrophone(MicrophonePermissionAction.ContinuousEnable) else face.setMode(FaceToFaceMode.MANUAL) },
                                enabled = !busy)
                            DropdownMenuItem({ Text(if (bothSides) "切换为对话列表" else "切换为翻转分屏") },
                                { more = false; face.setView(if (bothSides) FaceToFaceView.CONVERSATION else FaceToFaceView.FACE_TO_FACE) }, enabled = !busy)
                            DropdownMenuItem({ Text("交换语言") }, { more = false; face.swapLanguages() }, enabled = editable)
                        } else {
                            PlaybackRoute.entries.forEach { route ->
                                DropdownMenuItem({ Text(route.liveLabel) }, { more = false; preferences.selectPlaybackRoute(route) },
                                    trailingIcon = if (soloState.route == route) ({ Icon(Icons.Rounded.Check, null) }) else null)
                            }
                        }
                        ConversationExportMenuItems(
                            onSaveToHistory = { if (faceToFace) face.saveCurrentToHistory() else solo.saveCurrentToHistory() },
                            onRetryHistorySave = { if (faceToFace) face.retryHistorySave() else solo.retryHistorySave() },
                            onExport = { format ->
                                if (accountId != null) {
                                    if (faceToFace && face.isAccountBound(accountId)) documentExport?.export?.invoke(face.state.value.exportSnapshot(), format)
                                    if (!faceToFace && solo.isAccountBound(accountId)) documentExport?.export?.invoke(solo.state.value.exportSnapshot(), format)
                                }
                            }, busy = documentExport?.busy == true, onDismiss = { more = false },
                        )
                    }
                }
            }
            if (error != null) {
                Text(error, Modifier.padding(horizontal = 18.dp, vertical = 3.dp), color = colors.error, style = MaterialTheme.typography.bodySmall)
            }
            LocalHistorySaveFeedback(saveState, !busy, { onArchive(it) },
                onRetry = { if (faceToFace) face.retryHistorySave() else solo.retryHistorySave() }, modifier = Modifier.align(Alignment.CenterHorizontally))
            if (landscape) {
                Row(Modifier.weight(1f).fillMaxWidth(), verticalAlignment = Alignment.Bottom) {
                    Box(Modifier.weight(1f).fillMaxHeight(), contentAlignment = Alignment.Center) { main() }
                    Box(Modifier.widthIn(max = 340.dp).weight(1f), contentAlignment = Alignment.BottomCenter) { dock() }
                }
            } else {
                Box(Modifier.weight(1f).fillMaxWidth()) { main() }
                dock()
            }
        }
        AnimatedVisibility(drawer && active, modifier = Modifier.fillMaxSize()) {
            LiveWorkMenu(recentSessions, onDismiss = { drawer = false }, onAccount = { drawer = false; onAccount() },
                onArchive = { id -> drawer = false; onArchive(id) },
                onNew = {
                    drawer = false
                    if (busy || captions.isNotEmpty()) confirmation = WorkbenchConfirmation.NEW_CONVERSATION
                    else if (faceToFace) face.newConversation() else solo.newConversation()
                })
        }
    }
    if (active && confirmation != null) {
        val selection = confirmation
        AlertDialog(onDismissRequest = { confirmation = null },
            title = { Text(if (selection == WorkbenchConfirmation.NEW_CONVERSATION) "新建翻译" else "切换翻译模式") },
            text = { Text(if (busy) "当前翻译将结束，已完成的字幕会保存在存档里。" else "当前字幕会从翻译主界面清空。") },
            confirmButton = {
                TextButton(onClick = {
                    confirmation = null
                    when (selection) {
                        WorkbenchConfirmation.FACE -> onModeChange(true)
                        WorkbenchConfirmation.SOLO -> onModeChange(false)
                        WorkbenchConfirmation.NEW_CONVERSATION -> if (faceToFace) face.newConversation() else solo.newConversation()
                        null -> Unit
                    }
                }) { Text(if (selection == WorkbenchConfirmation.NEW_CONVERSATION) "新建翻译" else "切换模式") }
            }, dismissButton = { TextButton({ confirmation = null }) { Text("取消") } })
    }
}

private fun safeTranslationError(message: String, reason: TranslationSessionEndReason?): String = when {
    reason == TranslationSessionEndReason.REPLACED -> "已在另一设备开始翻译"
    reason == TranslationSessionEndReason.ENDED -> "翻译会话已结束，请重新开始。"
    message == "未授予麦克风权限。" -> "请在 Android 设置中允许麦克风权限。"
    else -> "翻译服务暂时不可用，请重试。"
}

internal val PlaybackRoute.liveLabel: String get() = when (this) {
    PlaybackRoute.LEFT -> "左耳播放"
    PlaybackRoute.RIGHT -> "右耳播放"
    PlaybackRoute.BOTH -> "双耳播放"
    PlaybackRoute.CAPTIONS -> "仅显示字幕"
}

@Composable
private fun LiveGreeting(busy: Boolean) {
    val title = remember {
        when (LocalTime.now().hour) {
            in 5..11 -> "Good morning"
            in 12..17 -> "Good afternoon"
            in 18..22 -> "Good evening"
            else -> "Night owl mode"
        }
    }
    BoxWithConstraints(Modifier.fillMaxWidth().padding(horizontal = 20.dp), contentAlignment = Alignment.Center) {
        val fontSize = (maxWidth.value * .098f).coerceIn(24f, 34f).sp
        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(16.dp)) {
            LiveMark(Modifier.size(35.dp))
            Text(if (busy) "正在翻译" else title, color = MaterialTheme.colorScheme.onBackground,
                fontFamily = LiveSerif, fontSize = fontSize, maxLines = 1, overflow = TextOverflow.Ellipsis)
        }
    }
}

@Composable
private fun LiveCaptionList(captions: List<LiveCaption>, preferences: LivePreferences, modifier: Modifier, reverseReading: Boolean = false) {
    val list = rememberLazyListState()
    val scope = rememberCoroutineScope()
    val atEnd by remember { derivedStateOf { !list.canScrollForward } }
    var follow by remember { mutableStateOf(true) }
    LaunchedEffect(list.isScrollInProgress) {
        if (!list.isScrollInProgress) follow = !list.canScrollForward
    }
    LaunchedEffect(captions.lastOrNull(), captions.size) {
        if (follow && !list.isScrollInProgress && captions.isNotEmpty()) list.scrollToItem(captions.lastIndex)
    }
    Box(modifier) {
        LazyColumn(Modifier.fillMaxSize(), state = list,
            contentPadding = androidx.compose.foundation.layout.PaddingValues(horizontal = 22.dp, vertical = 12.dp),
            verticalArrangement = if (reverseReading) Arrangement.spacedBy(15.dp, Alignment.Bottom) else Arrangement.spacedBy(15.dp),
        ) {
            items(captions, key = { it.key }) { caption ->
                val primary = caption.key == captions.lastOrNull()?.key
                Column(verticalArrangement = Arrangement.spacedBy(4.dp), modifier = Modifier.fillMaxWidth()) {
                    caption.source?.let { Text(it, color = if (primary) MaterialTheme.colorScheme.onSurface else MaterialTheme.colorScheme.onSurfaceVariant,
                        fontSize = preferences.subtitleSize.sp, lineHeight = (preferences.subtitleSize * 1.35f).sp, fontWeight = FontWeight.Bold) }
                    caption.translation?.let { Text(it, color = MaterialTheme.colorScheme.onSurfaceVariant,
                        fontSize = (preferences.subtitleSize - 1).sp, lineHeight = (preferences.subtitleSize * 1.32f).sp) }
                }
            }
        }
        if (!atEnd && captions.isNotEmpty()) {
            Box(Modifier.align(Alignment.BottomCenter).clip(CircleShape).background(MaterialTheme.colorScheme.surfaceContainerHigh)
                .clickable(role = Role.Button) { follow = true; scope.launch { list.scrollToItem(captions.lastIndex) } }
                .padding(horizontal = 14.dp, vertical = 9.dp)) {
                Text("回到实时", style = MaterialTheme.typography.labelMedium)
            }
        }
    }
}

@Composable
internal fun LiveSessionCapsule(label: String, recording: Boolean, paused: Boolean, canControl: Boolean,
    onToggle: () -> Unit, onStop: () -> Unit, modifier: Modifier = Modifier) {
    val colors = MaterialTheme.colorScheme
    Row(modifier.clip(CircleShape).background(colors.surfaceContainerHigh)
        .border(.75.dp, colors.outlineVariant, CircleShape).padding(start = 12.dp, end = 4.dp, top = 3.dp, bottom = 3.dp),
        horizontalArrangement = Arrangement.spacedBy(5.dp), verticalAlignment = Alignment.CenterVertically) {
        Box(Modifier.size(7.dp).clip(CircleShape).background(if (recording) LiveAccent else colors.secondary))
        Text(label, style = MaterialTheme.typography.labelSmall, maxLines = 1)
        if (canControl) LiveIconButton(if (paused) Icons.Rounded.PlayArrow else Icons.Rounded.Pause,
            if (paused) "继续翻译" else "暂停翻译", onToggle, diameter = 40.dp)
        LiveIconButton(Icons.Rounded.Stop, "结束翻译", onStop, diameter = 40.dp)
    }
}

@Composable
private fun LiveWorkMenu(sessions: List<HistorySession>, onDismiss: () -> Unit, onAccount: () -> Unit,
    onArchive: (String?) -> Unit, onNew: () -> Unit) {
    val colors = MaterialTheme.colorScheme
    Box(Modifier.fillMaxSize()) {
        Box(Modifier.fillMaxSize().background(Color.Black.copy(alpha = .61f)).clickable(onClick = onDismiss, role = Role.Button))
        Column(Modifier.fillMaxWidth(.79f).widthIn(max = 355.dp).fillMaxHeight()
            .background(colors.background, RoundedCornerShape(topEnd = 24.dp, bottomEnd = 24.dp)).padding(15.dp)) {
            Row(Modifier.fillMaxWidth().padding(start = 7.dp), verticalAlignment = Alignment.CenterVertically) {
                Text("实时翻译", Modifier.weight(1f), style = MaterialTheme.typography.titleLarge)
                LiveIconButton(Icons.Rounded.Close, "关闭侧边菜单", onDismiss)
            }
            LiveRow("翻译", Icons.Rounded.GraphicEq, onClick = onDismiss)
            LiveRow("翻译存档", Icons.Outlined.FolderOpen, onClick = { onArchive(null) })
            LiveRow("设置", Icons.Rounded.PersonOutline, onClick = onAccount)
            HorizontalDivider(color = colors.outlineVariant)
            LazyColumn(Modifier.weight(1f).fillMaxWidth().padding(top = 14.dp)) {
                item { Text("最近对话", Modifier.padding(8.dp), color = colors.onSurfaceVariant, style = MaterialTheme.typography.labelMedium) }
                items(sessions.take(20), key = { it.id }) { session ->
                    LiveRow(session.liveTitle(), onClick = { onArchive(session.id) })
                }
                if (sessions.isEmpty()) item { Text("还没有翻译记录", Modifier.padding(9.dp), style = MaterialTheme.typography.bodySmall, color = colors.onSurfaceVariant) }
            }
            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                LiveIconButton(Icons.Rounded.PersonOutline, "账户与设置", onAccount)
                LivePrimary("＋ 新建翻译", onNew, Modifier.weight(1f))
            }
        }
    }
}
