package com.verba.interpretation.ui.livetrans

import android.content.Context
import android.content.Intent
import androidx.activity.compose.BackHandler
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.rounded.ArrowBack
import androidx.compose.material.icons.automirrored.rounded.KeyboardArrowLeft
import androidx.compose.material.icons.automirrored.rounded.KeyboardArrowRight
import androidx.compose.material.icons.outlined.CalendarMonth
import androidx.compose.material.icons.outlined.Share
import androidx.compose.material.icons.rounded.Close
import androidx.compose.material.icons.rounded.MoreHoriz
import androidx.compose.material.icons.rounded.Search
import androidx.compose.material.icons.rounded.Sync
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableLongStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.selected
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import com.verba.interpretation.history.HistorySession
import com.verba.interpretation.ui.HistorySyncStatus
import com.verba.interpretation.ui.HistoryViewModel
import com.verba.interpretation.ui.TranslationLanguage
import com.verba.interpretation.ui.design.LiveAccent
import com.verba.interpretation.ui.design.LiveGroup
import com.verba.interpretation.ui.design.LiveIconButton
import com.verba.interpretation.ui.design.LiveRow
import com.verba.interpretation.ui.design.LiveTopBar
import java.time.Instant
import java.time.LocalDate
import java.time.YearMonth
import java.time.ZoneId
import java.time.format.DateTimeFormatter
import java.util.Locale

internal fun HistorySession.liveTitle() = title?.takeIf { it.isNotBlank() } ?: when (kind) {
    "face_to_face" -> "面对面翻译"
    else -> "同传记录"
}

private val localTime = DateTimeFormatter.ofPattern("HH:mm", Locale.ROOT)
private val fullTime = DateTimeFormatter.ofPattern("yyyy/MM/dd HH:mm", Locale.ROOT)
private fun Long.archiveDate() = Instant.ofEpochMilli(this).atZone(ZoneId.systemDefault())
private fun HistorySession.day() = createdAtMillis.archiveDate().toLocalDate()

internal enum class ArchiveView(val label: String) { MONTH("月视图"), YEAR("年视图"), LIST("列表") }

/** Date headers and weekday offsets follow the device timezone, including older saved sessions. */
internal fun monthCells(month: YearMonth): List<LocalDate?> {
    val offset = month.atDay(1).dayOfWeek.value % 7
    val occupied = month.lengthOfMonth() + offset
    val padded = ((occupied + 6) / 7) * 7
    return List(padded) { index -> (index - offset + 1).takeIf { it in 1..month.lengthOfMonth() }?.let(month::atDay) }
}

@Composable
internal fun LiveArchive(
    viewModel: HistoryViewModel,
    initialSession: String?,
    onBack: () -> Unit,
    activeTranslation: String?,
    modifier: Modifier = Modifier,
) {
    val state by viewModel.state.collectAsStateWithLifecycle()
    val context = LocalContext.current
    val colors = MaterialTheme.colorScheme
    var detailId by remember(initialSession) { mutableStateOf(initialSession) }
    var archiveView by rememberSaveable { mutableStateOf(ArchiveView.MONTH) }
    var date by rememberSaveable { mutableLongStateOf(LocalDate.now().toEpochDay()) }
    var selectedDay by rememberSaveable { mutableStateOf<Long?>(null) }
    var search by rememberSaveable { mutableStateOf(false) }
    var menu by remember { mutableStateOf(false) }
    var pendingRename by remember { mutableStateOf<HistorySession?>(null) }
    var renameValue by remember { mutableStateOf("") }
    var pendingDelete by remember { mutableStateOf<HistorySession?>(null) }
    val detail = state.visibleSessions.firstOrNull { it.id == detailId } ?: state.sessions.firstOrNull { item ->
        item.id == detailId && state.pendingDeletes.none { it.session.id == item.id }
    }
    val month = YearMonth.from(LocalDate.ofEpochDay(date))
    val byDay = remember(state.visibleSessions) { state.visibleSessions.groupBy(HistorySession::day) }
    val showSearchResults = search && state.query.isNotBlank()
    fun closeSearch() { search = false; viewModel.setQuery("") }
    fun back() {
        when {
            detailId != null -> detailId = null
            selectedDay != null -> selectedDay = null
            search -> closeSearch()
            else -> onBack()
        }
    }
    BackHandler(detailId != null || selectedDay != null || search) { back() }
    LaunchedEffect(Unit) { viewModel.setQuery(""); viewModel.sync() }

    Column(modifier.fillMaxSize().background(colors.background).testTag("live-archive")) {
        if (detail != null) {
            LiveTopBar("记录详情", ::back, trailing = {
                Box {
                    LiveIconButton(Icons.Rounded.MoreHoriz, "记录操作", { menu = true })
                    DropdownMenu(menu, { menu = false }) {
                        DropdownMenuItem({ Text("重命名") }, { menu = false; renameValue = detail.liveTitle(); pendingRename = detail })
                        DropdownMenuItem({ Text("分享文字") }, { menu = false; shareLiveText(context, viewModel.exportSession(detail.id), "分享会话") })
                        DropdownMenuItem({ Text("删除记录", color = colors.error) }, { menu = false; pendingDelete = detail })
                    }
                }
            })
            LiveArchiveRecord(detail, viewModel, Modifier.weight(1f))
        } else {
            Box(Modifier.fillMaxWidth().padding(horizontal = 15.dp, vertical = 7.dp)) {
                LiveIconButton(Icons.AutoMirrored.Rounded.ArrowBack, "返回", ::back, Modifier.align(Alignment.CenterStart),
                    selected = activeTranslation != null, ringColor = LiveAccent)
                Row(Modifier.align(Alignment.CenterEnd), horizontalArrangement = Arrangement.spacedBy(6.dp), verticalAlignment = Alignment.CenterVertically) {
                    if (activeTranslation != null) Text(activeTranslation, style = MaterialTheme.typography.labelSmall, color = colors.tertiary)
                    LiveIconButton(if (search) Icons.Rounded.Close else Icons.Rounded.Search, if (search) "关闭搜索" else "搜索存档", {
                        if (search) closeSearch() else search = true
                    })
                    Box {
                        LiveIconButton(Icons.Rounded.MoreHoriz, "存档视图与操作", { menu = true })
                        DropdownMenu(menu, { menu = false }) {
                            ArchiveView.entries.forEach { newView ->
                                DropdownMenuItem({ Text(newView.label) }, { archiveView = newView; selectedDay = null; menu = false })
                            }
                            HorizontalDivider()
                            DropdownMenuItem({ Text("同步存档") }, { menu = false; viewModel.sync() }, enabled = state.syncStatus != HistorySyncStatus.SYNCING,
                                leadingIcon = { Icon(Icons.Rounded.Sync, null) })
                            DropdownMenuItem({ Text(if (showSearchResults) "导出搜索结果" else "导出全部存档") }, {
                                menu = false
                                shareLiveText(context, if (showSearchResults) viewModel.exportVisibleResults() else viewModel.exportAll(), "导出存档")
                            }, enabled = state.visibleSessions.isNotEmpty())
                        }
                    }
                    if (!search) {
                        TextButton({ selectedDay = null; archiveView = if (archiveView == ArchiveView.YEAR) ArchiveView.MONTH else ArchiveView.YEAR }) {
                            Text(if (archiveView == ArchiveView.YEAR) "月" else month.year.toString())
                        }
                    }
                }
            }
            if (search) {
                OutlinedTextField(state.query, viewModel::setQuery, Modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 6.dp).testTag("live-archive-query"),
                    placeholder = { Text("搜索标题、原文、译文或语言") }, leadingIcon = { Icon(Icons.Rounded.Search, null) },
                    singleLine = true, shape = CircleShape)
            }
            LazyColumn(Modifier.weight(1f).fillMaxWidth(), contentPadding = PaddingValues(horizontal = 16.dp, vertical = 12.dp),
                verticalArrangement = Arrangement.spacedBy(9.dp)) {
                val day = selectedDay?.let(LocalDate::ofEpochDay)
                val visible = when {
                    showSearchResults || archiveView == ArchiveView.LIST -> state.visibleSessions
                    day != null -> byDay[day].orEmpty()
                    archiveView == ArchiveView.YEAR -> emptyList()
                    else -> state.visibleSessions.filter { YearMonth.from(it.day()) == month }
                }
                if (!showSearchResults && archiveView != ArchiveView.LIST && day == null) {
                    item {
                        Row(Modifier.fillMaxWidth().padding(start = 4.dp), verticalAlignment = Alignment.CenterVertically) {
                            Text(if (archiveView == ArchiveView.YEAR) "${month.year}" else "${month.monthValue}月", Modifier.weight(1f),
                                color = if (archiveView == ArchiveView.YEAR) colors.tertiary else colors.onBackground, fontSize = 32.sp, fontWeight = FontWeight.Bold)
                            LiveIconButton(Icons.AutoMirrored.Rounded.KeyboardArrowLeft, "上一${if (archiveView == ArchiveView.YEAR) "年" else "月"}", {
                                date = (if (archiveView == ArchiveView.YEAR) month.minusYears(1) else month.minusMonths(1)).atDay(1).toEpochDay()
                            })
                            Spacer(Modifier.width(6.dp))
                            LiveIconButton(Icons.AutoMirrored.Rounded.KeyboardArrowRight, "下一${if (archiveView == ArchiveView.YEAR) "年" else "月"}", {
                                date = (if (archiveView == ArchiveView.YEAR) month.plusYears(1) else month.plusMonths(1)).atDay(1).toEpochDay()
                            })
                        }
                    }
                    if (archiveView == ArchiveView.YEAR) {
                        for (quarter in 0..3) item {
                            Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(7.dp)) {
                                for (column in 1..3) {
                                    val small = YearMonth.of(month.year, quarter * 3 + column)
                                    Column(Modifier.weight(1f).clip(RoundedCornerShape(12.dp)).background(colors.surface)
                                        .clickable(role = Role.Button) { date = small.atDay(1).toEpochDay(); archiveView = ArchiveView.MONTH }
                                        .padding(horizontal = 5.dp, vertical = 8.dp)) {
                                        Text("${small.monthValue}月", Modifier.padding(horizontal = 3.dp, vertical = 3.dp), style = MaterialTheme.typography.labelSmall)
                                        LiveCalendar(small, byDay.keys, compact = true) { }
                                    }
                                }
                            }
                        }
                    } else item {
                        LiveCalendar(month, byDay.keys, compact = false) { chosen ->
                            date = chosen.toEpochDay(); selectedDay = date
                        }
                    }
                } else item {
                    Text(if (showSearchResults) "搜索结果" else if (day != null) "${day.monthValue}月${day.dayOfMonth}日" else "翻译存档",
                        Modifier.padding(horizontal = 5.dp, vertical = 5.dp), fontSize = 29.sp, fontWeight = FontWeight.Bold)
                }
                if (visible.isEmpty() && (archiveView != ArchiveView.YEAR || showSearchResults)) {
                    item {
                        LiveGroup {
                            LiveRow(if (showSearchResults) "没有匹配的记录" else "没有翻译记录",
                                Icons.Outlined.CalendarMonth, if (state.syncStatus == HistorySyncStatus.SYNCING) "正在同步本机与云端" else null)
                        }
                    }
                }
                items(visible, key = { it.id }) { session ->
                    Box(Modifier.clip(RoundedCornerShape(12.dp)).background(colors.surfaceContainerLow)) {
                        LiveRow(session.liveTitle(), detail = session.turns.firstOrNull()?.let { turn ->
                            "${TranslationLanguage.displayName(turn.sourceLanguage)} → ${TranslationLanguage.displayName(turn.targetLanguage)} · ${session.turns.size} 条"
                        }, value = session.createdAtMillis.archiveDate().format(if (showSearchResults || archiveView == ArchiveView.LIST) fullTime else localTime),
                            onClick = { detailId = session.id })
                    }
                }
                item {
                    TextButton({ date = LocalDate.now().toEpochDay(); selectedDay = null; closeSearch(); archiveView = ArchiveView.MONTH }) { Text("今天") }
                }
            }
        }
        state.errorMessage?.let { message ->
            LiveRow("存档操作未完成", detail = message, onClick = viewModel::clearError)
        }
        state.pendingDeletes.lastOrNull()?.let { pending ->
            LiveRow("已移除记录", detail = pending.session.liveTitle(), trailing = {
                TextButton({ viewModel.undoDelete(pending.session.id) }) { Text("撤销") }
            })
        }
    }
    pendingRename?.let { session ->
        AlertDialog({ pendingRename = null }, title = { Text("重命名") }, text = {
            OutlinedTextField(renameValue, { renameValue = it }, label = { Text("记录标题") }, singleLine = true)
        }, confirmButton = { TextButton({ if (viewModel.rename(session.id, renameValue)) pendingRename = null }, enabled = renameValue.isNotBlank() && renameValue.trim().length <= 80) { Text("保存") } },
            dismissButton = { TextButton({ pendingRename = null }) { Text("取消") } })
    }
    pendingDelete?.let { session ->
        AlertDialog({ pendingDelete = null }, title = { Text("删除记录？") }, text = { Text(session.liveTitle()) },
            confirmButton = { TextButton({ viewModel.requestDelete(session.id); detailId = null; pendingDelete = null }) { Text("删除", color = colors.error) } },
            dismissButton = { TextButton({ pendingDelete = null }) { Text("取消") } })
    }
}

@Composable
private fun LiveCalendar(month: YearMonth, recorded: Set<LocalDate>, compact: Boolean, onDay: (LocalDate) -> Unit) {
    val colors = MaterialTheme.colorScheme
    val today = LocalDate.now()
    val dates = remember(month) { monthCells(month) }
    Column(Modifier.fillMaxWidth()) {
        if (!compact) Row(Modifier.fillMaxWidth()) {
            listOf("日", "一", "二", "三", "四", "五", "六").forEach { day ->
                Box(Modifier.weight(1f).heightIn(min = 24.dp), contentAlignment = Alignment.Center) {
                    Text(day, color = colors.onSurfaceVariant, style = MaterialTheme.typography.labelSmall)
                }
            }
        }
        dates.chunked(7).forEach { week ->
            Row(Modifier.fillMaxWidth()) {
                week.forEach { day ->
                    val cell = if (day != null && !compact) Modifier.clickable(role = Role.Button) { onDay(day) }.semantics {
                        contentDescription = "${day.monthValue}月${day.dayOfMonth}日"
                        selected = day == today
                    } else Modifier
                    Box(Modifier.weight(1f).heightIn(min = if (compact) 13.dp else 39.dp).then(cell), contentAlignment = Alignment.Center) {
                        day?.let {
                            val textColor = if (it == today) colors.onTertiary else if (it in recorded) colors.onSurface else colors.onSurfaceVariant
                            Box(Modifier.clip(CircleShape).then(if (it == today) Modifier.background(if (compact) colors.tertiary else LiveAccent) else Modifier)
                                .padding(horizontal = if (compact) 0.dp else 6.dp, vertical = if (compact) 0.dp else 2.dp), contentAlignment = Alignment.Center) {
                                Text(it.dayOfMonth.toString(), fontSize = if (compact) 7.sp else 13.sp, lineHeight = if (compact) 10.sp else 17.sp,
                                    fontWeight = if (it in recorded) FontWeight.Bold else FontWeight.Normal, color = textColor, maxLines = 1)
                            }
                            if (!compact && it in recorded) Box(Modifier.align(Alignment.BottomCenter).padding(bottom = 2.dp).size(3.dp).clip(CircleShape).background(LiveAccent))
                        }
                    }
                }
            }
        }
    }
}

@Composable
private fun LiveArchiveRecord(session: HistorySession, viewModel: HistoryViewModel, modifier: Modifier) {
    val colors = MaterialTheme.colorScheme
    val context = LocalContext.current
    var view by rememberSaveable(session.id) { mutableStateOf(0) }
    LazyColumn(modifier.fillMaxWidth(), contentPadding = PaddingValues(horizontal = 17.dp, vertical = 12.dp), verticalArrangement = Arrangement.spacedBy(13.dp)) {
        item {
            Column(Modifier.fillMaxWidth().padding(horizontal = 4.dp), verticalArrangement = Arrangement.spacedBy(5.dp)) {
                Text(session.liveTitle(), style = MaterialTheme.typography.headlineSmall, fontWeight = FontWeight.Bold)
                Text("${session.createdAtMillis.archiveDate().format(fullTime)} · ${session.turns.size} 条字幕", style = MaterialTheme.typography.labelMedium, color = colors.onSurfaceVariant)
            }
        }
        item {
            Row(Modifier.fillMaxWidth().clip(RoundedCornerShape(13.dp)).background(colors.surface).padding(horizontal = 8.dp, vertical = 3.dp),
                horizontalArrangement = Arrangement.spacedBy(8.dp), verticalAlignment = Alignment.CenterVertically) {
                Row(Modifier.weight(1f).horizontalScroll(rememberScrollState()), horizontalArrangement = Arrangement.spacedBy(4.dp)) {
                    listOf("时间轴", "原文与译文", "译文").forEachIndexed { i, label ->
                        Text(label, Modifier.clip(CircleShape).then(if (i == view) Modifier.background(colors.primaryContainer) else Modifier)
                            .clickable(role = Role.Tab) { view = i }.semantics { selected = i == view }.padding(horizontal = 11.dp, vertical = 10.dp),
                            maxLines = 1, overflow = TextOverflow.Clip, style = MaterialTheme.typography.labelMedium)
                    }
                }
                LiveIconButton(Icons.Outlined.Share, "分享记录", { shareLiveText(context, viewModel.exportSession(session.id), "分享会话") })
            }
        }
        items(session.turns, key = { it.id }) { turn ->
            Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(10.dp)) {
                if (view == 0) Text(turn.completedAtMillis.archiveDate().format(localTime), Modifier.width(48.dp).padding(top = 12.dp),
                    style = MaterialTheme.typography.labelSmall, color = colors.tertiary)
                Column(Modifier.weight(1f).clip(RoundedCornerShape(12.dp)).background(colors.surface).padding(12.dp), verticalArrangement = Arrangement.spacedBy(6.dp)) {
                    if (view != 2) Text(turn.sourceText, style = MaterialTheme.typography.bodyMedium, fontWeight = FontWeight.SemiBold)
                    if (turn.translatedText.isNotBlank()) Text(turn.translatedText, style = MaterialTheme.typography.bodyMedium, color = colors.onSurfaceVariant)
                }
            }
        }
    }
}

internal fun shareLiveText(context: Context, text: String, chooserTitle: String) {
    if (text.isBlank()) return
    context.startActivity(Intent.createChooser(Intent(Intent.ACTION_SEND).apply {
        type = "text/plain"
        putExtra(Intent.EXTRA_TEXT, text)
    }, chooserTitle))
}
