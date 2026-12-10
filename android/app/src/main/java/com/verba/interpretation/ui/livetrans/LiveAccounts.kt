package com.verba.interpretation.ui.livetrans

import androidx.activity.compose.BackHandler
import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.pager.HorizontalPager
import androidx.compose.foundation.pager.rememberPagerState
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.outlined.AccountCircle
import androidx.compose.material.icons.outlined.CardGiftcard
import androidx.compose.material.icons.outlined.FolderOpen
import androidx.compose.material.icons.outlined.Lock
import androidx.compose.material.icons.outlined.Settings
import androidx.compose.material.icons.rounded.BarChart
import androidx.compose.material.icons.rounded.CreditCard
import androidx.compose.material.icons.rounded.Email
import androidx.compose.material.icons.rounded.Tune
import androidx.compose.material.icons.rounded.Update
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.res.painterResource
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import com.verba.interpretation.BuildConfig
import com.verba.interpretation.R
import com.verba.interpretation.ui.AccountViewModel
import com.verba.interpretation.ui.RedeemUiState
import com.verba.interpretation.ui.RedemptionCodePolicy
import com.verba.interpretation.ui.TranslationLanguage
import com.verba.interpretation.ui.account.AuthenticationForm
import com.verba.interpretation.ui.account.entitlementSummary
import com.verba.interpretation.ui.account.formatAccountTime
import com.verba.interpretation.ui.account.formatDuration
import com.verba.interpretation.ui.design.LiveDivider
import com.verba.interpretation.ui.design.LiveGroup
import com.verba.interpretation.ui.design.LiveMark
import com.verba.interpretation.ui.design.LivePage
import com.verba.interpretation.ui.design.LivePrimary
import com.verba.interpretation.ui.design.LiveRow
import com.verba.interpretation.ui.design.LiveSerif
import kotlinx.coroutines.launch

@Composable
internal fun LiveWelcome(viewModel: AccountViewModel, onAbout: () -> Unit, modifier: Modifier = Modifier) {
    var showingForm by rememberSaveable { mutableStateOf(false) }
    val state by viewModel.state.collectAsStateWithLifecycle()
    val identifier by viewModel.latestLoginIdentifier.collectAsStateWithLifecycle()
    val colors = MaterialTheme.colorScheme
    BackHandler(showingForm) { viewModel.clearMessage(); showingForm = false }
    if (showingForm) {
        LivePage("登录与注册", { viewModel.clearMessage(); showingForm = false }, modifier.testTag("live-sign-in")) {
            AuthenticationForm(
                loading = state.loading,
                registration = state.registration,
                onLogin = viewModel::login,
                onRequestCaptcha = viewModel::requestRegistrationCaptcha,
                onSubmitCaptcha = viewModel::confirmRegistrationCaptcha,
                onRefreshCaptcha = viewModel::refreshRegistrationCaptcha,
                onEditDetails = viewModel::returnToRegistrationDetails,
                initialIdentifier = identifier,
            )
            state.message?.let { Text(it, color = colors.error, style = MaterialTheme.typography.bodySmall) }
        }
        return
    }
    Box(modifier.fillMaxSize().background(colors.background).testTag("live-welcome")) {
        Column(Modifier.align(Alignment.Center).widthIn(max = 360.dp).verticalScroll(rememberScrollState()).padding(25.dp),
            horizontalAlignment = Alignment.CenterHorizontally, verticalArrangement = Arrangement.spacedBy(11.dp)) {
            LiveMark(Modifier.size(70.dp))
            Text("译路随行", fontFamily = LiveSerif, fontSize = 38.sp, color = colors.onBackground)
            Text("实时翻译，随时开口。", color = colors.onSurfaceVariant, style = MaterialTheme.typography.bodyMedium)
        }
        Column(Modifier.align(Alignment.BottomCenter).widthIn(max = 440.dp).fillMaxWidth().padding(start = 22.dp, end = 22.dp, bottom = 30.dp),
            horizontalAlignment = Alignment.CenterHorizontally, verticalArrangement = Arrangement.spacedBy(6.dp)) {
            LivePrimary("登录 / 注册", { showingForm = true })
            TextButton(onAbout) { Text("关于与更新") }
        }
    }
}

@Composable
internal fun LiveAccountHome(
    viewModel: AccountViewModel,
    onBack: () -> Unit,
    onIdentity: () -> Unit,
    onEntitlement: () -> Unit,
    onUsage: () -> Unit,
    onRedeem: () -> Unit,
    onHistory: () -> Unit,
    onPreferences: () -> Unit,
    onSecurity: () -> Unit,
    onAbout: () -> Unit,
    onServiceSettings: () -> Unit,
    modifier: Modifier = Modifier,
) {
    val state by viewModel.state.collectAsStateWithLifecycle()
    val user = state.user ?: return
    val username = state.identityProfile?.username ?: state.overview?.username ?: user.username
    val email = state.identityProfile?.email?.takeUnless(String::isBlank) ?: user.email
    LaunchedEffect(user.id) { viewModel.refreshOverview() }
    LivePage("设置", onBack, modifier.testTag("live-account")) {
        LiveGroup {
            LiveRow(email.ifBlank { username }, Icons.Outlined.AccountCircle, username.takeIf { email.isNotBlank() && it != email },
                onClick = onIdentity)
            LiveDivider()
            LiveRow("订阅与权益", Icons.Rounded.CreditCard, value = if (state.entitlement?.active == true) "已开通" else "免费", onClick = onEntitlement)
        }
        LiveGroup("账户与订阅") {
            LiveRow("个人资料", Icons.Outlined.AccountCircle, onClick = onIdentity)
            LiveDivider()
            LiveRow("用量", Icons.Rounded.BarChart, onClick = onUsage)
            LiveDivider()
            LiveRow("兑换权益码", Icons.Outlined.CardGiftcard, onClick = onRedeem)
        }
        LiveGroup("应用") {
            LiveRow("翻译存档", Icons.Outlined.FolderOpen, onClick = onHistory)
            LiveDivider()
            LiveRow("功能偏好", Icons.Rounded.Tune, onClick = onPreferences)
            LiveDivider()
            LiveRow("隐私与安全", Icons.Outlined.Lock, onClick = onSecurity)
        }
        LiveGroup("关于") {
            LiveRow("关于与更新", Icons.Rounded.Update, value = "v${BuildConfig.VERSION_CODE}", onClick = onAbout)
            LiveDivider()
            LiveRow("服务设置", Icons.Outlined.Settings, onClick = onServiceSettings)
        }
    }
}

@Composable
internal fun LiveAccountIdentity(viewModel: AccountViewModel, onBack: () -> Unit, modifier: Modifier = Modifier) {
    val state by viewModel.state.collectAsStateWithLifecycle()
    val account = state.user ?: return
    LaunchedEffect(account.id) { viewModel.loadIdentityProfile() }
    val identity = state.identityProfile
    val username = identity?.username ?: account.username
    LivePage("个人资料", onBack, modifier.testTag("live-identity")) {
        Column(Modifier.fillMaxWidth().padding(vertical = 12.dp), horizontalAlignment = Alignment.CenterHorizontally,
            verticalArrangement = Arrangement.spacedBy(12.dp)) {
            val colors = MaterialTheme.colorScheme
            Box(Modifier.size(82.dp).clip(CircleShape).background(colors.surfaceContainerHigh), contentAlignment = Alignment.Center) {
                Text(username.take(2).uppercase(), fontFamily = LiveSerif, fontSize = 26.sp, maxLines = 1)
            }
            Text(username, style = MaterialTheme.typography.titleMedium)
        }
        LiveGroup {
            LiveRow("用户名", value = username)
            LiveDivider()
            LiveRow("邮箱", Icons.Rounded.Email, value = (identity?.email ?: account.email).ifBlank { "未绑定" })
            LiveDivider()
            LiveRow("手机号", value = identity?.maskedPhone ?: "未绑定")
        }
    }
}

private data class PlanArt(val name: String, val resource: Int)
private val planArt = listOf(PlanArt("免费版", R.drawable.livetrans_plan_free), PlanArt("Pro", R.drawable.livetrans_plan_pro), PlanArt("Max", R.drawable.livetrans_plan_max))

@Composable
internal fun LiveEntitlement(viewModel: AccountViewModel, onBack: () -> Unit, onRedeem: () -> Unit, onUsage: () -> Unit, modifier: Modifier = Modifier) {
    val state by viewModel.state.collectAsStateWithLifecycle()
    val colors = MaterialTheme.colorScheme
    val pager = rememberPagerState(pageCount = { planArt.size })
    val scope = rememberCoroutineScope()
    LaunchedEffect(Unit) { viewModel.loadEntitlementDetails() }
    LivePage("订阅", onBack, modifier.testTag("live-entitlement")) {
        Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.Center) {
            planArt.forEachIndexed { index, art ->
                TextButton({ scope.launch { pager.animateScrollToPage(index) } }) {
                    Text(art.name, color = if (pager.currentPage == index) colors.onBackground else colors.onSurfaceVariant,
                        fontWeight = if (pager.currentPage == index) FontWeight.Bold else FontWeight.Normal)
                }
            }
        }
        HorizontalPager(pager, Modifier.fillMaxWidth()) { page ->
            Box(Modifier.fillMaxWidth(), contentAlignment = Alignment.Center) {
                Image(painterResource(planArt[page].resource), "${planArt[page].name} 套餐图卡",
                    Modifier.widthIn(max = 285.dp).fillMaxWidth(.85f).heightIn(max = 365.dp).clip(RoundedCornerShape(15.dp)),
                    contentScale = ContentScale.Fit)
            }
        }
        Text(if (pager.currentPage == 0) "Android 测试版使用账户已有权益和兑换码。" else "Android 测试版暂未开放此套餐购买。",
            Modifier.fillMaxWidth().padding(horizontal = 13.dp), color = colors.onSurfaceVariant,
            style = MaterialTheme.typography.bodySmall, textAlign = TextAlign.Center)
        LiveGroup("当前账户") {
            LiveRow("翻译权益", detail = entitlementSummary(state.overview?.entitlement ?: state.entitlement))
            LiveDivider()
            LiveRow("用量详情", Icons.Rounded.BarChart, onClick = onUsage)
            if (state.message != null) {
                LiveDivider()
                LiveRow("刷新权益状态", onClick = viewModel::loadEntitlementDetails)
            }
        }
        LivePrimary("输入兑换码", onRedeem)
    }
}

@Composable
internal fun LiveRedemption(viewModel: AccountViewModel, onBack: () -> Unit, modifier: Modifier = Modifier) {
    val state by viewModel.state.collectAsStateWithLifecycle()
    val mode = state.redeem
    LivePage("兑换权益码", onBack, modifier.testTag("live-redeem")) {
        OutlinedTextField(mode.code, viewModel::updateRedeemCode, Modifier.fillMaxWidth(), label = { Text("权益码") },
            singleLine = true, shape = RoundedCornerShape(14.dp), enabled = mode !is RedeemUiState.Submitting)
        when (mode) {
            is RedeemUiState.Success -> Text(mode.message, style = MaterialTheme.typography.bodyMedium)
            is RedeemUiState.Error -> Text(mode.message, color = MaterialTheme.colorScheme.error)
            else -> Unit
        }
        LivePrimary(if (mode is RedeemUiState.Submitting) "正在兑换…" else "兑换", viewModel::redeem,
            enabled = mode !is RedeemUiState.Submitting && RedemptionCodePolicy.isValid(RedemptionCodePolicy.normalize(mode.code)))
    }
}

@Composable
internal fun LiveUsage(viewModel: AccountViewModel, onBack: () -> Unit, modifier: Modifier = Modifier) {
    val state by viewModel.state.collectAsStateWithLifecycle()
    LaunchedEffect(Unit) {
        viewModel.loadUsage()
    }
    LivePage("用量", onBack, modifier.testTag("live-usage")) {
        val summary = state.overview?.usage
        LiveGroup("翻译用量") {
            LiveRow("累计时长", value = summary?.let { formatDuration(it.totalSeconds) } ?: "—")
            LiveDivider()
            LiveRow("翻译会话", value = summary?.sessionCount?.toString() ?: "—")
            LiveDivider()
            LiveRow("最近使用", value = formatAccountTime(summary?.lastUsedAt))
        }
        val items = state.usage?.items.orEmpty()
        LiveGroup("用量记录") {
            if (items.isEmpty()) LiveRow(if (state.loading) "正在加载" else "暂无用量记录")
            items.forEach { item ->
                val source = item.sourceLanguage?.let(TranslationLanguage::displayName) ?: "—"
                val target = item.targetLanguage?.let(TranslationLanguage::displayName) ?: "—"
                LiveRow("$source → $target", detail = formatAccountTime(item.startedAt), value = formatDuration(item.durationSeconds))
                LiveDivider()
            }
        }
        if ((state.usage?.total ?: 0) > items.size) LivePrimary("加载更多", { viewModel.loadUsage(offset = items.size) }, enabled = !state.loading)
        if (state.loading) CircularProgressIndicator(Modifier.align(Alignment.CenterHorizontally).size(24.dp))
    }
}
