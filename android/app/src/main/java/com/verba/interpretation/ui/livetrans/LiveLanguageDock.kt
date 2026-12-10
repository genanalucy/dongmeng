package com.verba.interpretation.ui.livetrans

import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.animation.core.tween
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.foundation.Canvas
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.gestures.awaitEachGesture
import androidx.compose.foundation.gestures.awaitFirstDown
import androidx.compose.foundation.gestures.detectHorizontalDragGestures
import androidx.compose.foundation.gestures.waitForUpOrCancellation
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxScope
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.offset
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.outlined.FolderOpen
import androidx.compose.material.icons.rounded.GraphicEq
import androidx.compose.material.icons.rounded.Pause
import androidx.compose.material.icons.rounded.PlayArrow
import androidx.compose.material.icons.rounded.RecordVoiceOver
import androidx.compose.material.icons.rounded.SwapHoriz
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableFloatStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.clipToBounds
import androidx.compose.ui.draw.rotate
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Path
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.disabled
import androidx.compose.ui.semantics.onClick
import androidx.compose.ui.semantics.role
import androidx.compose.ui.semantics.selected
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import com.verba.interpretation.ui.TranslationLanguage
import com.verba.interpretation.ui.design.LiveAccent
import com.verba.interpretation.ui.design.LiveAccentLight
import com.verba.interpretation.ui.design.LiveIconButton
import com.verba.interpretation.ui.design.LiveSans
import kotlin.math.cos
import kotlin.math.roundToInt
import kotlin.math.sin

internal enum class DialSide { SOURCE, TARGET }

private data class DialLanguage(val code: String, val short: String, val name: String, val letter: Char)

private val supportedDialLanguages = TranslationLanguage.entries.map { language ->
    when (language) {
        TranslationLanguage.FRENCH -> DialLanguage(language.code, "FRA", "法语", 'F')
        TranslationLanguage.ENGLISH -> DialLanguage(language.code, "USA", "英语", 'Y')
        TranslationLanguage.VIETNAMESE -> DialLanguage(language.code, "VNM", "越南语", 'Y')
        TranslationLanguage.CHINESE -> DialLanguage(language.code, "CHN", "中文", 'Z')
    }
}.sortedWith(compareBy({ it.letter }, { it.name }))

internal fun dialLanguageOptions(otherLanguage: String): List<String> =
    supportedDialLanguages.map { it.code }.filterNot { it == otherLanguage }

private fun languageTag(code: String) = supportedDialLanguages.firstOrNull { it.code == code }?.short ?: code.uppercase()

private fun position(x: Float, y: Float, diameter: Dp, step: Dp): Modifier =
    Modifier.offset(step * x - diameter / 2, step * y - diameter / 2)

@Composable
internal fun LiveLanguageDock(
    faceToFace: Boolean,
    source: String,
    target: String,
    editable: Boolean,
    onLanguages: (String, String) -> Unit,
    onSwap: () -> Unit,
    onMode: (Boolean) -> Unit,
    onArchive: () -> Unit,
    record: @Composable (Modifier, Dp) -> Unit,
    modifier: Modifier = Modifier,
) {
    val colors = MaterialTheme.colorScheme
    var side by rememberSaveable { mutableStateOf<DialSide?>(null) }
    val openSide = side.takeIf { editable }
    val choices = dialLanguageOptions(if (openSide == DialSide.SOURCE) target else source)
        .mapNotNull { code -> supportedDialLanguages.firstOrNull { it.code == code } }
    val selectedLanguage = if (openSide == DialSide.SOURCE) source else target
    val currentLetter = supportedDialLanguages.firstOrNull { it.code == selectedLanguage }?.letter ?: 'Y'
    val swapRotation by animateFloatAsState(if (source > target) 180f else 0f, tween(450), label = "swap")

    fun pick(code: String) {
        if (openSide == DialSide.SOURCE) onLanguages(code, target)
        if (openSide == DialSide.TARGET) onLanguages(source, code)
    }

    Box(modifier.fillMaxWidth(), contentAlignment = Alignment.BottomCenter) {
        BoxWithConstraints(Modifier.widthIn(max = 500.dp).fillMaxWidth().testTag("live-language-dock")) {
            val step = maxWidth / 393f
            // Coordinates are in the 393 pt export, relative to the bottom dock.
            val dialHeight = if (faceToFace) 152f else 259f
            val openBand = if (faceToFace) 52f else 34f
            val dockHeight = dialHeight + openBand
            val modeDiameter = (step * 59f).coerceAtLeast(48.dp)
            val buttonDiameter = (step * 65f).coerceAtLeast(48.dp)
            val languageWidth = (step * 57f).coerceAtLeast(48.dp)
            val centerX = 196.5f
            Box(Modifier.fillMaxWidth().height(step * dockHeight).clipToBounds()) {
                Canvas(Modifier.matchParentSize()) {
                    val px = size.width / 393f
                    if (faceToFace) {
                        drawRect(colors.surface, topLeft = Offset(0f, openBand * px), size = Size(size.width, dialHeight * px))
                        drawRoundRect(
                            colors.surfaceContainerLow,
                            topLeft = Offset(111.3f * px, (openBand + 64.5f) * px),
                            size = Size(170.0f * px, 66.5f * px),
                            cornerRadius = androidx.compose.ui.geometry.CornerRadius(34f * px),
                        )
                    } else {
                        val center = Offset(centerX * px, (openBand + 230.3f) * px)
                        drawCircle(colors.surface, 230.48f * px, center)
                        val arcRadius = 131.86f * px
                        drawArc(colors.surfaceContainerLow, -129.8f, 79.6f, false,
                            topLeft = center - Offset(arcRadius, arcRadius), size = Size(arcRadius * 2, arcRadius * 2),
                            style = Stroke(76.09f * px, cap = StrokeCap.Round))
                        drawCircle(colors.background, 76.09f * px, Offset(29.55f * px, (openBand + 239.72f) * px))
                        drawCircle(colors.background, 76.09f * px, Offset(363.45f * px, (openBand + 239.72f) * px))
                    }
                }
                LettersAroundDial(
                    active = currentLetter,
                    faceToFace = faceToFace,
                    step = step,
                    top = openBand,
                    selectable = choices.map { it.letter }.toSet().takeIf { openSide != null }.orEmpty(),
                    onSelect = { letter -> choices.firstOrNull { it.letter == letter }?.let { pick(it.code) } },
                )
                val languageY = openBand + if (faceToFace) 34.5f else 104f
                LanguageChip(languageTag(source), "选择源语言", openSide == DialSide.SOURCE, editable,
                    { side = if (side == DialSide.SOURCE) null else DialSide.SOURCE },
                    Modifier.offset(x = step * (if (faceToFace) 47f else 46.7f) - languageWidth / 2, y = step * languageY - 24.dp),
                    languageWidth, if (faceToFace) 0f else -50f)
                LanguageChip(languageTag(target), "选择目标语言", openSide == DialSide.TARGET, editable,
                    { side = if (side == DialSide.TARGET) null else DialSide.TARGET },
                    Modifier.offset(x = step * (if (faceToFace) 345f else 346.4f) - languageWidth / 2, y = step * languageY - 24.dp),
                    languageWidth, if (faceToFace) 0f else 50f)
                if (!faceToFace) {
                    Box(position(197.7f, openBand + 101.2f, 46.dp, step).size(46.dp)
                        .clip(CircleShape).clickable(enabled = editable, role = Role.Button) { onSwap() },
                        contentAlignment = Alignment.Center) {
                        Icon(Icons.Rounded.SwapHoriz, "交换语言", Modifier.size(22.dp).rotate(swapRotation), tint = colors.secondary)
                    }
                }
                val modeY = openBand + if (faceToFace) 97.9f else 127.8f
                LiveIconButton(Icons.Rounded.GraphicEq, "同传", { side = null; onMode(false) },
                    position(if (faceToFace) 143.1f else 111.55f, modeY, modeDiameter, step), diameter = modeDiameter,
                    selected = !faceToFace, ringColor = colors.secondary)
                LiveIconButton(Icons.Rounded.RecordVoiceOver, "面对面", { side = null; onMode(true) },
                    position(if (faceToFace) 251.0f else 281.45f, modeY, modeDiameter, step), diameter = modeDiameter,
                    selected = faceToFace, ringColor = colors.primary)
                val baseY = openBand + if (faceToFace) 97.9f else 207.6f
                record(position(if (faceToFace) 49.49f else 44.32f, baseY, buttonDiameter, step), buttonDiameter)
                LiveIconButton(Icons.Outlined.FolderOpen, "翻译存档", onArchive,
                    position(if (faceToFace) 343.51f else 348.68f, baseY, buttonDiameter, step), diameter = buttonDiameter)
                AnimatedVisibility(openSide != null, enter = fadeIn(tween(300)), exit = fadeOut(tween(160))) {
                    DialLanguageStrip(
                        selectedLanguage, choices, onSelect = ::pick,
                        modifier = Modifier.fillMaxWidth().height(step * (openBand + 20f)).testTag("live-language-picker"),
                    )
                }
            }
        }
    }
}

@Composable
private fun LanguageChip(
    code: String, label: String, open: Boolean, enabled: Boolean, onClick: () -> Unit,
    modifier: Modifier, width: Dp, rotation: Float,
) {
    val colors = MaterialTheme.colorScheme
    Box(modifier.size(width, 48.dp).rotate(rotation).clip(CircleShape).clickable(enabled, role = Role.Button, onClick = onClick)
        .semantics { contentDescription = label; selected = open }, contentAlignment = Alignment.Center) {
        Text(code, modifier = if (open) Modifier.clip(CircleShape).background(colors.primary)
            .border(1.5.dp, LiveAccent, CircleShape).padding(horizontal = 8.dp, vertical = 3.dp) else Modifier,
            color = (if (open) colors.onPrimary else colors.onSurfaceVariant).copy(alpha = if (enabled) 1f else .5f),
            style = MaterialTheme.typography.labelMedium, fontWeight = FontWeight.SemiBold)
    }
}

@Composable
private fun BoxScope.LettersAroundDial(
    active: Char,
    faceToFace: Boolean,
    step: Dp,
    top: Float,
    selectable: Set<Char>,
    onSelect: (Char) -> Unit,
) {
    val colors = MaterialTheme.colorScheme
    for (delta in -3..3) {
        val letter = active + delta
        if (letter !in 'A'..'Z') continue
        val angle = Math.toRadians(delta * 8.5)
        val x = if (faceToFace) 196.7f + delta * 29.37f else 196.5f + sin(angle).toFloat() * 197.61f
        val y = if (faceToFace) top + 34.67f else top + 229.0f - cos(angle).toFloat() * 197.61f
        val highlighted = delta == 0
        val alpha = when (kotlin.math.abs(delta)) { 0 -> 1f; 1 -> .85f; 2 -> .55f; else -> .32f }
        val size = step * 28f
        val tap = if (letter in selectable) Modifier.clip(CircleShape).clickable(role = Role.Button) { onSelect(letter) } else Modifier
        Box(position(x, y, size, step).size(size).rotate(if (faceToFace) 0f else (delta * 8.5f)).then(tap), contentAlignment = Alignment.Center) {
            val chip = if (highlighted) Modifier.size(step * 20.68f).clip(CircleShape).background(colors.secondary) else Modifier
            Box(chip, contentAlignment = Alignment.Center) {
                Text(letter.toString(), color = (if (highlighted) colors.surface else colors.onSurfaceVariant).copy(alpha = alpha),
                    fontFamily = LiveSans, fontSize = (11f * (step / 1.dp)).coerceAtLeast(9f).sp, fontWeight = FontWeight.Bold,
                    maxLines = 1)
            }
        }
    }
}

@Composable
private fun DialLanguageStrip(
    selected: String,
    items: List<DialLanguage>,
    onSelect: (String) -> Unit,
    modifier: Modifier,
) {
    val colors = MaterialTheme.colorScheme
    if (items.isEmpty()) return
    val selectedIndex = items.indexOfFirst { it.code == selected }.coerceAtLeast(0)
    var drag by remember { mutableFloatStateOf(0f) }
    val onSelectLatest by rememberUpdatedState(onSelect)
    val pitch = 88.dp
    Box(modifier.pointerInput(items, selectedIndex) {
        val stepPx = pitch.toPx()
        detectHorizontalDragGestures(onDragStart = { drag = 0f }, onDragEnd = {
            val index = (selectedIndex - drag / stepPx).roundToInt().coerceIn(items.indices)
            drag = 0f
            onSelectLatest(items[index].code)
        }, onDragCancel = { drag = 0f }) { change, delta ->
            change.consume()
            val min = -(items.lastIndex - selectedIndex) * stepPx - 22.dp.toPx()
            val max = selectedIndex * stepPx + 22.dp.toPx()
            drag = (drag + delta).coerceIn(min, max)
        }
    }) {
        val shift = with(androidx.compose.ui.platform.LocalDensity.current) { drag.toDp() }
        items.forEachIndexed { index, item ->
            val active = item.code == selected
            val rotation = ((index - selectedIndex) * 7f)
            Box(Modifier.align(Alignment.TopCenter).offset(x = pitch * (index - selectedIndex) + shift, y = 2.dp)
                .widthIn(min = 54.dp, max = 84.dp).height(39.dp).rotate(rotation)
                .clip(RoundedCornerShape(14.dp)).clickable(role = Role.Button) { onSelect(item.code) }
                .semantics { this.selected = active }, contentAlignment = Alignment.Center) {
                Text(item.name, Modifier.then(if (active) Modifier.clip(CircleShape).background(colors.secondary)
                    .padding(horizontal = 9.dp, vertical = 3.dp) else Modifier),
                    style = MaterialTheme.typography.labelMedium, maxLines = 1, overflow = TextOverflow.Ellipsis,
                    color = if (active) colors.surface else colors.onSurfaceVariant)
            }
        }
        Canvas(Modifier.align(Alignment.BottomCenter).fillMaxWidth().height(16.dp)) {
            val tickPx = 4.27.dp.toPx()
            val tickCount = (size.width / tickPx).toInt()
            for (index in 0..tickCount) {
                val x = index * tickPx
                drawLine(colors.outlineVariant, Offset(x, 0f), Offset(x, if (index % 4 == 0) 9.dp.toPx() else 5.dp.toPx()), 1.5.dp.toPx(), StrokeCap.Round)
            }
            val tipX = size.width / 2
            val tipY = 9.dp.toPx()
            drawLine(LiveAccent, Offset(tipX, 0f), Offset(tipX, tipY + 2.dp.toPx()), 1.5.dp.toPx())
            val pointer = Path().apply {
                moveTo(tipX, tipY)
                lineTo(tipX - 5.dp.toPx(), size.height)
                lineTo(tipX + 5.dp.toPx(), size.height)
                close()
            }
            drawPath(pointer, LiveAccent)
        }
    }
}

@Composable
internal fun LiveRecordButton(
    label: String,
    recording: Boolean,
    enabled: Boolean,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
    diameter: Dp = 54.dp,
    paused: Boolean = false,
    hold: RecordHold? = null,
) {
    val colors = MaterialTheme.colorScheme
    val latestHold by rememberUpdatedState(hold)
    val latestEnabled by rememberUpdatedState(enabled)
    val latestClick by rememberUpdatedState(onClick)
    val pressModifier = if (hold == null) {
        Modifier.clickable(enabled, role = Role.Button, onClick = onClick).semantics { contentDescription = label }
    } else {
        Modifier.semantics {
            role = Role.Button
            contentDescription = label
            if (!enabled) disabled()
            onClick(label) {
                if (!latestEnabled) false else { latestClick(); true }
            }
        }.pointerInput(Unit) {
            awaitEachGesture {
                val down = awaitFirstDown(requireUnconsumed = false)
                val gesture = latestHold
                if (latestEnabled && gesture != null) {
                    down.consume()
                    gesture.press()
                    var released = false
                    try {
                        val up = waitForUpOrCancellation()
                        released = up != null
                        up?.consume()
                    } finally {
                        if (released) gesture.release() else gesture.cancel()
                    }
                }
            }
        }
    }
    Box(modifier.size(diameter).clip(CircleShape).background(colors.surfaceContainerHigh).then(pressModifier),
        contentAlignment = Alignment.Center) {
        val alpha = if (enabled) 1f else .42f
        if (recording || paused) {
            Icon(if (paused) Icons.Rounded.PlayArrow else Icons.Rounded.Pause, null, Modifier.size(25.dp), tint = LiveAccentLight.copy(alpha = alpha))
        } else {
            Canvas(Modifier.size(27.dp)) {
                drawCircle(LiveAccent.copy(alpha = .26f * alpha), radius = size.minDimension / 2)
                drawCircle(LiveAccentLight.copy(alpha = alpha), radius = size.minDimension * .36f)
                drawCircle(LiveAccent.copy(alpha = alpha), radius = size.minDimension * .36f, style = Stroke(2.5.dp.toPx()))
            }
        }
    }
}

internal data class RecordHold(val press: () -> Unit, val release: () -> Unit, val cancel: () -> Unit)
