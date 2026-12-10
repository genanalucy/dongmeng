package com.verba.interpretation.ui.livetrans

import android.app.Application
import android.graphics.Bitmap
import android.os.SystemClock
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.ui.test.assertIsDisplayed
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.test.onAllNodesWithTag
import androidx.compose.ui.test.onNodeWithContentDescription
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performTextInput
import androidx.compose.ui.test.performTouchInput
import androidx.test.core.app.ApplicationProvider
import androidx.test.platform.app.InstrumentationRegistry
import com.verba.interpretation.InterpretationApp
import com.verba.interpretation.brand.BrandSystemBars
import com.verba.interpretation.brand.ThemeMode
import com.verba.interpretation.cloud.AccountApi
import com.verba.interpretation.cloud.AccountIdentityProfile
import com.verba.interpretation.cloud.AccountOverview
import com.verba.interpretation.cloud.AuthTokens
import com.verba.interpretation.cloud.CloudDevice
import com.verba.interpretation.cloud.CloudEntitlement
import com.verba.interpretation.cloud.CloudRole
import com.verba.interpretation.cloud.CloudUser
import com.verba.interpretation.cloud.IdentityUpdateRequest
import com.verba.interpretation.cloud.RegistrationResponse
import com.verba.interpretation.cloud.SlideCaptchaChallenge
import com.verba.interpretation.cloud.TranslationSession
import com.verba.interpretation.cloud.UsagePage
import com.verba.interpretation.cloud.UsageSummary
import com.verba.interpretation.history.HistorySession
import com.verba.interpretation.history.HistorySyncResult
import com.verba.interpretation.history.HistoryTurn
import com.verba.interpretation.ui.AccountViewModel
import com.verba.interpretation.ui.HistoryRepository
import com.verba.interpretation.ui.HistoryViewModel
import com.verba.interpretation.ui.design.LiveTransTheme
import com.verba.interpretation.update.AppUpdateInfo
import com.verba.interpretation.update.AppUpdateService
import com.verba.interpretation.update.AppUpdateViewModel
import java.io.File
import kotlinx.coroutines.flow.flowOf
import org.junit.Assert.assertEquals
import org.junit.Rule
import org.junit.Test

class LiveTransNavigationTest {
    @get:Rule val compose = createComposeRule()
    private val application = ApplicationProvider.getApplicationContext<Application>()

    @Test fun navigationReachesAllFiveModulesAndUpdateCheck() {
        compose.setContent {
            BrandSystemBars(true)
            LiveTransTheme(true) {
                val account = androidx.compose.runtime.remember { AccountViewModel(application, portAccountApi) }
                val history = androidx.compose.runtime.remember { HistoryViewModel(application, portHistoryRepository) }
                val updates = androidx.compose.runtime.remember { AppUpdateViewModel(application, noUpdate) }
                InterpretationApp(accountViewModel = account, appUpdateViewModel = updates, onInstallUpdate = {},
                    historyViewModel = history, themeMode = ThemeMode.DARK, onSelectThemeMode = {})
            }
        }
        compose.waitUntil(8_000) { compose.onAllNodesWithTag("live-solo").fetchSemanticsNodes().size == 1 }
        screen("01-solo")
        compose.onNodeWithContentDescription("选择源语言").assertIsDisplayed().performClick()
        compose.onNodeWithTag("live-language-picker").assertIsDisplayed()
        screen("02-dial")
        compose.onNodeWithText("法语").performClick()
        compose.onNodeWithText("FRA").assertIsDisplayed()
        compose.onNodeWithContentDescription("面对面").performClick()
        compose.onNodeWithTag("live-face").assertIsDisplayed()
        compose.onNodeWithContentDescription("我方按住说").assertIsDisplayed()
        compose.onNodeWithContentDescription("对方按住说").assertIsDisplayed()
        screen("03-face")
        compose.onNodeWithContentDescription("翻译存档").performClick()
        compose.onNodeWithText("示例会话").assertIsDisplayed()
        screen("04-archive")
        compose.onNodeWithContentDescription("搜索存档").performClick()
        compose.onNodeWithTag("live-archive-query").performTextInput("Hello")
        compose.onNodeWithText("搜索结果").assertIsDisplayed()
        compose.onNodeWithText("示例会话").performClick()
        compose.onNodeWithText("记录详情").assertIsDisplayed()
        compose.onNodeWithText("Hello from the archive").assertIsDisplayed()
        back()
        back()
        back()
        compose.onNodeWithContentDescription("打开侧边菜单").performClick()
        compose.onNodeWithText("设置", useUnmergedTree = true).performClick()
        compose.onNodeWithTag("live-account").assertIsDisplayed()
        screen("05-account")
        compose.onNodeWithText("订阅与权益").performClick()
        compose.onNodeWithTag("live-entitlement").assertIsDisplayed()
        compose.onNodeWithContentDescription("免费版 套餐图卡").assertIsDisplayed()
        screen("06-entitlement")
        back()
        compose.onNodeWithText("功能偏好").performClick()
        compose.onNodeWithTag("live-preferences").assertIsDisplayed()
        screen("07-preferences")
        compose.onNodeWithText("字幕大小").performClick()
        compose.onNodeWithText("标准").assertIsDisplayed()
        back()
        back()
        compose.onNodeWithText("隐私与安全").performClick()
        compose.onNodeWithTag("live-privacy").assertIsDisplayed()
        screen("08-privacy")
        compose.onNodeWithText("权限").performClick()
        compose.onNodeWithText("麦克风").assertIsDisplayed()
        back()
        back()
        compose.onNodeWithText("关于与更新").performClick()
        compose.onNodeWithTag("live-about").assertIsDisplayed()
        compose.onNodeWithText("检查更新").performClick()
        compose.onNodeWithText("已是当前版本").assertIsDisplayed()
    }

    @Test fun pressAndHoldSurvivesTheRecordingStateChange() {
        val events = mutableListOf<String>()
        var recording by mutableStateOf(false)
        compose.setContent {
            LiveTransTheme(true) {
                LiveRecordButton(label = "按住说", recording = recording, enabled = true, onClick = {},
                    hold = RecordHold(
                        press = { events += "press"; recording = true },
                        release = { events += "release"; recording = false },
                        cancel = { events += "cancel"; recording = false },
                    ))
            }
        }
        val mic = compose.onNodeWithContentDescription("按住说")
        mic.performTouchInput { down(center) }
        compose.runOnIdle { assertEquals(listOf("press"), events) }
        mic.performTouchInput { up() }
        compose.runOnIdle { assertEquals(listOf("press", "release"), events) }
        mic.performTouchInput { down(center); cancel() }
        compose.runOnIdle { assertEquals(listOf("press", "release", "press", "cancel"), events) }
    }

    private fun back() = compose.onNodeWithContentDescription("返回").performClick()

    private fun screen(name: String) {
        if (InstrumentationRegistry.getArguments().getString("captureLiveTrans") != "true") return
        compose.mainClock.advanceTimeBy(350)
        compose.waitForIdle()
        val instrumentation = InstrumentationRegistry.getInstrumentation()
        instrumentation.waitForIdleSync()
        SystemClock.sleep(250) // Wait for the last Compose frame to reach the emulator compositor.
        val image = checkNotNull(instrumentation.uiAutomation.takeScreenshot())
        val output = checkNotNull(application.getExternalFilesDir("livetrans-qa"))
        File(output, "$name.png").outputStream().use { image.compress(Bitmap.CompressFormat.PNG, 100, it) }
    }
}

private val noUpdate = object : AppUpdateService {
    override fun checkForUpdate(): AppUpdateInfo? = null
}

private val portAccountApi = object : AccountApi {
    private val user = CloudUser("android-qa", "Android Preview", CloudRole.USER, "preview@example.com")
    override fun currentUser() = user
    override fun currentEntitlement(): CloudEntitlement? = null
    override fun hasCredentials() = true
    override fun accountOverview() = AccountOverview(user.username, null, UsageSummary(0, 0, null))
    override fun accountIdentityProfile() = AccountIdentityProfile(user.username, user.email, null)
    override fun usage(limit: Int, offset: Int) = UsagePage(emptyList(), 0)
    override fun devices() = emptyList<CloudDevice>()
    override fun translationSessions() = emptyList<TranslationSession>()
    override fun fetchRegistrationCaptcha(): SlideCaptchaChallenge = unused()
    override fun register(username: String, email: String, password: String, captchaId: String, captchaX: Int): RegistrationResponse = unused()
    override fun deleteAccount(username: String): Unit = unused()
    override fun login(identifier: String, password: String): AuthTokens = unused()
    override fun logout(): Unit = unused()
    override fun redeem(code: String): CloudEntitlement = unused()
    override fun updateIdentity(request: IdentityUpdateRequest): Unit = unused()
}

private val portHistoryRepository = object : HistoryRepository {
    override fun observeHistory(userId: String) = System.currentTimeMillis().let { now ->
        flowOf(listOf(HistorySession("preview-session", "interpretation", "示例会话", now,
            listOf(HistoryTurn("preview-turn", "zh", "en", "这是存档里的示例译文", "Hello from the archive", now)))))
    }
    override suspend fun sync(userId: String) = HistorySyncResult(true)
    override suspend fun renameSession(userId: String, sessionId: String, title: String, updatedAtMillis: Long): Unit = unused()
    override suspend fun deleteSession(userId: String, sessionId: String, deletedAtMillis: Long): Unit = unused()
    override suspend fun clearAll(userId: String, nowMillis: Long): Unit = unused()
}

private fun unused(): Nothing = error("Unrelated API was called while opening the redesigned UI")
