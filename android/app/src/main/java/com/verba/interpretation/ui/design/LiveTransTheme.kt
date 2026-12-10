package com.verba.interpretation.ui.design

import androidx.compose.animation.animateColorAsState
import androidx.compose.foundation.Canvas
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ColumnScope
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.rounded.ArrowBack
import androidx.compose.material.icons.automirrored.rounded.KeyboardArrowRight
import androidx.compose.material3.Button
import androidx.compose.material3.ButtonDefaults
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.material3.Typography
import androidx.compose.material3.darkColorScheme
import androidx.compose.material3.lightColorScheme
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.Path
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.Font
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import com.verba.interpretation.R
import kotlin.math.cos
import kotlin.math.sin

private val Ivory = Color(0xFFF9F9F7)
private val Ink = Color(0xFF151515)
internal val LiveAccent = Color(0xFFF9804F)
internal val LiveAccentLight = Color(0xFFFFA27D)
private val DarkLiveScheme = darkColorScheme(
    background = Ink,
    onBackground = Ivory,
    surface = Color(0xFF1F1F1E),
    onSurface = Ivory,
    surfaceVariant = Color(0xFF2A2A29),
    onSurfaceVariant = Color(0xFFB6B5AB),
    surfaceContainer = Color(0xFF232322),
    surfaceContainerLow = Color(0xFF1B1B1A),
    surfaceContainerHigh = Color(0xFF2A2A29),
    surfaceContainerHighest = Color(0xFF343432),
    outline = Color(0xFF898781),
    outlineVariant = Color(0xFF383836),
    primary = Ivory,
    onPrimary = Ink,
    primaryContainer = Color(0xFF323230),
    onPrimaryContainer = Ivory,
    secondary = Color(0xFFC3C2B7),
    secondaryContainer = Color(0xFF353532),
    onSecondaryContainer = Ivory,
    tertiary = LiveAccentLight,
    onTertiary = Ink,
    tertiaryContainer = Color(0xFF4C2D20),
    onTertiaryContainer = Color(0xFFFFD2BD),
    error = Color(0xFFFF918C),
    errorContainer = Color(0xFF482421),
    onErrorContainer = Color(0xFFFFD3CE),
)
private val LightLiveScheme = lightColorScheme(
    background = Color(0xFFF7F6F2),
    onBackground = Ink,
    surface = Color(0xFFF0EFE9),
    onSurface = Ink,
    surfaceVariant = Color(0xFFE8E7DF),
    onSurfaceVariant = Color(0xFF4B4A44),
    surfaceContainer = Color(0xFFF0EEE8),
    surfaceContainerLow = Color(0xFFECEBE4),
    surfaceContainerHigh = Color(0xFFE8E7DF),
    surfaceContainerHighest = Color(0xFFDDDBD3),
    outline = Color(0xFF6E6C64),
    outlineVariant = Color(0xFFD1CEC3),
    primary = Color(0xFF262623),
    onPrimary = Ivory,
    primaryContainer = Color(0xFFE5E2D8),
    onPrimaryContainer = Ink,
    secondary = Color(0xFF55544C),
    secondaryContainer = Color(0xFFECE8DD),
    onSecondaryContainer = Ink,
    tertiary = Color(0xFFA64524),
    onTertiary = Ivory,
    tertiaryContainer = Color(0xFFFDDCCF),
    onTertiaryContainer = Color(0xFF6B2914),
)
internal val LiveSerif = FontFamily(Font(R.font.livetrans_literata_regular))
internal val LiveSans = FontFamily(
    Font(R.font.livetrans_sora_regular, FontWeight.Normal),
    Font(R.font.livetrans_sora_semibold, FontWeight.SemiBold),
    Font(R.font.livetrans_sora_bold, FontWeight.Bold),
)
private val LiveTypography = Typography().let { defaults ->
    fun TextStyle.live() = copy(fontFamily = LiveSans, letterSpacing = 0.sp)
    Typography(
        displayLarge = defaults.displayLarge.live(),
        displayMedium = defaults.displayMedium.live(),
        displaySmall = defaults.displaySmall.live(),
        headlineLarge = defaults.headlineLarge.live(),
        headlineMedium = defaults.headlineMedium.live(),
        headlineSmall = defaults.headlineSmall.live(),
        titleLarge = defaults.titleLarge.live().copy(fontWeight = FontWeight.Bold),
        titleMedium = defaults.titleMedium.live().copy(fontWeight = FontWeight.SemiBold),
        titleSmall = defaults.titleSmall.live(),
        bodyLarge = defaults.bodyLarge.live(),
        bodyMedium = defaults.bodyMedium.live(),
        bodySmall = defaults.bodySmall.live(),
        labelLarge = defaults.labelLarge.live(),
        labelMedium = defaults.labelMedium.live(),
        labelSmall = defaults.labelSmall.live(),
    )
}

@Composable
internal fun LiveTransTheme(dark: Boolean, content: @Composable () -> Unit) {
    MaterialTheme(colorScheme = if (dark) DarkLiveScheme else LightLiveScheme, typography = LiveTypography, content = content)
}

@Composable
internal fun LiveIconButton(
    icon: ImageVector,
    label: String,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
    enabled: Boolean = true,
    diameter: Dp = 44.dp,
    selected: Boolean = false,
    ringColor: Color = LiveAccent,
) {
    val colors = MaterialTheme.colorScheme
    val fill by animateColorAsState(colors.surfaceContainerHigh, label = "buttonFill")
    val border = if (selected) Modifier.border(2.dp, ringColor, CircleShape) else
        Modifier.border(0.75.dp, Brush.linearGradient(listOf(colors.outlineVariant, Color.Transparent, colors.outlineVariant)), CircleShape)
    Box(modifier.size(diameter).clip(CircleShape).background(fill).then(border)
        .clickable(enabled = enabled, role = Role.Button, onClick = onClick), contentAlignment = Alignment.Center) {
        Icon(icon, label, tint = colors.secondary.copy(alpha = if (enabled) 1f else .4f), modifier = Modifier.size(19.dp))
    }
}

@Composable
internal fun LiveTopBar(
    title: String,
    onBack: (() -> Unit)?,
    trailing: @Composable () -> Unit = {},
) {
    Box(Modifier.fillMaxWidth().heightIn(min = 58.dp).padding(horizontal = 16.dp, vertical = 4.dp)) {
        if (onBack != null) {
            LiveIconButton(Icons.AutoMirrored.Rounded.ArrowBack, "返回", onBack, Modifier.align(Alignment.CenterStart))
        }
        Text(title, Modifier.align(Alignment.Center).widthIn(max = 240.dp).semantics { heading() },
            style = MaterialTheme.typography.titleMedium, maxLines = 1, overflow = TextOverflow.Ellipsis)
        Box(Modifier.align(Alignment.CenterEnd)) { trailing() }
    }
}

@Composable
internal fun LivePage(
    title: String,
    onBack: (() -> Unit)?,
    modifier: Modifier = Modifier,
    trailing: @Composable () -> Unit = {},
    content: @Composable ColumnScope.() -> Unit,
) {
    Column(modifier.fillMaxSize().background(MaterialTheme.colorScheme.background)) {
        LiveTopBar(title, onBack, trailing)
        Column(
            Modifier.weight(1f).fillMaxWidth().verticalScroll(rememberScrollState()).padding(start = 16.dp, end = 16.dp, top = 14.dp, bottom = 24.dp),
            verticalArrangement = Arrangement.spacedBy(16.dp),
            content = content,
        )
    }
}

@Composable
internal fun LiveGroup(title: String? = null, content: @Composable ColumnScope.() -> Unit) {
    Column(verticalArrangement = Arrangement.spacedBy(7.dp), modifier = Modifier.fillMaxWidth()) {
        title?.let {
            Text(it, Modifier.padding(horizontal = 9.dp).semantics { heading() },
                style = MaterialTheme.typography.labelMedium, color = MaterialTheme.colorScheme.onSurfaceVariant)
        }
        Column(Modifier.fillMaxWidth().clip(RoundedCornerShape(15.dp)).background(MaterialTheme.colorScheme.surface), content = content)
    }
}

@Composable
internal fun LiveDivider() {
    HorizontalDivider(Modifier.padding(horizontal = 13.dp), thickness = 0.75.dp, color = MaterialTheme.colorScheme.outlineVariant)
}

@Composable
internal fun LiveRow(
    title: String,
    icon: ImageVector? = null,
    detail: String? = null,
    value: String? = null,
    onClick: (() -> Unit)? = null,
    destructive: Boolean = false,
    trailing: @Composable (() -> Unit)? = null,
) {
    val colors = MaterialTheme.colorScheme
    Row(
        Modifier.fillMaxWidth().heightIn(min = 49.dp)
            .then(if (onClick != null) Modifier.clickable(role = Role.Button, onClick = onClick) else Modifier)
            .padding(horizontal = 13.dp, vertical = 9.dp),
        horizontalArrangement = Arrangement.spacedBy(10.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        val tint = if (destructive) colors.error else colors.onSurface
        icon?.let { Icon(it, null, Modifier.size(18.dp), tint = if (destructive) tint else colors.secondary) }
        Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(3.dp)) {
            Text(title, color = tint, style = MaterialTheme.typography.bodyMedium, fontWeight = FontWeight.SemiBold)
            if (!detail.isNullOrBlank()) {
                Text(detail, style = MaterialTheme.typography.bodySmall, color = colors.onSurfaceVariant)
            }
        }
        value?.takeIf { it.isNotBlank() }?.let {
            Text(it, Modifier.widthIn(max = 150.dp), style = MaterialTheme.typography.bodySmall, color = colors.onSurfaceVariant,
                maxLines = 1, overflow = TextOverflow.Ellipsis)
        }
        if (trailing != null) trailing() else if (onClick != null) {
            Icon(Icons.AutoMirrored.Rounded.KeyboardArrowRight, null, Modifier.size(17.dp), tint = colors.outline)
        }
    }
}

@Composable
internal fun LivePrimary(label: String, onClick: () -> Unit, modifier: Modifier = Modifier, enabled: Boolean = true) {
    Button(onClick, modifier.fillMaxWidth().heightIn(min = 48.dp), enabled = enabled, shape = CircleShape,
        colors = ButtonDefaults.buttonColors(containerColor = MaterialTheme.colorScheme.primary, contentColor = MaterialTheme.colorScheme.onPrimary)) {
        Text(label, style = MaterialTheme.typography.labelLarge, fontWeight = FontWeight.SemiBold)
    }
}

/** The dotted hexagon in the LiveTrans greeting and welcome screens. */
@Composable
internal fun LiveMark(modifier: Modifier = Modifier) {
    Canvas(modifier) {
        val radius = size.minDimension * .48f
        val center = Offset(size.width / 2, size.height / 2)
        val shell = Path()
        for (vertex in 0 until 6) {
            val angle = Math.PI / 3 * vertex
            val x = center.x + cos(angle).toFloat() * radius
            val y = center.y + sin(angle).toFloat() * radius
            if (vertex == 0) shell.moveTo(x, y) else shell.lineTo(x, y)
        }
        shell.close()
        drawPath(shell, LiveAccent.copy(alpha = .11f))
        for (row in -3..3) {
            val reach = 6 - kotlin.math.abs(row)
            for (dot in 0..reach) {
                drawCircle(LiveAccent, radius * .046f,
                    center + Offset((dot - reach / 2f) * radius * .23f, row * radius * .235f))
            }
        }
    }
}
