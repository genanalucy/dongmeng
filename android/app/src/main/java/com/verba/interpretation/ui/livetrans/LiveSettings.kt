package com.verba.interpretation.ui.livetrans

import android.Manifest
import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import android.net.Uri
import android.provider.Settings
import androidx.activity.compose.BackHandler
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.outlined.Bluetooth
import androidx.compose.material.icons.outlined.DeleteOutline
import androidx.compose.material.icons.outlined.Devices
import androidx.compose.material.icons.outlined.FolderOpen
import androidx.compose.material.icons.outlined.Lock
import androidx.compose.material.icons.outlined.Mic
import androidx.compose.material.icons.outlined.Palette
import androidx.compose.material.icons.outlined.Translate
import androidx.compose.material.icons.rounded.Check
import androidx.compose.material.icons.rounded.Headphones
import androidx.compose.material.icons.automirrored.rounded.Logout
import androidx.compose.material.icons.rounded.Security
import androidx.compose.material.icons.rounded.Subtitles
import androidx.compose.material.icons.rounded.Update
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Icon
import androidx.compose.material3.LinearProgressIndicator
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.RadioButton
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.Stable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.compose.LifecycleEventEffect
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import com.verba.interpretation.BuildConfig
import com.verba.interpretation.audio.PlaybackRoute
import com.verba.interpretation.brand.BrandConfig
import com.verba.interpretation.brand.ThemeMode
import com.verba.interpretation.ui.AccountViewModel
import com.verba.interpretation.ui.HistoryViewModel
import com.verba.interpretation.ui.TranslationLanguage
import com.verba.interpretation.ui.account.AccountDeletionPolicy
import com.verba.interpretation.ui.account.formatAccountTime
import com.verba.interpretation.ui.account.formatDownloadProgress
import com.verba.interpretation.ui.design.LiveDivider
import com.verba.interpretation.ui.design.LiveGroup
import com.verba.interpretation.ui.design.LiveMark
import com.verba.interpretation.ui.design.LivePage
import com.verba.interpretation.ui.design.LivePrimary
import com.verba.interpretation.ui.design.LiveRow
import com.verba.interpretation.update.AppUpdateState
import com.verba.interpretation.update.AppUpdateViewModel

@Stable
internal class LivePreferences(context: Context) {
    private val store = context.applicationContext.getSharedPreferences("livetrans_ui", Context.MODE_PRIVATE)
    var subtitleSize by mutableIntStateOf(store.getInt("subtitle_size", 17).coerceIn(15, 22))
        private set
    var playbackRoute by mutableStateOf(PlaybackRoute.entries.firstOrNull { it.name == store.getString("playback", null) } ?: PlaybackRoute.BOTH)
        private set

    fun selectSubtitleSize(size: Int) {
        subtitleSize = size.coerceIn(15, 22)
        store.edit().putInt("subtitle_size", subtitleSize).apply()
    }

    fun selectPlaybackRoute(route: PlaybackRoute) {
        playbackRoute = route
        store.edit().putString("playback", route.name).apply()
    }
}

private enum class PreferencePage { MAIN, THEME, AUDIO, SUBTITLES, LANGUAGES, STORAGE }

@Composable
internal fun LiveSettings(
    preferences: LivePreferences,
    history: HistoryViewModel,
    themeMode: ThemeMode,
    onTheme: (ThemeMode) -> Unit,
    onBack: () -> Unit,
    modifier: Modifier = Modifier,
) {
    val colors = MaterialTheme.colorScheme
    val historyState by history.state.collectAsStateWithLifecycle()
    var page by rememberSaveable { mutableStateOf(PreferencePage.MAIN) }
    var clearHistory by remember { mutableStateOf(false) }
    val context = LocalContext.current
    fun back() { if (page == PreferencePage.MAIN) onBack() else page = PreferencePage.MAIN }
    BackHandler(page != PreferencePage.MAIN) { back() }
    val title = when (page) {
        PreferencePage.MAIN -> "功能偏好"
        PreferencePage.THEME -> "主题模式"
        PreferencePage.AUDIO -> "语音与播放"
        PreferencePage.SUBTITLES -> "字幕大小"
        PreferencePage.LANGUAGES -> "可用语言"
        PreferencePage.STORAGE -> "存储"
    }
    LivePage(title, ::back, modifier.testTag("live-preferences")) {
        when (page) {
            PreferencePage.MAIN -> {
                LiveGroup("显示") {
                    LiveRow("主题模式", Icons.Outlined.Palette, value = themeMode.label, onClick = { page = PreferencePage.THEME })
                    LiveDivider()
                    LiveRow("字幕大小", Icons.Rounded.Subtitles, value = "${preferences.subtitleSize} sp", onClick = { page = PreferencePage.SUBTITLES })
                }
                LiveGroup("翻译") {
                    LiveRow("语音与播放", Icons.Rounded.Headphones, value = preferences.playbackRoute.liveLabel, onClick = { page = PreferencePage.AUDIO })
                    LiveDivider()
                    LiveRow("可用语言", Icons.Outlined.Translate, value = "${TranslationLanguage.entries.size} 种", onClick = { page = PreferencePage.LANGUAGES })
                    LiveDivider()
                    LiveRow("存储", Icons.Outlined.FolderOpen, onClick = { page = PreferencePage.STORAGE })
                }
            }
            PreferencePage.THEME -> LiveGroup {
                ThemeMode.entries.forEach { mode ->
                    LiveRow(mode.label, onClick = { onTheme(mode) }, trailing = { RadioButton(themeMode == mode, onClick = null) })
                    if (mode != ThemeMode.entries.last()) LiveDivider()
                }
            }
            PreferencePage.AUDIO -> LiveGroup("同传译文播放") {
                PlaybackRoute.entries.forEach { route ->
                    LiveRow(route.liveLabel, onClick = { preferences.selectPlaybackRoute(route) }, trailing = {
                        if (preferences.playbackRoute == route) Icon(Icons.Rounded.Check, "已选中", tint = colors.tertiary)
                    })
                    if (route != PlaybackRoute.entries.last()) LiveDivider()
                }
                LiveDivider()
                LiveRow("蓝牙设备", Icons.Outlined.Bluetooth, onClick = { context.startActivity(Intent(Settings.ACTION_BLUETOOTH_SETTINGS)) })
            }
            PreferencePage.SUBTITLES -> {
                LiveGroup {
                    listOf(15 to "小", 17 to "标准", 22 to "大").forEachIndexed { index, (size, label) ->
                        LiveRow(label, onClick = { preferences.selectSubtitleSize(size) }, trailing = {
                            RadioButton(preferences.subtitleSize == size, onClick = null)
                        })
                        if (index < 2) LiveDivider()
                    }
                }
                LiveGroup("预览") { LiveRow("今天下午见。", detail = "See you this afternoon.") }
            }
            PreferencePage.LANGUAGES -> LiveGroup("在线翻译") {
                TranslationLanguage.entries.forEach { language ->
                    LiveRow(language.displayName, Icons.Outlined.Translate, value = language.code.uppercase())
                    if (language != TranslationLanguage.entries.last()) LiveDivider()
                }
            }
            PreferencePage.STORAGE -> {
                LiveGroup("翻译存档") {
                    LiveRow("本机记录", value = "${historyState.sessions.size} 条")
                    if (historyState.sessions.isNotEmpty()) {
                        LiveDivider()
                        LiveRow("导出存档", onClick = { shareLiveText(context, history.exportAll(), "导出存档") })
                        LiveDivider()
                        LiveRow("清空存档", Icons.Outlined.DeleteOutline, destructive = true, onClick = { clearHistory = true })
                    }
                    historyState.errorMessage?.let { message -> LiveRow("存储操作未完成", detail = message) }
                }
            }
        }
    }
    if (clearHistory) {
        AlertDialog({ clearHistory = false }, title = { Text("清空全部翻译存档？") },
            text = { Text("此操作会清空当前账户的翻译存档，并同步删除记录。") },
            confirmButton = { TextButton({ history.clearAll(); clearHistory = false }) { Text("清空存档", color = colors.error) } },
            dismissButton = { TextButton({ clearHistory = false }) { Text("取消") } })
    }
}

private enum class PrivacyPage { MAIN, PERMISSIONS, DEVICES, DATA }

@Composable
internal fun LivePrivacy(
    account: AccountViewModel,
    history: HistoryViewModel,
    onBack: () -> Unit,
    onBeforeExit: () -> Unit,
    modifier: Modifier = Modifier,
) {
    val state by account.state.collectAsStateWithLifecycle()
    val devices by account.securityState.collectAsStateWithLifecycle()
    val historyState by history.state.collectAsStateWithLifecycle()
    val context = LocalContext.current
    val colors = MaterialTheme.colorScheme
    var page by rememberSaveable { mutableStateOf(PrivacyPage.MAIN) }
    var microphoneAllowed by remember { mutableStateOf(context.checkSelfPermission(Manifest.permission.RECORD_AUDIO) == PackageManager.PERMISSION_GRANTED) }
    var logout by remember { mutableStateOf(false) }
    var deleteAccount by remember { mutableStateOf(false) }
    var confirmation by remember { mutableStateOf("") }
    val username = state.identityProfile?.username ?: state.overview?.username ?: state.user?.username
    val availability = AccountDeletionPolicy.deletionAvailability(username, state.isAdmin)
    fun back() { if (page == PrivacyPage.MAIN) onBack() else page = PrivacyPage.MAIN }
    fun openPermissionSettings() {
        context.startActivity(Intent(Settings.ACTION_APPLICATION_DETAILS_SETTINGS, Uri.fromParts("package", context.packageName, null)))
    }
    BackHandler(page != PrivacyPage.MAIN) { back() }
    LifecycleEventEffect(Lifecycle.Event.ON_RESUME) {
        microphoneAllowed = context.checkSelfPermission(Manifest.permission.RECORD_AUDIO) == PackageManager.PERMISSION_GRANTED
    }
    LaunchedEffect(page) { if (page == PrivacyPage.DEVICES) account.loadSecurity() }
    val title = when (page) {
        PrivacyPage.MAIN -> "隐私与安全"
        PrivacyPage.PERMISSIONS -> "权限"
        PrivacyPage.DEVICES -> "登录设备"
        PrivacyPage.DATA -> "账户数据"
    }
    LivePage(title, ::back, modifier.testTag("live-privacy")) {
        when (page) {
            PrivacyPage.MAIN -> {
                LiveGroup("隐私") {
                    LiveRow("权限", Icons.Outlined.Lock, onClick = { page = PrivacyPage.PERMISSIONS })
                    LiveDivider()
                    LiveRow("账户数据", Icons.Outlined.FolderOpen, onClick = { page = PrivacyPage.DATA })
                }
                LiveGroup("安全") {
                    LiveRow("登录设备", Icons.Outlined.Devices, onClick = { page = PrivacyPage.DEVICES })
                    LiveDivider()
                    LiveRow("退出登录", Icons.AutoMirrored.Rounded.Logout, onClick = { logout = true }, destructive = true)
                }
            }
            PrivacyPage.PERMISSIONS -> LiveGroup("Android 权限") {
                LiveRow("麦克风", Icons.Outlined.Mic, detail = "用于实时翻译收音", value = if (microphoneAllowed) "允许" else "未允许", onClick = ::openPermissionSettings)
                LiveDivider()
                LiveRow("蓝牙设备", Icons.Outlined.Bluetooth, detail = "在系统设置中管理耳机", onClick = {
                    context.startActivity(Intent(Settings.ACTION_BLUETOOTH_SETTINGS))
                })
                LiveDivider()
                LiveRow("应用权限设置", Icons.Rounded.Security, onClick = ::openPermissionSettings)
            }
            PrivacyPage.DEVICES -> {
                LiveGroup("关联设备") {
                    val rows = devices.devices
                    if (rows.isNullOrEmpty()) LiveRow(if (devices.loading) "正在加载" else devices.message ?: "暂无设备记录")
                    rows.orEmpty().forEachIndexed { index, device ->
                        if (index != 0) LiveDivider()
                        LiveRow(if (device.isCurrentDevice) "当前设备" else "设备 ${device.installIdMasked}", Icons.Outlined.Devices,
                            detail = formatAccountTime(device.lastSeenAt), value = device.installIdMasked.takeIf { device.isCurrentDevice })
                    }
                }
                LivePrimary("刷新设备", account::loadSecurity, enabled = !devices.loading)
            }
            PrivacyPage.DATA -> {
                LiveGroup("导出") {
                    LiveRow("导出翻译存档", Icons.Outlined.FolderOpen,
                        detail = if (historyState.sessions.isEmpty()) "暂无记录" else "使用 Android 分享文字存档",
                        onClick = if (historyState.sessions.isEmpty()) null else ({ shareLiveText(context, history.exportAll(), "导出账户存档") }))
                }
                when (availability) {
                    AccountDeletionPolicy.Availability.AVAILABLE -> LiveGroup {
                        LiveRow("注销账户", Icons.Outlined.DeleteOutline, destructive = true, onClick = { confirmation = ""; deleteAccount = true })
                    }
                    AccountDeletionPolicy.Availability.DISABLED -> LiveGroup {
                        LiveRow("注销账户", detail = AccountDeletionPolicy.LegacyUnavailableMessage)
                    }
                    AccountDeletionPolicy.Availability.HIDDEN -> Unit
                }
                state.message?.let { Text(it, color = colors.onSurfaceVariant, style = MaterialTheme.typography.bodySmall) }
            }
        }
    }
    if (logout) {
        AlertDialog({ logout = false }, title = { Text("退出登录？") },
            confirmButton = { TextButton({ logout = false; onBeforeExit(); account.logout() }) { Text("退出登录", color = colors.error) } },
            dismissButton = { TextButton({ logout = false }) { Text("取消") } })
    }
    if (deleteAccount && username != null && availability == AccountDeletionPolicy.Availability.AVAILABLE) {
        AlertDialog({ deleteAccount = false }, title = { Text("注销账户？") }, text = {
            Column(verticalArrangement = Arrangement.spacedBy(10.dp)) {
                Text("注销会删除账户及关联数据。请输入用户名 $username 确认。")
                OutlinedTextField(confirmation, { confirmation = it }, label = { Text("用户名") }, singleLine = true)
            }
        }, confirmButton = {
            TextButton({ deleteAccount = false; onBeforeExit(); account.deleteAccount(confirmation); confirmation = "" },
                enabled = !state.loading && AccountDeletionPolicy.confirmationMatches(username, confirmation)) { Text("注销账户", color = colors.error) }
        }, dismissButton = { TextButton({ deleteAccount = false; confirmation = "" }) { Text("取消") } })
    }
}

@Composable
internal fun LiveAbout(viewModel: AppUpdateViewModel, onBack: () -> Unit, onInstall: (Intent) -> Unit, modifier: Modifier = Modifier) {
    val update by viewModel.state.collectAsStateWithLifecycle()
    val colors = MaterialTheme.colorScheme
    LivePage("关于", onBack, modifier.testTag("live-about")) {
        Column(Modifier.fillMaxWidth().padding(vertical = 18.dp), horizontalAlignment = Alignment.CenterHorizontally,
            verticalArrangement = Arrangement.spacedBy(7.dp)) {
            LiveMark(Modifier.size(56.dp))
            Text(BrandConfig.appName, style = MaterialTheme.typography.titleLarge, fontWeight = FontWeight.Bold)
            Text("版本 ${BuildConfig.VERSION_NAME} · v${BuildConfig.VERSION_CODE}", color = colors.onSurfaceVariant, style = MaterialTheme.typography.bodySmall)
        }
        val text = when (val current = update) {
            AppUpdateState.Idle -> ""
            AppUpdateState.Checking -> "正在检查…"
            AppUpdateState.Current -> "已是当前版本"
            is AppUpdateState.Available -> "v${current.update.versionCode} · ${current.update.versionName}"
            is AppUpdateState.Downloading -> if (current.verifying) "正在校验下载" else formatDownloadProgress(current.progress)
            is AppUpdateState.ReadyToInstall -> "下载完成"
            is AppUpdateState.Failed -> current.message
        }
        LiveGroup {
            LiveRow("测试版更新", Icons.Rounded.Update, detail = text.takeIf(String::isNotBlank))
            if (update is AppUpdateState.Downloading) LinearProgressIndicator(Modifier.fillMaxWidth().padding(12.dp))
        }
        (update as? AppUpdateState.Available)?.update?.releaseNotes?.takeIf(String::isNotBlank)?.let {
            Text(it, Modifier.padding(horizontal = 8.dp), style = MaterialTheme.typography.bodySmall, color = colors.onSurfaceVariant)
        }
        LivePrimary(when (update) {
            is AppUpdateState.Available -> "下载更新"
            is AppUpdateState.ReadyToInstall -> "安装更新"
            is AppUpdateState.Downloading -> "正在下载"
            else -> "检查更新"
        }, onClick = {
            when (val current = update) {
                is AppUpdateState.Available -> viewModel.download(current.update)
                is AppUpdateState.ReadyToInstall -> onInstall(viewModel.installerIntent(current.apkUri))
                else -> viewModel.check()
            }
        }, enabled = update !is AppUpdateState.Downloading && update != AppUpdateState.Checking)
    }
}
