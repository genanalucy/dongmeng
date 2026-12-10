package com.verba.interpretation

import android.Manifest
import android.content.pm.PackageManager
import android.net.Uri
import android.os.Build
import android.os.Bundle
import androidx.activity.ComponentActivity
import androidx.activity.compose.BackHandler
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.compose.setContent
import androidx.activity.viewModels
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.animation.core.LinearEasing
import androidx.compose.animation.core.animateFloat
import androidx.compose.animation.core.infiniteRepeatable
import androidx.compose.animation.core.rememberInfiniteTransition
import androidx.compose.animation.core.tween
import androidx.compose.foundation.Canvas
import androidx.compose.foundation.background
import androidx.compose.foundation.interaction.collectIsDraggedAsState
import androidx.compose.foundation.isSystemInDarkTheme
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ColumnScope
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.filled.ArrowBack
import androidx.compose.material.icons.filled.Close
import androidx.compose.material.icons.filled.Delete
import androidx.compose.material.icons.filled.Edit
import androidx.compose.material.icons.filled.Share
import androidx.compose.material.icons.filled.Mic
import androidx.compose.material.icons.filled.MoreVert
import androidx.compose.material.icons.filled.Pause
import androidx.compose.material.icons.filled.PlayArrow
import androidx.compose.material.icons.filled.Refresh
import androidx.compose.material.icons.filled.Stop
import androidx.compose.material.icons.outlined.ChevronRight
import androidx.compose.material.icons.outlined.CloudQueue
import androidx.compose.material.icons.outlined.GraphicEq
import androidx.compose.material.icons.outlined.Groups
import androidx.compose.material.icons.outlined.Language
import androidx.compose.material.icons.outlined.PersonOutline
import androidx.compose.material.icons.outlined.Science
import androidx.compose.material.icons.outlined.Shield
import androidx.compose.material.icons.outlined.SwapHoriz
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Button
import androidx.compose.material3.Card
import androidx.compose.material3.CardDefaults
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.FilterChip
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.LinearProgressIndicator
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.NavigationBar
import androidx.compose.material3.NavigationBarItem
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Scaffold
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.material3.TopAppBar
import androidx.compose.material3.TopAppBarDefaults
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.derivedStateOf
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.Path
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.error
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.role
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.stateDescription
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.text.input.PasswordVisualTransformation
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.compose.LocalLifecycleOwner
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import androidx.lifecycle.viewmodel.compose.viewModel
import com.verba.interpretation.audio.PlaybackRoute
import com.verba.interpretation.export.ConversationExportAction
import com.verba.interpretation.export.exportSnapshot
import com.verba.interpretation.export.rememberConversationExportAction
import com.verba.interpretation.brand.BrandConfig
import com.verba.interpretation.brand.BrandSystemBars
import com.verba.interpretation.brand.BrandTheme
import com.verba.interpretation.brand.ThemeMode
import com.verba.interpretation.brand.ThemeModeStore
import com.verba.interpretation.brand.rememberThemeModeState
import com.verba.interpretation.brand.resolveDarkTheme
import com.verba.interpretation.cloud.CloudEndpointSettings
import com.verba.interpretation.protocol.EndpointSettings
import com.verba.interpretation.ui.AccountSecondaryDestination
import com.verba.interpretation.ui.AccountUiState
import com.verba.interpretation.ui.facetoface.FaceToFaceScreen
import com.verba.interpretation.ui.account.AccountEntitlementScreen
import com.verba.interpretation.ui.account.AccountIdentitySettingsScreen
import com.verba.interpretation.ui.account.AccountRedemptionScreen
import com.verba.interpretation.ui.account.AccountScreen
import com.verba.interpretation.ui.account.AccountSecurityScreen
import com.verba.interpretation.ui.account.AccountUsageScreen
import com.verba.interpretation.ui.account.AppAboutScreen
import com.verba.interpretation.ui.account.AuthenticationForm
import com.verba.interpretation.ui.interpretation.InterpretationScreen
import com.verba.interpretation.ui.interpretation.InterpretationUiMapper
import com.verba.interpretation.ui.AccountViewModel
import com.verba.interpretation.ui.ChatFollowEvent
import com.verba.interpretation.ui.ChatFollowPolicy
import com.verba.interpretation.ui.ChatFollowState
import com.verba.interpretation.ui.EndpointSettingsAccessPolicy
import com.verba.interpretation.ui.FaceToFacePhase
import com.verba.interpretation.ui.FaceToFaceSide
import com.verba.interpretation.ui.FaceToFaceState
import com.verba.interpretation.ui.FaceToFaceTurn
import com.verba.interpretation.ui.FaceToFaceView
import com.verba.interpretation.ui.FaceToFaceViewModel
import com.verba.interpretation.ui.MicrophonePermissionAction
import com.verba.interpretation.ui.MicrophonePermissionPolicy
import com.verba.interpretation.ui.HistoryViewModel
import com.verba.interpretation.ui.history.HistoryPage
import com.verba.interpretation.ui.design.LiveTransTheme
import com.verba.interpretation.ui.livetrans.LiveAbout
import com.verba.interpretation.ui.livetrans.LiveAccountHome
import com.verba.interpretation.ui.livetrans.LiveAccountIdentity
import com.verba.interpretation.ui.livetrans.LiveArchive
import com.verba.interpretation.ui.livetrans.LiveEntitlement
import com.verba.interpretation.ui.livetrans.LivePreferences
import com.verba.interpretation.ui.livetrans.LivePrivacy
import com.verba.interpretation.ui.livetrans.LiveRedemption
import com.verba.interpretation.ui.livetrans.LiveSettings
import com.verba.interpretation.ui.livetrans.LiveTranslation
import com.verba.interpretation.ui.livetrans.LiveUsage
import com.verba.interpretation.ui.livetrans.LiveWelcome
import com.verba.interpretation.ui.history.LocalHistorySaveFeedback
import com.verba.interpretation.ui.InterpretationViewModel
import com.verba.interpretation.ui.ProductDestination
import com.verba.interpretation.ui.navigation.ProductBottomBar
import com.verba.interpretation.ui.design.LiquidGlassSurface
import com.verba.interpretation.ui.ProductScreenContent
import com.verba.interpretation.ui.ProductNavigationMode
import com.verba.interpretation.ui.ProductNavigationPolicy
import com.verba.interpretation.ui.ProductNavigationStack
import com.verba.interpretation.ui.ProductScreen
import com.verba.interpretation.ui.SessionPhase
import com.verba.interpretation.ui.SubtitleTurn
import com.verba.interpretation.ui.TranslationLanguage
import com.verba.interpretation.update.AppUpdateState
import com.verba.interpretation.update.AppUpdateViewModel
import com.verba.interpretation.update.ReadyToInstallLaunchGate
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext

class MainActivity : ComponentActivity() {
    private val accountViewModel: AccountViewModel by viewModels {
        AccountViewModel.factory(application)
    }
    private val appUpdateViewModel: AppUpdateViewModel by viewModels()
    private var pendingUpdateInstall: android.content.Intent? = null

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        val themeModeStore = ThemeModeStore(applicationContext)
        setContent {
            val themeModeState = rememberThemeModeState(themeModeStore, if (BuildConfig.DEBUG) ThemeMode.DARK else ThemeMode.SYSTEM)
            val darkTheme = resolveDarkTheme(themeModeState.mode, isSystemInDarkTheme())
            BrandSystemBars(darkTheme)
            val content: @Composable () -> Unit = {
                InterpretationApp(
                    accountViewModel = accountViewModel,
                    appUpdateViewModel = appUpdateViewModel,
                    onInstallUpdate = ::installUpdate,
                    themeMode = themeModeState.mode,
                    onSelectThemeMode = themeModeState::select,
                )
            }
            if (BuildConfig.DEBUG) LiveTransTheme(darkTheme, content) else BrandTheme(darkTheme = darkTheme, content = content)
        }
    }

    override fun onResume() {
        super.onResume()
        val pending = pendingUpdateInstall ?: return
        if (Build.VERSION.SDK_INT < Build.VERSION_CODES.O || packageManager.canRequestPackageInstalls()) {
            pendingUpdateInstall = null
            startActivity(pending)
        }
    }

    private fun installUpdate(intent: android.content.Intent) {
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O && !packageManager.canRequestPackageInstalls()) {
            pendingUpdateInstall = intent
            startActivity(android.content.Intent(android.provider.Settings.ACTION_MANAGE_UNKNOWN_APP_SOURCES, Uri.parse("package:$packageName")))
            return
        }
        startActivity(intent)
    }
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
internal fun InterpretationApp(
    viewModel: InterpretationViewModel = viewModel(),
    accountViewModel: AccountViewModel,
    appUpdateViewModel: AppUpdateViewModel,
    onInstallUpdate: (android.content.Intent) -> Unit,
    historyViewModel: HistoryViewModel = viewModel(),
    faceViewModel: FaceToFaceViewModel = viewModel(),
    themeMode: ThemeMode,
    onSelectThemeMode: (ThemeMode) -> Unit,
) {
    val interpretationState by viewModel.state.collectAsStateWithLifecycle()
    val accountState by accountViewModel.state.collectAsStateWithLifecycle()
    val documentExport = if (BuildConfig.DEBUG) rememberConversationExportAction(accountViewModel.state) else null
    val updateState by appUpdateViewModel.state.collectAsStateWithLifecycle()
    val automaticUpdatePrompt by appUpdateViewModel.automaticPrompt.collectAsStateWithLifecycle()
    val updateInstallGate = remember { ReadyToInstallLaunchGate() }
    val updateDownloading = updateState is AppUpdateState.Downloading
    LaunchedEffect(Unit) {
        appUpdateViewModel.checkAutomatically()
    }
    LaunchedEffect(updateState) {
        updateInstallGate.consume(updateState) { apkUri ->
            onInstallUpdate(appUpdateViewModel.installerIntent(apkUri))
        }
    }
    val navigationMode = accountState.navigationMode
    var historyTargetSessionId by remember(accountState.user?.id) { mutableStateOf<String?>(null) }
    LaunchedEffect(accountState.user?.id) {
        faceViewModel.bindAccount(accountState.user?.id)
        viewModel.bindAccount(accountState.user?.id)
        historyViewModel.load(accountState.user?.id)
    }
    val applicationContext = LocalContext.current.applicationContext
    val livePreferences = if (BuildConfig.DEBUG) remember(applicationContext) { LivePreferences(applicationContext) } else null
    if (livePreferences != null) {
        LaunchedEffect(livePreferences.playbackRoute) { viewModel.setRoute(livePreferences.playbackRoute) }
        LaunchedEffect(Unit) { faceViewModel.setView(FaceToFaceView.FACE_TO_FACE) }
    }
    var stack by remember(navigationMode) {
        val initial = ProductNavigationStack.initial(navigationMode, homeFirst = BuildConfig.DEBUG)
        mutableStateOf(if (BuildConfig.DEBUG && navigationMode == ProductNavigationMode.USER) {
            initial.selectPrimary(ProductDestination.INTERPRETATION)
        } else initial)
    }
    val screen = stack.current
    val currentScreen by rememberUpdatedState(screen)
    val lifecycleOwner = LocalLifecycleOwner.current
    val context = LocalContext.current
    val facePermissionPolicy = faceViewModel.microphonePermissionPolicy
    val soloPermissionPolicy = remember { MicrophonePermissionPolicy() }
    val soloPermissionLauncher = rememberLauncherForActivityResult(ActivityResultContracts.RequestPermission()) { granted ->
        val result = soloPermissionPolicy.consumeResult(granted)
        if (result != null && currentScreen == ProductScreen.INTERPRETATION_WORKBENCH &&
            lifecycleOwner.lifecycle.currentState.isAtLeast(Lifecycle.State.STARTED)
        ) {
            if (result.granted) viewModel.start() else viewModel.microphonePermissionDenied()
        }
    }
    val facePermissionLauncher = rememberLauncherForActivityResult(ActivityResultContracts.RequestPermission()) { granted ->
        if (currentScreen == ProductScreen.FACE_TO_FACE_WORKBENCH &&
            lifecycleOwner.lifecycle.currentState.isAtLeast(Lifecycle.State.STARTED)
        ) {
            faceViewModel.microphonePermissionResult(granted)
        } else {
            facePermissionPolicy.clear()
            facePermissionPolicy.consumeResult(granted)
        }
    }
    val startSolo: () -> Unit = {
        if (currentScreen == ProductScreen.INTERPRETATION_WORKBENCH &&
            lifecycleOwner.lifecycle.currentState.isAtLeast(Lifecycle.State.STARTED)
        ) {
            if (context.checkSelfPermission(Manifest.permission.RECORD_AUDIO) == PackageManager.PERMISSION_GRANTED) {
                viewModel.start()
            } else if (soloPermissionPolicy.request(MicrophonePermissionAction.ContinuousStart)) {
                soloPermissionLauncher.launch(Manifest.permission.RECORD_AUDIO)
            }
        }
    }
    val requestFaceMicrophone: (MicrophonePermissionAction) -> Unit = { action ->
        if (currentScreen == ProductScreen.FACE_TO_FACE_WORKBENCH &&
            lifecycleOwner.lifecycle.currentState.isAtLeast(Lifecycle.State.STARTED)
        ) {
            if (context.checkSelfPermission(Manifest.permission.RECORD_AUDIO) == PackageManager.PERMISSION_GRANTED) {
                facePermissionPolicy.clear()
                faceViewModel.runMicrophoneAction(action)
            } else if (facePermissionPolicy.request(action)) {
                facePermissionLauncher.launch(Manifest.permission.RECORD_AUDIO)
            }
        }
    }
    val productShell = ProductNavigationPolicy.shellFor(navigationMode, screen, homeFirst = BuildConfig.DEBUG)
    BackHandler(enabled = stack.canPop) {
        stack = stack.pop()
    }

    Scaffold(
        containerColor = MaterialTheme.colorScheme.background,
        bottomBar = {
            if (productShell.showBottomBar) {
                if (navigationMode == ProductNavigationMode.USER) {
                    ProductBottomBar(
                        destinations = productShell.destinations,
                        selected = ProductNavigationPolicy.selectedDestination(screen),
                        onSelect = { stack = stack.selectPrimary(it) },
                    )
                } else {
                    AdminBottomBar(
                        destinations = productShell.destinations,
                        selected = ProductNavigationPolicy.selectedDestination(screen),
                        onSelect = { stack = stack.selectPrimary(it) },
                    )
                }
            }
        },
    ) { padding ->
        ProductScreenContent(
            screen = screen,
            onStopInterpretation = { soloPermissionPolicy.clear(); viewModel.cancel() },
            onStopFaceToFace = { facePermissionPolicy.clear(); faceViewModel.cancel() },
            sessionScreen = if (BuildConfig.DEBUG && screen == ProductScreen.HISTORY) stack.workbench ?: screen else screen,
        ) { displayedScreen, active ->
        when (displayedScreen) {
            ProductScreen.TRANSLATE -> TranslationHome(
                modifier = Modifier.padding(padding),
                interpretationPhase = interpretationState.phase,
                onLanguagePair = { source, target ->
                    viewModel.setLanguages(source, target)
                    stack = if (BuildConfig.DEBUG) stack.push(ProductScreen.INTERPRETATION_WORKBENCH) else stack.selectPrimary(ProductDestination.INTERPRETATION)
                },
                onInterpretation = { stack = if (BuildConfig.DEBUG) stack.push(ProductScreen.INTERPRETATION_WORKBENCH) else stack.selectPrimary(ProductDestination.INTERPRETATION) },
                onFaceToFace = { stack = if (BuildConfig.DEBUG) stack.push(ProductScreen.FACE_TO_FACE_WORKBENCH) else stack.selectPrimary(ProductDestination.FACE_TO_FACE) },
                onProfile = { stack = stack.push(ProductScreen.ACCOUNT) },
            )
            ProductScreen.INTERPRETATION_WORKBENCH, ProductScreen.FACE_TO_FACE_WORKBENCH -> {
                val faceToFace = displayedScreen == ProductScreen.FACE_TO_FACE_WORKBENCH
                val openArchive: (String?) -> Unit = { id ->
                    historyTargetSessionId = id
                    stack = stack.push(ProductScreen.HISTORY)
                }
                if (livePreferences != null) {
                    val history by historyViewModel.state.collectAsStateWithLifecycle()
                    LiveTranslation(
                        faceToFace = faceToFace,
                        solo = viewModel,
                        face = faceViewModel,
                        active = active,
                        startSolo = startSolo,
                        requestMicrophone = requestFaceMicrophone,
                        onModeChange = { selectFace ->
                            stack = stack.selectPrimary(if (selectFace) ProductDestination.FACE_TO_FACE else ProductDestination.INTERPRETATION)
                        },
                        onArchive = openArchive,
                        onAccount = { stack = stack.push(ProductScreen.ACCOUNT) },
                        recentSessions = history.sessions.filter { session -> history.pendingDeletes.none { it.session.id == session.id } },
                        accountId = accountState.user?.id,
                        documentExport = documentExport,
                        preferences = livePreferences,
                        modifier = Modifier.padding(padding),
                    )
                } else if (faceToFace) {
                    FaceToFaceWorkbench(Modifier.padding(padding), { openArchive(it) }, faceViewModel, requestFaceMicrophone,
                        onExit = { stack = stack.pop() }, accountUserId = accountState.user?.id, documentExport = documentExport)
                } else {
                    SoloWorkbench(Modifier.padding(padding), viewModel, startSolo,
                        onExit = { stack = stack.selectPrimary(ProductDestination.FACE_TO_FACE) }, onViewHistory = { openArchive(it) },
                        accountUserId = accountState.user?.id, documentExport = documentExport)
                }
            }
            ProductScreen.HISTORY -> {
                if (BuildConfig.DEBUG) {
                    val faceState by faceViewModel.state.collectAsStateWithLifecycle()
                    val sessionLabel = when (stack.workbench) {
                        ProductScreen.INTERPRETATION_WORKBENCH -> when (interpretationState.phase) {
                            SessionPhase.RUNNING -> "录音中"
                            SessionPhase.PAUSED -> "已暂停"
                            SessionPhase.STARTING, SessionPhase.STOPPING -> "翻译中"
                            else -> null
                        }
                        ProductScreen.FACE_TO_FACE_WORKBENCH -> when {
                            faceState.captureActive -> "录音中"
                            faceState.phase == FaceToFacePhase.PAUSED -> "已暂停"
                            faceState.phase in setOf(FaceToFacePhase.PROCESSING, FaceToFacePhase.LISTENING, FaceToFacePhase.STOPPING) -> "翻译中"
                            else -> null
                        }
                        else -> null
                    }
                    LiveArchive(historyViewModel, historyTargetSessionId, { stack = stack.pop() }, sessionLabel, Modifier.padding(padding))
                } else HistoryPage(Modifier.padding(padding), historyViewModel, historyTargetSessionId, autoSync = true)
            }
            ProductScreen.PROFILE, ProductScreen.ACCOUNT -> {
                val openHistory = {
                    historyTargetSessionId = null
                    stack = stack.push(ProductNavigationPolicy.accountSecondaryScreen(AccountSecondaryDestination.HISTORY))
                }
                val openService = { stack = stack.push(ProductNavigationPolicy.accountSecondaryScreen(AccountSecondaryDestination.SERVICE_SETTINGS)) }
                if (BuildConfig.DEBUG && !accountState.signedIn) {
                    LiveWelcome(accountViewModel, { stack = stack.push(ProductScreen.ACCOUNT_ABOUT) }, Modifier.padding(padding))
                } else if (BuildConfig.DEBUG) {
                    LiveAccountHome(
                        viewModel = accountViewModel,
                        onBack = { stack = stack.pop() },
                        onIdentity = { stack = stack.push(ProductScreen.ACCOUNT_IDENTITY) },
                        onEntitlement = { stack = stack.push(ProductScreen.ACCOUNT_ENTITLEMENT) },
                        onUsage = { stack = stack.push(ProductScreen.ACCOUNT_USAGE) },
                        onRedeem = { stack = stack.push(ProductScreen.ACCOUNT_REDEMPTION) },
                        onHistory = openHistory,
                        onPreferences = { stack = stack.push(ProductScreen.ACCOUNT_SETTINGS) },
                        onSecurity = { stack = stack.push(ProductScreen.ACCOUNT_SECURITY) },
                        onAbout = { stack = stack.push(ProductScreen.ACCOUNT_ABOUT) },
                        onServiceSettings = openService,
                        modifier = Modifier.padding(padding),
                    )
                } else AccountPage(
                    modifier = Modifier.padding(padding),
                    onBack = { stack = stack.pop() },
                    onUsage = { stack = stack.push(ProductScreen.ACCOUNT_ENTITLEMENT) },
                    onHistory = openHistory,
                    onSettings = { stack = stack.push(ProductScreen.ACCOUNT_SETTINGS) },
                    onServiceSettings = openService,
                    onSecurity = { stack = stack.push(ProductScreen.ACCOUNT_SECURITY) },
                    onAbout = { stack = stack.push(ProductScreen.ACCOUNT_ABOUT) },
                    onRedeemNavigate = { stack = stack.push(ProductScreen.ACCOUNT_REDEMPTION) },
                    onRetry = { accountViewModel.loadEntitlementDetails() },
                    accountViewModel = accountViewModel,
                    showServiceSettings = false,
                    showBack = displayedScreen == ProductScreen.ACCOUNT,
                )
            }
            ProductScreen.ACCOUNT_IDENTITY -> LiveAccountIdentity(accountViewModel, { stack = stack.pop() }, Modifier.padding(padding))
            ProductScreen.ACCOUNT_ENTITLEMENT -> {
                val redeem = { stack = stack.push(ProductScreen.ACCOUNT_REDEMPTION) }
                if (BuildConfig.DEBUG) LiveEntitlement(accountViewModel, { stack = stack.pop() }, redeem,
                    { stack = stack.push(ProductScreen.ACCOUNT_USAGE) }, Modifier.padding(padding))
                else AccountEntitlementPage(Modifier.padding(padding), { stack = stack.pop() }, redeem, accountViewModel)
            }
            ProductScreen.ACCOUNT_REDEMPTION -> {
                if (BuildConfig.DEBUG) LiveRedemption(accountViewModel, { stack = stack.pop() }, Modifier.padding(padding))
                else AccountRedemptionPage(Modifier.padding(padding), { stack = stack.pop() }, accountViewModel)
            }
            ProductScreen.ACCOUNT_SECURITY -> {
                if (BuildConfig.DEBUG) LivePrivacy(accountViewModel, historyViewModel, { stack = stack.pop() },
                    onBeforeExit = { documentExport?.invalidateAccount?.invoke() }, modifier = Modifier.padding(padding))
                else AccountSecurityPage(Modifier.padding(padding), { stack = stack.pop() }, accountViewModel)
            }
            ProductScreen.ACCOUNT_USAGE -> {
                if (BuildConfig.DEBUG) LiveUsage(accountViewModel, { stack = stack.pop() }, Modifier.padding(padding))
                else AccountUsagePage(Modifier.padding(padding), { stack = stack.pop() }, accountViewModel)
            }
            ProductScreen.ACCOUNT_SETTINGS -> {
                if (livePreferences != null) LiveSettings(livePreferences, historyViewModel, themeMode, onSelectThemeMode,
                    { stack = stack.pop() }, Modifier.padding(padding))
                else AccountSettingsPage(
                    modifier = Modifier.padding(padding),
                    onBack = { stack = stack.pop() },
                    onServiceSettings = { stack = stack.push(ProductScreen.ENDPOINT_SETTINGS) },
                    accountViewModel = accountViewModel,
                    themeMode = themeMode,
                    onSelectThemeMode = onSelectThemeMode,
                )
            }
            ProductScreen.ACCOUNT_ABOUT -> {
                if (BuildConfig.DEBUG) LiveAbout(appUpdateViewModel, { stack = stack.pop() }, onInstallUpdate, Modifier.padding(padding))
                else AppAboutPage(Modifier.padding(padding), { stack = stack.pop() }, appUpdateViewModel, onInstallUpdate)
            }
            ProductScreen.ADMIN_TEST -> AdminTestPage(
                modifier = Modifier.padding(padding),
                accountState = accountState,
                onPreviewUserExperience = { accountViewModel.setPreviewingUserExperience(true) },
                onAccount = { stack = stack.push(ProductScreen.ACCOUNT) },
                showEndpointSettings = EndpointSettingsAccessPolicy.adminTestSettingsVisible(navigationMode, BuildConfig.DEBUG),
                onEndpointSettings = { stack = stack.push(ProductScreen.ENDPOINT_SETTINGS) },
            )
            ProductScreen.ENDPOINT_SETTINGS -> EndpointSettingsPage(
                modifier = Modifier.padding(padding),
                onBack = { stack = stack.pop() },
            )
        }
        }
    }
    automaticUpdatePrompt?.takeUnless { updateDownloading }?.let { update ->
        AppUpdatePromptDialog(
            update = update,
            onUpdate = appUpdateViewModel::downloadFromAutomaticPrompt,
            onIgnoreVersion = appUpdateViewModel::ignoreAutomaticPromptVersion,
            onDisableAutomaticPrompts = appUpdateViewModel::disableAutomaticPrompts,
        )
    }
    (updateState as? AppUpdateState.Downloading)?.let { downloading ->
        AppUpdateDownloadDialog(downloading)
    }
}

@Composable
private fun AppUpdateDownloadDialog(state: AppUpdateState.Downloading) {
    val fraction = state.progress?.fraction
    val detail = when {
        state.verifying -> "正在校验更新包，请勿退出。"
        fraction != null -> "正在下载更新：${(fraction * 100).toInt().coerceIn(0, 100)}%${formatUpdateDownloadSpeed(state.progress)}"
        else -> "正在下载更新包，请勿退出。"
    }
    AlertDialog(
        onDismissRequest = {},
        title = { Text(if (state.verifying) "正在校验" else "正在下载更新") },
        text = {
            Column {
                Text(detail)
                if (fraction == null || state.verifying) {
                    LinearProgressIndicator(modifier = Modifier.fillMaxWidth().padding(top = 16.dp))
                } else {
                    LinearProgressIndicator(
                        progress = { fraction.coerceIn(0f, 1f) },
                        modifier = Modifier.fillMaxWidth().padding(top = 16.dp),
                    )
                }
            }
        },
        confirmButton = {},
    )
}

private fun formatUpdateDownloadSpeed(progress: com.verba.interpretation.update.AppUpdateProgress?): String = progress?.bytesPerSecond
    ?.takeIf { it > 0 }
    ?.let { " · %.1f MB/s".format(java.util.Locale.ROOT, it / 1024f / 1024f) }
    .orEmpty()

@Composable
private fun AppUpdatePromptDialog(
    update: com.verba.interpretation.update.AppUpdateInfo,
    onUpdate: () -> Unit,
    onIgnoreVersion: () -> Unit,
    onDisableAutomaticPrompts: () -> Unit,
) {
    AlertDialog(
        onDismissRequest = { if (!update.forceUpdate) onIgnoreVersion() },
        title = { Text(if (update.forceUpdate) "需要更新" else "发现新版本 ${update.versionName}") },
        text = {
            Column {
                Text("本次更新内容", style = MaterialTheme.typography.titleSmall, fontWeight = FontWeight.SemiBold)
                Text(
                    update.releaseNotes.ifBlank { "优化应用体验与稳定性。" },
                    modifier = Modifier.padding(top = 8.dp),
                )
            }
        },
        confirmButton = { Button(onClick = onUpdate) { Text("立即更新") } },
        dismissButton = if (update.forceUpdate) null else {
            {
                Row {
                    TextButton(onClick = onIgnoreVersion) { Text("忽略此版本") }
                    TextButton(onClick = onDisableAutomaticPrompts) { Text("不再提示") }
                }
            }
        },
    )
}

@Composable
private fun AdminBottomBar(
    destinations: List<ProductDestination>,
    selected: ProductDestination,
    onSelect: (ProductDestination) -> Unit,
) {
    NavigationBar(containerColor = MaterialTheme.colorScheme.surface, tonalElevation = 0.dp) {
        destinations.forEach { destination ->
            NavigationBarItem(
                selected = selected == destination,
                onClick = { onSelect(destination) },
                icon = { Icon(destination.adminIcon(), contentDescription = null) },
                label = { Text(destination.label, maxLines = 1) },
                modifier = Modifier.semantics {
                    contentDescription = "${destination.label}页"
                    stateDescription = if (selected == destination) "已选择" else "未选择"
                },
            )
        }
    }
}

private fun ProductDestination.adminIcon(): ImageVector = when (this) {
    ProductDestination.ADMIN_TEST -> Icons.Outlined.Science
    ProductDestination.PROFILE -> Icons.Outlined.PersonOutline
    else -> error("AdminBottomBar does not support $this")
}

@Composable
private fun TranslationHome(
    modifier: Modifier,
    interpretationPhase: SessionPhase,
    onLanguagePair: (String, String) -> Unit,
    onInterpretation: () -> Unit,
    onFaceToFace: () -> Unit,
    onProfile: () -> Unit,
) {
    LazyColumn(
        modifier = modifier.fillMaxSize(),
        contentPadding = PaddingValues(horizontal = 20.dp, vertical = 18.dp),
        verticalArrangement = Arrangement.spacedBy(16.dp),
    ) {
        if (BuildConfig.DEBUG) {
            item {
                Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically) {
                    Column(Modifier.weight(1f)) {
                        Text("翻译", style = MaterialTheme.typography.headlineMedium)
                        Text("选择一种交流方式", style = MaterialTheme.typography.bodyMedium, color = MaterialTheme.colorScheme.onSurfaceVariant)
                    }
                    IconButton(onClick = onProfile, modifier = Modifier.semantics { contentDescription = "我的" }) {
                        Icon(Icons.Outlined.PersonOutline, contentDescription = null)
                    }
                }
            }
        } else {
        item { ConnectionStatusCard(interpretationPhase) }
        item { SectionLabel("语言快捷入口", "常用语言对") }
        item {
            Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(12.dp)) {
                LanguagePairCard(
                    modifier = Modifier.weight(1f),
                    source = "中文",
                    target = "English",
                    onClick = { onLanguagePair("zh", "en") },
                )
                LanguagePairCard(
                    modifier = Modifier.weight(1f),
                    source = "English",
                    target = "中文",
                    onClick = { onLanguagePair("en", "zh") },
                )
            }
        }
        }
        if (!BuildConfig.DEBUG) item { SectionLabel("选择模式", "适合不同交流场景") }
        item {
            ProductModeCard(
                icon = Icons.Outlined.GraphicEq,
                eyebrow = "连续聆听",
                title = "实时同传",
                description = "演讲、会议或视频的连续双语字幕，可选择耳机播放位置。",
                actionLabel = "进入同传工作台",
                onClick = onInterpretation,
            )
        }
        item {
            ProductModeCard(
                icon = Icons.Outlined.Groups,
                eyebrow = "双向交流",
                title = if (BuildConfig.DEBUG) "对话翻译" else "面对面翻译",
                description = "双方按方向自然交谈，字幕分侧显示并定向播放。",
                actionLabel = "进入面对面工作台",
                onClick = onFaceToFace,
            )
        }
        item {
            Row(
                Modifier.fillMaxWidth().padding(top = 4.dp),
                horizontalArrangement = Arrangement.spacedBy(10.dp),
                verticalAlignment = Alignment.Top,
            ) {
                Icon(Icons.Outlined.Shield, contentDescription = null, tint = MaterialTheme.colorScheme.primary)
                Text(
                    "语音仅在翻译期间处理。结束工作台或离开应用会停止当前会话。",
                    style = MaterialTheme.typography.bodySmall,
                    color = MaterialTheme.colorScheme.onSurfaceVariant,
                )
            }
        }
    }
}

@Composable
private fun ConnectionStatusCard(phase: SessionPhase) {
    val connected = phase == SessionPhase.RUNNING
    val connecting = phase == SessionPhase.STARTING || phase == SessionPhase.STOPPING
    val title = when {
        connected -> "实时服务已连接"
        connecting -> "正在连接实时服务"
        else -> "服务待连接"
    }
    val supporting = when {
        connected -> "同传会话正在进行"
        connecting -> "正在建立或结束安全会话"
        else -> "开始翻译时自动连接"
    }
    LiquidGlassSurface(
        modifier = Modifier.fillMaxWidth().semantics { contentDescription = "连接状态：$title。$supporting" },
        shape = RoundedCornerShape(18.dp),
    ) {
        Row(
            Modifier.padding(horizontal = 16.dp, vertical = 14.dp),
            horizontalArrangement = Arrangement.spacedBy(12.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Surface(
                shape = CircleShape,
                color = if (connected) MaterialTheme.colorScheme.primary else MaterialTheme.colorScheme.surfaceVariant,
            ) {
                Icon(
                    Icons.Outlined.CloudQueue,
                    contentDescription = null,
                    modifier = Modifier.padding(9.dp).size(20.dp),
                    tint = if (connected) MaterialTheme.colorScheme.onPrimary else MaterialTheme.colorScheme.onSurfaceVariant,
                )
            }
            Column(Modifier.weight(1f)) {
                Text(title, style = MaterialTheme.typography.titleSmall, fontWeight = FontWeight.SemiBold)
                Text(supporting, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
            }
            Box(
                Modifier.size(9.dp).clip(CircleShape).background(
                    if (connected) MaterialTheme.colorScheme.primary else MaterialTheme.colorScheme.outlineVariant,
                ),
            )
        }
    }
}

@Composable
private fun LanguagePairCard(modifier: Modifier, source: String, target: String, onClick: () -> Unit) {
    LiquidGlassSurface(
        onClick = onClick,
        modifier = modifier.heightIn(min = 126.dp).semantics {
            contentDescription = "$source 翻译为 $target，进入同传工作台"
        },
        shape = RoundedCornerShape(22.dp),
    ) {
        Column(Modifier.padding(16.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
            Icon(Icons.Outlined.Language, contentDescription = null, tint = MaterialTheme.colorScheme.primary)
            Text(source, style = MaterialTheme.typography.titleMedium, fontWeight = FontWeight.SemiBold)
            Row(verticalAlignment = Alignment.CenterVertically) {
                Icon(Icons.Outlined.SwapHoriz, contentDescription = null, modifier = Modifier.size(18.dp))
                Spacer(Modifier.width(6.dp))
                Text(target, style = MaterialTheme.typography.bodyMedium, color = MaterialTheme.colorScheme.onSurfaceVariant)
            }
        }
    }
}

@Composable
private fun ProductModeCard(
    icon: ImageVector,
    eyebrow: String,
    title: String,
    description: String,
    actionLabel: String,
    onClick: () -> Unit,
) {
    LiquidGlassSurface(
        onClick = onClick,
        modifier = Modifier.fillMaxWidth().semantics { contentDescription = "$actionLabel。$description" },
        shape = RoundedCornerShape(24.dp),
    ) {
        Row(
            Modifier.padding(18.dp),
            horizontalArrangement = Arrangement.spacedBy(16.dp),
            verticalAlignment = Alignment.Top,
        ) {
            Surface(shape = RoundedCornerShape(16.dp), color = MaterialTheme.colorScheme.primaryContainer) {
                Icon(icon, contentDescription = null, modifier = Modifier.padding(13.dp).size(26.dp), tint = MaterialTheme.colorScheme.primary)
            }
            Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(5.dp)) {
                Text(eyebrow, style = MaterialTheme.typography.labelMedium, color = MaterialTheme.colorScheme.primary)
                Text(title, style = MaterialTheme.typography.titleLarge, fontWeight = FontWeight.SemiBold)
                Text(description, style = MaterialTheme.typography.bodyMedium, color = MaterialTheme.colorScheme.onSurfaceVariant)
                Text(actionLabel, style = MaterialTheme.typography.labelLarge, color = MaterialTheme.colorScheme.primary, modifier = Modifier.padding(top = 5.dp))
            }
            Icon(Icons.Outlined.ChevronRight, contentDescription = null, tint = MaterialTheme.colorScheme.outline)
        }
    }
}

@Composable
private fun SectionLabel(title: String, supporting: String) {
    Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.SpaceBetween, verticalAlignment = Alignment.Bottom) {
        Text(title, style = MaterialTheme.typography.titleMedium, fontWeight = FontWeight.SemiBold, modifier = Modifier.semantics { heading() })
        Text(supporting, style = MaterialTheme.typography.labelMedium, color = MaterialTheme.colorScheme.onSurfaceVariant)
    }
}

@Composable
private fun WorkbenchHeader(title: String, status: String, onExit: () -> Unit, onMore: (() -> Unit)? = null) {
    Row(
        Modifier.fillMaxWidth().padding(horizontal = 8.dp, vertical = 6.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        IconButton(onClick = onExit, modifier = Modifier.semantics { contentDescription = "退出$title" }) {
            Icon(Icons.Filled.Close, contentDescription = null)
        }
        Column(Modifier.weight(1f)) {
            Text(title, style = MaterialTheme.typography.titleLarge, fontWeight = FontWeight.SemiBold)
            Text(status, style = MaterialTheme.typography.labelMedium, color = MaterialTheme.colorScheme.primary)
        }
        if (onMore != null) {
            IconButton(onClick = onMore, modifier = Modifier.semantics { contentDescription = "${title}更多选项" }) {
                Icon(Icons.Filled.MoreVert, contentDescription = null)
            }
        } else {
            Text(BrandConfig.shortName, style = MaterialTheme.typography.labelMedium, color = MaterialTheme.colorScheme.onSurfaceVariant)
            Spacer(Modifier.width(8.dp))
        }
    }
}

@Composable
private fun SoloWorkbench(
    modifier: Modifier,
    viewModel: InterpretationViewModel,
    startWithPermission: () -> Unit,
    onExit: () -> Unit,
    onViewHistory: (String) -> Unit,
    accountUserId: String?,
    documentExport: ConversationExportAction?,
) {
    val state by viewModel.state.collectAsStateWithLifecycle()
    Box(modifier.fillMaxSize()) {
    InterpretationScreen(
        model = InterpretationUiMapper.map(state),
        onExit = onExit,
        onStart = startWithPermission,
        onPause = viewModel::pause,
        onResume = viewModel::resume,
        onFinish = viewModel::finish,
        onReset = viewModel::clearError,
        onSetLanguages = viewModel::setLanguages,
        onSwapLanguages = viewModel::swapLanguages,
        onSaveToHistory = viewModel::saveCurrentToHistory,
        onRetryHistorySave = viewModel::retryHistorySave,
        onExport = { format ->
            if (accountUserId != null && viewModel.isAccountBound(accountUserId)) documentExport?.export?.invoke(viewModel.state.value.exportSnapshot(), format)
        },
        documentExportBusy = documentExport?.busy == true,
        modifier = Modifier.fillMaxSize(),
        overlayContent = {
            LocalHistorySaveFeedback(
                state = state.localHistorySave,
                canOpenHistory = state.phase == SessionPhase.IDLE || state.phase == SessionPhase.ERROR,
                onViewHistory = onViewHistory,
                onRetry = viewModel::retryHistorySave,
                modifier = Modifier.align(Alignment.TopCenter).padding(top = 8.dp),
            )
        },
    )
    /* Save feedback is hosted inside the reading overlay, above the operation row. */
    /*
    LocalHistorySaveFeedback(
        state.localHistorySave,
        canOpenHistory = state.phase == SessionPhase.IDLE || state.phase == SessionPhase.ERROR,
        onViewHistory = onViewHistory,
        modifier = Modifier.align(Alignment.BottomCenter),
    )
    */
    }
}

@Composable
private fun WorkbenchSummary(title: String, detail: String, icon: ImageVector, modifier: Modifier = Modifier) {
    Row(
        modifier.fillMaxWidth().padding(vertical = 4.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Icon(icon, contentDescription = null, modifier = Modifier.size(18.dp), tint = MaterialTheme.colorScheme.primary)
        Spacer(Modifier.width(9.dp))
        Text(title, style = MaterialTheme.typography.labelLarge, fontWeight = FontWeight.SemiBold)
        Text(" · $detail", style = MaterialTheme.typography.labelLarge, color = MaterialTheme.colorScheme.onSurfaceVariant)
    }
}

@Composable
private fun WorkbenchActionDock(content: @Composable ColumnScope.() -> Unit) {
    Surface(
        color = MaterialTheme.colorScheme.surface,
        shadowElevation = 8.dp,
        tonalElevation = 0.dp,
        shape = RoundedCornerShape(topStart = 24.dp, topEnd = 24.dp),
        modifier = Modifier.fillMaxWidth(),
    ) {
        Column(
            Modifier.fillMaxWidth().padding(horizontal = 20.dp, vertical = 14.dp),
            horizontalAlignment = Alignment.CenterHorizontally,
            content = content,
        )
    }
}

@Composable
private fun LanguageSelector(modifier: Modifier, selected: Boolean, title: String, enabled: Boolean, onClick: () -> Unit) {
    Card(
        onClick = onClick,
        enabled = enabled,
        modifier = modifier,
        shape = RoundedCornerShape(14.dp),
        colors = CardDefaults.cardColors(
            containerColor = if (selected) MaterialTheme.colorScheme.primaryContainer else MaterialTheme.colorScheme.surface,
            disabledContainerColor = if (selected) MaterialTheme.colorScheme.primaryContainer.copy(alpha = 0.6f) else MaterialTheme.colorScheme.surface.copy(alpha = 0.6f),
        ),
        border = androidx.compose.foundation.BorderStroke(
            1.dp,
            if (selected) MaterialTheme.colorScheme.primary.copy(alpha = 0.35f) else MaterialTheme.colorScheme.outlineVariant,
        ),
    ) {
        Row(Modifier.padding(horizontal = 12.dp, vertical = 15.dp), verticalAlignment = Alignment.CenterVertically) {
            Text(title, style = MaterialTheme.typography.labelLarge, maxLines = 1, overflow = TextOverflow.Ellipsis)
        }
    }
}

@Composable
private fun SoloPrimaryAction(phase: SessionPhase, startWithPermission: () -> Unit, viewModel: InterpretationViewModel, modifier: Modifier = Modifier) {
    when (phase) {
        SessionPhase.IDLE -> Button(onClick = startWithPermission, modifier = modifier.height(52.dp)) {
            Icon(Icons.Filled.Mic, contentDescription = null, modifier = Modifier.size(18.dp))
            Spacer(Modifier.width(8.dp))
            Text("开始同传")
        }
        SessionPhase.STARTING, SessionPhase.RUNNING -> Button(onClick = viewModel::pause, modifier = modifier.height(52.dp)) {
            Icon(Icons.Filled.Pause, contentDescription = null, modifier = Modifier.size(18.dp))
            Spacer(Modifier.width(8.dp))
            Text("暂停")
        }
        SessionPhase.PAUSED -> Button(onClick = viewModel::resume, modifier = modifier.height(52.dp)) {
            Icon(Icons.Filled.PlayArrow, contentDescription = null, modifier = Modifier.size(18.dp))
            Spacer(Modifier.width(8.dp))
            Text("继续")
        }
        SessionPhase.ERROR -> Button(onClick = viewModel::clearError, modifier = modifier.height(52.dp)) {
            Icon(Icons.Filled.Refresh, contentDescription = null, modifier = Modifier.size(18.dp))
            Spacer(Modifier.width(8.dp))
            Text("重置")
        }
        SessionPhase.STOPPING -> Text("正在结束并完成剩余字幕", style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
    }
}

@Composable
private fun FaceToFaceWorkbench(
    modifier: Modifier,
    onViewHistory: (String) -> Unit,
    faceViewModel: FaceToFaceViewModel,
    requestMicrophone: (MicrophonePermissionAction) -> Unit,
    onExit: () -> Unit,
    accountUserId: String?,
    documentExport: ConversationExportAction?,
) {
    val state by faceViewModel.state.collectAsStateWithLifecycle()
    val permissionPolicy = faceViewModel.microphonePermissionPolicy

    Box(modifier.fillMaxSize()) {
        FaceToFaceScreen(
            state = state,
            viewModel = faceViewModel,
            requestMicrophone = requestMicrophone,
            clearMicrophoneRequest = permissionPolicy::clear,
            onExit = onExit,
            onSaveToHistory = faceViewModel::saveCurrentToHistory,
            onRetryHistorySave = faceViewModel::retryHistorySave,
            onExport = { format ->
                if (accountUserId != null && faceViewModel.isAccountBound(accountUserId)) documentExport?.export?.invoke(faceViewModel.state.value.exportSnapshot(), format)
            },
            documentExportBusy = documentExport?.busy == true,
            modifier = Modifier.fillMaxSize(),
        )
        LocalHistorySaveFeedback(
            state.localHistorySave,
            canOpenHistory = state.phase == FaceToFacePhase.IDLE || state.phase == FaceToFacePhase.ERROR,
            onViewHistory = onViewHistory,
            onRetry = faceViewModel::retryHistorySave,
            modifier = Modifier
                .align(Alignment.TopCenter)
                .padding(top = 74.dp, bottom = 148.dp),
        )
    }
}

@Composable
private fun AdminTestPage(
    modifier: Modifier,
    accountState: AccountUiState,
    onPreviewUserExperience: () -> Unit,
    onAccount: () -> Unit,
    showEndpointSettings: Boolean,
    onEndpointSettings: () -> Unit,
) {
    LazyColumn(
        modifier = modifier.fillMaxSize(),
        contentPadding = PaddingValues(horizontal = 20.dp, vertical = 16.dp),
        verticalArrangement = Arrangement.spacedBy(14.dp),
    ) {
        item {
            Surface(shape = RoundedCornerShape(20.dp), color = MaterialTheme.colorScheme.tertiaryContainer, modifier = Modifier.fillMaxWidth()) {
                Column(Modifier.padding(18.dp)) {
                    Text("管理员测试版", style = MaterialTheme.typography.titleLarge, fontWeight = FontWeight.SemiBold)
                    Text(
                        "当前登录角色：${accountState.user?.role?.name?.lowercase() ?: "未知"}。页面导航不授予任何服务端权限。",
                        style = MaterialTheme.typography.bodyMedium,
                        color = MaterialTheme.colorScheme.onTertiaryContainer,
                        modifier = Modifier.padding(top = 4.dp),
                    )
                }
            }
        }
        item {
            Text("测试入口", style = MaterialTheme.typography.titleMedium, fontWeight = FontWeight.SemiBold)
            Text(
                "管理操作仍由 Cloud API 的 RBAC、权益与翻译 session token 在服务端校验；本应用不提供隐藏入口或客户端权限绕过。",
                style = MaterialTheme.typography.bodyMedium,
                color = MaterialTheme.colorScheme.onSurfaceVariant,
                modifier = Modifier.padding(top = 6.dp),
            )
        }
        item {
            Button(onClick = onPreviewUserExperience, modifier = Modifier.fillMaxWidth()) { Text("预览正式用户版") }
        }
        item {
            OutlinedButton(onClick = onAccount, modifier = Modifier.fillMaxWidth()) { Text("账户与权益") }
        }
        if (showEndpointSettings) {
            item {
                OutlinedButton(onClick = onEndpointSettings, modifier = Modifier.fillMaxWidth()) { Text("测试服务地址") }
            }
        }
    }
}

@Composable
private fun AccountUsagePage(modifier: Modifier, onBack: () -> Unit, accountViewModel: AccountViewModel) {
    val state by accountViewModel.state.collectAsStateWithLifecycle()
    LaunchedEffect(Unit) { accountViewModel.loadUsage() }
    AccountUsageScreen(
        overview = state.overview,
        usage = state.usage,
        loading = state.loading,
        message = state.message,
        onBack = onBack,
        onLoadMore = { accountViewModel.loadUsage(offset = state.usage?.items?.size ?: 0) },
        modifier = modifier,
    )
}

@Composable
private fun AccountEntitlementPage(
    modifier: Modifier,
    onBack: () -> Unit,
    onRedeemNavigate: () -> Unit,
    accountViewModel: AccountViewModel,
) {
    val state by accountViewModel.state.collectAsStateWithLifecycle()
    LaunchedEffect(Unit) { accountViewModel.loadEntitlementDetails() }
    AccountEntitlementScreen(
        state = state,
        onBack = onBack,
        onRedeemNavigate = onRedeemNavigate,
        onRetry = accountViewModel::loadEntitlementDetails,
        modifier = modifier,
    )
}

@Composable
private fun AccountRedemptionPage(
    modifier: Modifier,
    onBack: () -> Unit,
    accountViewModel: AccountViewModel,
) {
    val state by accountViewModel.state.collectAsStateWithLifecycle()
    AccountRedemptionScreen(
        state = state,
        onBack = onBack,
        onCodeChange = accountViewModel::updateRedeemCode,
        onRedeem = accountViewModel::redeem,
        modifier = modifier,
    )
}

@Composable
private fun AccountSecurityPage(
    modifier: Modifier,
    onBack: () -> Unit,
    accountViewModel: AccountViewModel,
    onBeforeAccountExit: () -> Unit = {},
) {
    val state by accountViewModel.state.collectAsStateWithLifecycle()
    val securityState by accountViewModel.securityState.collectAsStateWithLifecycle()
    LaunchedEffect(Unit) { accountViewModel.loadSecurity() }
    AccountSecurityScreen(
        state = securityState,
        username = state.identityProfile?.username ?: state.overview?.username ?: state.user?.username,
        onBack = onBack,
        onRefresh = accountViewModel::loadSecurity,
        onLogout = { onBeforeAccountExit(); accountViewModel.logout() },
        modifier = modifier,
    )
}

@Composable
private fun AppAboutPage(
    modifier: Modifier,
    onBack: () -> Unit,
    updateViewModel: AppUpdateViewModel,
    onInstallUpdate: (android.content.Intent) -> Unit,
) {
    val state by updateViewModel.state.collectAsStateWithLifecycle()
    AppAboutScreen(
        state = state,
        onBack = onBack,
        onCheck = updateViewModel::check,
        onDownload = {
            when (val current = state) {
                is AppUpdateState.Available -> updateViewModel.download(current.update)
                is AppUpdateState.ReadyToInstall -> onInstallUpdate(updateViewModel.installerIntent(current.apkUri))
                else -> updateViewModel.check()
            }
        },
        modifier = modifier,
    )
}

@Composable
private fun AccountSettingsPage(
    modifier: Modifier,
    onBack: () -> Unit,
    accountViewModel: AccountViewModel,
    onServiceSettings: () -> Unit = {},
    themeMode: ThemeMode = ThemeMode.SYSTEM,
    onSelectThemeMode: (ThemeMode) -> Unit = {},
    onBeforeAccountExit: () -> Unit = {},
) {
    val state by accountViewModel.state.collectAsStateWithLifecycle()
    LaunchedEffect(Unit) { accountViewModel.loadIdentityProfile() }
    val identityProfile = state.identityProfile
    AccountIdentitySettingsScreen(
        username = identityProfile?.username ?: state.overview?.username ?: state.user?.username.orEmpty(),
        loading = state.loading,
        message = state.message,
        onBack = onBack,
        onDeleteAccount = { confirmation -> onBeforeAccountExit(); accountViewModel.deleteAccount(confirmation) },
        isAdmin = state.isAdmin,
        modifier = modifier,
        identityProfile = identityProfile,
        showServiceSettings = EndpointSettingsAccessPolicy.endpointEditingEnabled(BuildConfig.DEBUG),
        onServiceSettings = onServiceSettings,
        themeMode = themeMode,
        onSelectThemeMode = onSelectThemeMode,
    )
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
private fun AccountPage(
    modifier: Modifier,
    onBack: () -> Unit,
    onUsage: () -> Unit,
    onHistory: () -> Unit,
    onSettings: () -> Unit,
    onServiceSettings: () -> Unit,
    onSecurity: () -> Unit,
    onAbout: () -> Unit,
    onRedeemNavigate: () -> Unit,
    onRetry: () -> Unit,
    accountViewModel: AccountViewModel,
    showBack: Boolean = true,
    showServiceSettings: Boolean = true,
    onBeforeAccountExit: () -> Unit = {},
) {
    val state by accountViewModel.state.collectAsStateWithLifecycle()
    val latestLoginIdentifier by accountViewModel.latestLoginIdentifier.collectAsStateWithLifecycle()
    if (state.signedIn) {
        // 兑换不再在首页直接提交：onRedeemNavigate 进入独立兑换页；
        // 退出登录已移至账户与安全页，这里仅保留原参数兼容。
        AccountScreen(
            state = state,
            onBack = onBack,
            onUsage = onUsage,
            onHistory = onHistory,
            onSettings = onSettings,
            onServiceSettings = onServiceSettings,
            onLogout = { onBeforeAccountExit(); accountViewModel.logout() },
            modifier = modifier,
            showServiceSettings = showServiceSettings,
            onSecurity = onSecurity,
            onAbout = onAbout,
            onRetry = onRetry,
            onRedeemNavigate = onRedeemNavigate,
            showBack = showBack,
        )
        return
    }
    val entitlement = state.entitlement
    val entitlementText = when {
        entitlement == null -> "暂无可用权益。注册后可获得 3 天试用，也可兑换权益码。"
        entitlement.kind == "trial" -> "试用中，至 ${entitlement.expiresAt}"
        else -> "权益有效，至 ${entitlement.expiresAt}"
    }
    Column(modifier.fillMaxSize()) {
        TopAppBar(
            title = { Text("账户与权益", fontWeight = FontWeight.SemiBold) },
            navigationIcon = { IconButton(onClick = onBack) { Icon(Icons.AutoMirrored.Filled.ArrowBack, contentDescription = "返回我的") } },
            colors = TopAppBarDefaults.topAppBarColors(containerColor = MaterialTheme.colorScheme.background),
        )
        LazyColumn(
            modifier = Modifier.fillMaxSize(),
            contentPadding = PaddingValues(horizontal = 20.dp, vertical = 14.dp),
            verticalArrangement = Arrangement.spacedBy(14.dp),
        ) {
            item {
                Surface(shape = RoundedCornerShape(20.dp), color = MaterialTheme.colorScheme.primaryContainer, modifier = Modifier.fillMaxWidth()) {
                    Column(Modifier.padding(18.dp)) {
                        Text(state.user?.username ?: "未登录", style = MaterialTheme.typography.titleLarge, fontWeight = FontWeight.SemiBold)
                        Text(entitlementText, style = MaterialTheme.typography.bodyMedium, color = MaterialTheme.colorScheme.onPrimaryContainer, modifier = Modifier.padding(top = 4.dp))
                    }
                }
            }
            if (!state.signedIn) {
                item {
                    AuthenticationForm(
                        loading = state.loading,
                        registration = state.registration,
                        onLogin = accountViewModel::login,
                        onRequestCaptcha = accountViewModel::requestRegistrationCaptcha,
                        onSubmitCaptcha = accountViewModel::confirmRegistrationCaptcha,
                        onRefreshCaptcha = accountViewModel::refreshRegistrationCaptcha,
                        onEditDetails = accountViewModel::returnToRegistrationDetails,
                        initialIdentifier = latestLoginIdentifier,
                    )
                }
            }
            state.message?.let { message ->
                item {
                    Surface(shape = RoundedCornerShape(14.dp), color = MaterialTheme.colorScheme.errorContainer) {
                        Text("账户状态暂时无法更新，请稍后重试。", color = MaterialTheme.colorScheme.onErrorContainer, modifier = Modifier.fillMaxWidth().padding(14.dp))
                    }
                }
            }
            item {
                Text("网络不可用、登录过期或权益失效时，无法开始新的云端翻译会话。", style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
            }
        }
    }
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
private fun EndpointSettingsPage(modifier: Modifier, onBack: () -> Unit) {
    val context = LocalContext.current
    val settings = remember(context) { EndpointSettings(context) }
    var endpoints by remember { mutableStateOf(settings.current()) }
    var httpUrl by remember(endpoints) { mutableStateOf(endpoints.httpUrl) }
    var webSocketUrl by remember(endpoints) { mutableStateOf(endpoints.webSocketUrl) }
    val cloudSettings = remember(context) { CloudEndpointSettings(context) }
    var cloudUrl by remember { mutableStateOf(cloudSettings.current()) }
    var message by remember { mutableStateOf<String?>(null) }
    var checking by remember { mutableStateOf(false) }
    val scope = rememberCoroutineScope()

    Column(modifier.fillMaxSize()) {
        TopAppBar(
            title = { Text("测试服务地址", fontWeight = FontWeight.SemiBold) },
            navigationIcon = {
                IconButton(onClick = onBack) { Icon(Icons.AutoMirrored.Filled.ArrowBack, contentDescription = "返回我的") }
            },
            colors = TopAppBarDefaults.topAppBarColors(containerColor = MaterialTheme.colorScheme.background),
        )
        LazyColumn(
            modifier = Modifier.fillMaxSize(),
            contentPadding = PaddingValues(horizontal = 20.dp, vertical = 14.dp),
            verticalArrangement = Arrangement.spacedBy(14.dp),
        ) {
            item {
                Surface(shape = RoundedCornerShape(18.dp), color = MaterialTheme.colorScheme.primaryContainer) {
                    Row(Modifier.padding(16.dp), horizontalArrangement = Arrangement.spacedBy(12.dp), verticalAlignment = Alignment.Top) {
                        Icon(Icons.Outlined.Science, contentDescription = null, tint = MaterialTheme.colorScheme.primary)
                        Column {
                            Text("仅用于测试连接", style = MaterialTheme.typography.titleSmall, fontWeight = FontWeight.SemiBold)
                            Text("保存后，新会话将使用新地址。不会更改正在进行的翻译。", style = MaterialTheme.typography.bodySmall)
                        }
                    }
                }
            }
            item {
                OutlinedTextField(
                    value = httpUrl,
                    onValueChange = { httpUrl = it },
                    label = { Text("HTTP 地址") },
                    supportingText = { Text("Agent health 检查地址") },
                    singleLine = true,
                    modifier = Modifier.fillMaxWidth(),
                )
            }
            item {
                OutlinedTextField(
                    value = webSocketUrl,
                    onValueChange = { webSocketUrl = it },
                    label = { Text("WebSocket 地址") },
                    supportingText = { Text("实时翻译服务地址") },
                    singleLine = true,
                    modifier = Modifier.fillMaxWidth(),
                )
            }
            item {
                OutlinedTextField(
                    value = cloudUrl,
                    onValueChange = { cloudUrl = it },
                    label = { Text("Cloud API 地址") },
                    supportingText = { Text("账户、权益与翻译会话服务") },
                    singleLine = true,
                    modifier = Modifier.fillMaxWidth(),
                )
            }
            item {
                Text(
                    "仅 Debug 构建可修改地址；Release 固定使用内置生产端点。",
                    style = MaterialTheme.typography.bodySmall,
                    color = MaterialTheme.colorScheme.onSurfaceVariant,
                )
            }
            item {
                Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(10.dp)) {
                    Button(
                        onClick = {
                            settings.save(httpUrl, webSocketUrl).onSuccess { validatedEndpoints ->
                                cloudSettings.save(cloudUrl).onSuccess {
                                    endpoints = validatedEndpoints
                                    message = "地址已保存。"
                                }.onFailure { message = it.message }
                            }.onFailure { message = it.message }
                        },
                        modifier = Modifier.weight(1f),
                    ) { Text("保存地址") }
                    OutlinedButton(
                        onClick = {
                            settings.deriveWebSocketUrl(httpUrl).onSuccess { webSocketUrl = it }.onFailure { message = it.message }
                        },
                        modifier = Modifier.weight(1f),
                    ) { Text("推导 WS") }
                }
            }
            item {
                Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(10.dp)) {
                    OutlinedButton(
                        onClick = {
                            endpoints = settings.restoreDefaults()
                            httpUrl = endpoints.httpUrl
                            webSocketUrl = endpoints.webSocketUrl
                            cloudUrl = cloudSettings.restoreDefaults()
                            message = "已恢复默认地址。"
                        },
                        modifier = Modifier.weight(1f),
                    ) { Text("恢复默认") }
                    OutlinedButton(
                        enabled = !checking,
                        onClick = {
                            settings.validate(httpUrl, webSocketUrl).onSuccess { config ->
                                checking = true
                                message = "正在检查…"
                                scope.launch {
                                    val result = withContext(Dispatchers.IO) { settings.checkHealth(config) }
                                    checking = false
                                    message = result.fold(onSuccess = { "Health 检查成功。" }, onFailure = { it.message })
                                }
                            }.onFailure { message = it.message }
                        },
                        modifier = Modifier.weight(1f),
                    ) { Text(if (checking) "检查中…" else "Health 检查") }
                }
            }
            message?.let { value ->
                item {
                    val positive = value.contains("成功") || value.contains("已")
                    Surface(
                        shape = RoundedCornerShape(14.dp),
                        color = if (positive) MaterialTheme.colorScheme.primaryContainer else MaterialTheme.colorScheme.errorContainer,
                        modifier = Modifier.semantics { contentDescription = "服务地址状态：$value" },
                    ) {
                        Text(
                            value,
                            color = if (positive) MaterialTheme.colorScheme.onPrimaryContainer else MaterialTheme.colorScheme.onErrorContainer,
                            modifier = Modifier.fillMaxWidth().padding(14.dp),
                        )
                    }
                }
            }
        }
    }
}

@Composable
private fun ErrorSurface(message: String, modifier: Modifier = Modifier) {
    Surface(modifier = modifier.fillMaxWidth(), shape = RoundedCornerShape(14.dp), color = MaterialTheme.colorScheme.errorContainer) {
        Text(message, color = MaterialTheme.colorScheme.onErrorContainer, style = MaterialTheme.typography.bodySmall, modifier = Modifier.padding(12.dp))
    }
}

@Composable
private fun TranscriptTitle(title: String, count: Int, modifier: Modifier = Modifier) {
    Row(
        modifier.fillMaxWidth().padding(top = 4.dp, bottom = 8.dp),
        horizontalArrangement = Arrangement.SpaceBetween,
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Text(title, style = MaterialTheme.typography.titleMedium, fontWeight = FontWeight.SemiBold, modifier = Modifier.semantics { heading() })
        Text(if (count == 0) "等待开始" else "$count 段", style = MaterialTheme.typography.labelMedium, color = MaterialTheme.colorScheme.onSurfaceVariant)
    }
}

@Composable
private fun FaceTranscriptFeed(
    turns: List<FaceToFaceTurn>,
    activeSide: FaceToFaceSide? = null,
    captureLevel: Float = 0f,
    waveTuning: WaveTuning = WaveTuning(),
    modifier: Modifier = Modifier,
) {
    TranscriptFeed(
        itemCount = turns.size,
        updateToken = turns.transcriptToken { it.id to listOf(it.sourceText, it.translatedText, it.finished).hashCode() },
        modifier = modifier,
        emptyLabel = "对话字幕会按双方方向显示在这里",
    ) {
        items(turns, key = { it.id }) { turn -> FaceSubtitleBubble(turn, isActive = !turn.finished && turn.side == activeSide, captureLevel = captureLevel, waveTuning = waveTuning) }
    }
}

@Composable
private fun FaceSubtitleBubble(turn: FaceToFaceTurn, isActive: Boolean = false, captureLevel: Float = 0f, waveTuning: WaveTuning = WaveTuning()) {
    val isRight = turn.side == FaceToFaceSide.RIGHT
    val sourceLanguage = if (isRight) "English" else "中文"
    val targetLanguage = if (isRight) "中文" else "English"
    val identityColor = if (isRight) Color(0xFFB4765A) else MaterialTheme.colorScheme.primary
    Column(
        Modifier.fillMaxWidth().padding(vertical = 5.dp),

        horizontalAlignment = if (isRight) Alignment.End else Alignment.Start,
    ) {
        Text(
            "$sourceLanguage  ·  $sourceLanguage → $targetLanguage",
            style = MaterialTheme.typography.labelSmall,
            color = identityColor,
            modifier = Modifier.padding(horizontal = 2.dp, vertical = 3.dp),
        )
        LiveTranslationBubble(
            active = isActive,
            audioLevel = captureLevel,
            borderColor = identityColor,
            waveTuning = waveTuning,
            modifier = Modifier.fillMaxWidth(0.88f).semantics {
                contentDescription = "$sourceLanguage 字幕。原文${turn.sourceText.ifEmpty { "等待识别" }}。译文${turn.translatedText.ifEmpty { "等待翻译" }}"
            },
        ) {
            SubtitleContent(turn.sourceText, turn.translatedText, turn.finished)
        }
    }
}

private data class WaveTuning(
    val minAmplitudeDp: Float = 1.2f,
    val maxAmplitudeDp: Float = 8.0f,
    val sensitivity: Float = 3500f,
    val periodMs: Float = 900f,
)

@Composable
private fun WaveTuningDialog(value: WaveTuning, onChange: (WaveTuning) -> Unit, onDismiss: () -> Unit) {
    var minimum by remember(value) { mutableStateOf(value.minAmplitudeDp.toString()) }
    var maximum by remember(value) { mutableStateOf(value.maxAmplitudeDp.toString()) }
    var sensitivity by remember(value) { mutableStateOf(value.sensitivity.toString()) }
    var period by remember(value) { mutableStateOf(value.periodMs.toString()) }
    fun number(text: String, fallback: Float): Float = text.toFloatOrNull()?.takeIf { it > 0f } ?: fallback
    AlertDialog(
        onDismissRequest = onDismiss,
        title = { Text("波浪调试") },
        text = {
            Column(verticalArrangement = Arrangement.spacedBy(10.dp)) {
                Text("仅 Debug APK 可见；输入数值后立即应用。", style = MaterialTheme.typography.bodySmall)
                OutlinedTextField(minimum, { minimum = it; onChange(value.copy(minAmplitudeDp = number(it, value.minAmplitudeDp))) }, label = { Text("最小波幅 dp") }, singleLine = true)
                OutlinedTextField(maximum, { maximum = it; onChange(value.copy(maxAmplitudeDp = number(it, value.maxAmplitudeDp))) }, label = { Text("最大波幅 dp") }, singleLine = true)
                OutlinedTextField(sensitivity, { sensitivity = it; onChange(value.copy(sensitivity = number(it, value.sensitivity))) }, label = { Text("音量灵敏度（越小越灵敏）") }, singleLine = true)
                OutlinedTextField(period, { period = it; onChange(value.copy(periodMs = number(it, value.periodMs).coerceIn(200f, 3000f))) }, label = { Text("波浪周期 ms") }, singleLine = true)
            }
        },
        confirmButton = { TextButton(onClick = onDismiss) { Text("完成") } },
    )
}

@Composable
private fun LiveTranslationBubble(
    active: Boolean,
    audioLevel: Float,
    borderColor: Color,
    waveTuning: WaveTuning = WaveTuning(),
    modifier: Modifier = Modifier,
    content: @Composable ColumnScope.() -> Unit,
) {
    val transition = rememberInfiniteTransition(label = "liveBubbleBorder")
    val phase by transition.animateFloat(
        initialValue = 0f,
        targetValue = (2f * Math.PI).toFloat(),
        animationSpec = infiniteRepeatable(tween(durationMillis = waveTuning.periodMs.toInt(), easing = LinearEasing)),
        label = "liveBubblePhase",
    )
    Box(modifier) {
        Surface(
            shape = RoundedCornerShape(14.dp),
            color = MaterialTheme.colorScheme.surface,
            border = if (active) null else androidx.compose.foundation.BorderStroke(1.dp, borderColor.copy(alpha = 0.25f)),
            modifier = Modifier.fillMaxSize(),
        ) { Column(content = content) }
        if (active) {
            Canvas(Modifier.matchParentSize()) {
                val strokeWidth = 1.6.dp.toPx()
                val inset = strokeWidth / 2f + 2.dp.toPx()
                val width = size.width - inset * 2f
                val height = size.height - inset * 2f
                val corner = 14.dp.toPx()
                val tunedLevel = (audioLevel * (3500f / waveTuning.sensitivity)).coerceIn(0f, 1f)
                val amplitude = waveTuning.minAmplitudeDp.dp.toPx() + tunedLevel * (waveTuning.maxAmplitudeDp - waveTuning.minAmplitudeDp).coerceAtLeast(0f).dp.toPx()
                val path = Path()
                val segments = 18
                fun waveX(x: Float, baseY: Float, direction: Float): Float =
                    baseY + kotlin.math.sin((x / width) * segments * Math.PI + phase) .toFloat() * amplitude * direction
                fun waveY(y: Float, baseX: Float, direction: Float): Float =
                    baseX + kotlin.math.sin((y / height) * segments * Math.PI + phase + 1.2f).toFloat() * amplitude * direction

                path.moveTo(inset + corner, waveX(corner, inset, -1f))
                for (step in 1..segments) {
                    val x = inset + corner + (width - corner * 2f) * step / segments
                    path.lineTo(x, waveX(x - inset, inset, -1f))
                }
                for (step in 1..segments) {
                    val y = inset + corner + (height - corner * 2f) * step / segments
                    path.lineTo(waveY(y - inset, inset + width, 1f), y)
                }
                for (step in segments downTo 0) {
                    val x = inset + corner + (width - corner * 2f) * step / segments
                    path.lineTo(x, waveX(x - inset, inset + height, 1f))
                }
                for (step in segments downTo 0) {
                    val y = inset + corner + (height - corner * 2f) * step / segments
                    path.lineTo(waveY(y - inset, inset, -1f), y)
                }
                path.close()
                drawPath(path, color = borderColor.copy(alpha = 0.78f), style = Stroke(width = strokeWidth))
            }
        }
    }
}

@Composable
private fun SoloTranscriptFeed(turns: List<SubtitleTurn>, modifier: Modifier = Modifier) {
    TranscriptFeed(
        itemCount = turns.size,
        updateToken = turns.transcriptToken { it.id to listOf(it.sourceText, it.translatedText, it.finished).hashCode() },
        modifier = modifier,
        emptyLabel = "开始同传后，双语字幕会显示在这里",
    ) {
        items(turns, key = { it.id }) { turn ->
            Column(Modifier.fillMaxWidth().padding(vertical = 5.dp), horizontalAlignment = Alignment.Start) {
                Text(
                    "${turn.sourceLanguage.languageLabel()} → ${turn.targetLanguage.languageLabel()}",
                    style = MaterialTheme.typography.labelSmall,
                    color = MaterialTheme.colorScheme.onSurfaceVariant,
                    modifier = Modifier.padding(horizontal = 8.dp, vertical = 3.dp),
                )
                Surface(
                    modifier = Modifier.fillMaxWidth(0.94f).semantics {
                        contentDescription = "原文${turn.sourceText.ifEmpty { "等待识别" }}。译文${turn.translatedText.ifEmpty { "等待翻译" }}"
                    },
                    shape = RoundedCornerShape(14.dp),
                    color = MaterialTheme.colorScheme.surface,
                    border = androidx.compose.foundation.BorderStroke(1.dp, MaterialTheme.colorScheme.outlineVariant),
                ) {
                    SubtitleContent(turn.sourceText, turn.translatedText, turn.finished)
                }
            }
        }
    }
}

@Composable
private fun SubtitleContent(sourceText: String, translatedText: String, finished: Boolean) {
    Column(Modifier.padding(horizontal = 16.dp, vertical = 14.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
        Text(sourceText.ifEmpty { "正在聆听…" }, style = MaterialTheme.typography.bodyMedium, color = MaterialTheme.colorScheme.onSurfaceVariant)
        Text(translatedText.ifEmpty { "等待翻译…" }, style = MaterialTheme.typography.titleMedium, fontWeight = FontWeight.Medium)
        if (finished) Text("已完成", style = MaterialTheme.typography.labelSmall, color = MaterialTheme.colorScheme.primary)
    }
}

@Composable
private fun TranscriptFeed(
    itemCount: Int,
    updateToken: Int,
    modifier: Modifier,
    emptyLabel: String,
    content: androidx.compose.foundation.lazy.LazyListScope.() -> Unit,
) {
    val listState = rememberLazyListState()
    var followState by remember { mutableStateOf(ChatFollowState()) }
    var previousItemCount by remember { mutableIntStateOf(itemCount) }
    var previousUpdateToken by remember { mutableIntStateOf(updateToken) }
    var scrollRequest by remember { mutableIntStateOf(0) }
    val atLatest by remember(listState) { derivedStateOf { !listState.canScrollForward } }
    val isUserDragging by listState.interactionSource.collectIsDraggedAsState()

    LaunchedEffect(Unit) {
        if (itemCount > 0) listState.scrollToItem(itemCount - 1)
    }
    LaunchedEffect(isUserDragging, atLatest) {
        followState = when {
            atLatest -> ChatFollowPolicy.reduce(followState, ChatFollowEvent.UserReachedLatest)
            isUserDragging -> ChatFollowPolicy.reduce(followState, ChatFollowEvent.UserLeftLatest)
            else -> followState
        }
    }
    LaunchedEffect(updateToken, itemCount) {
        if (updateToken != previousUpdateToken) {
            val addedItems = (itemCount - previousItemCount).coerceAtLeast(1)
            val shouldFollow = followState.followsLatest
            followState = ChatFollowPolicy.reduce(followState, ChatFollowEvent.TranscriptChanged(addedItems))
            previousUpdateToken = updateToken
            previousItemCount = itemCount
            if (shouldFollow && itemCount > 0) listState.scrollToItem(itemCount - 1)
        }
    }
    LaunchedEffect(scrollRequest) {
        if (scrollRequest > 0 && itemCount > 0) {
            listState.animateScrollToItem(itemCount - 1)
            followState = ChatFollowPolicy.reduce(followState, ChatFollowEvent.UserReachedLatest)
        }
    }

    Box(modifier.clip(RoundedCornerShape(20.dp)).background(MaterialTheme.colorScheme.background)) {
        if (itemCount == 0) {
            Column(
                Modifier.fillMaxSize().padding(24.dp),
                horizontalAlignment = Alignment.CenterHorizontally,
                verticalArrangement = Arrangement.Center,
            ) {
                Surface(shape = CircleShape, color = MaterialTheme.colorScheme.primaryContainer) {
                    Icon(Icons.Outlined.GraphicEq, contentDescription = null, modifier = Modifier.padding(14.dp).size(26.dp), tint = MaterialTheme.colorScheme.primary)
                }
                Text(emptyLabel, color = MaterialTheme.colorScheme.onSurfaceVariant, modifier = Modifier.padding(top = 12.dp))
            }
        } else {
            LazyColumn(
                state = listState,
                modifier = Modifier.fillMaxSize().semantics { contentDescription = "实时字幕记录，可向上滑动查看较早内容" },
                contentPadding = PaddingValues(horizontal = 12.dp, vertical = 10.dp),
                content = content,
            )
        }
        if (!followState.followsLatest) {
            Button(
                onClick = { scrollRequest += 1 },
                modifier = Modifier.align(Alignment.BottomCenter).padding(12.dp).semantics {
                    contentDescription = if (followState.unseenUpdates > 0) "回到最新，${followState.unseenUpdates} 条新字幕" else "回到最新字幕"
                },
                contentPadding = PaddingValues(horizontal = 16.dp, vertical = 10.dp),
            ) {
                Text(if (followState.unseenUpdates > 0) "回到最新 · ${followState.unseenUpdates} 条" else "回到最新")
            }
        }
    }
}

private inline fun <T> List<T>.transcriptToken(transform: (T) -> Any): Int = fold(1) { result, item -> 31 * result + transform(item).hashCode() }

private fun SessionPhase.label(): String = when (this) {
    SessionPhase.IDLE -> "准备就绪"
    SessionPhase.STARTING -> "正在连接"
    SessionPhase.RUNNING -> "翻译中"
    SessionPhase.PAUSED -> "已暂停"
    SessionPhase.STOPPING -> "正在结束"
    SessionPhase.ERROR -> "需要处理错误"
}

private fun String.languageLabel(): String = when (this) {
    "zh" -> "中文"
    "en" -> "English"
    else -> this
}

private fun PlaybackRoute.label(): String = when (this) {
    PlaybackRoute.LEFT -> "左耳"
    PlaybackRoute.RIGHT -> "右耳"
    PlaybackRoute.BOTH -> "双耳"
    PlaybackRoute.CAPTIONS -> "仅字幕"
}
