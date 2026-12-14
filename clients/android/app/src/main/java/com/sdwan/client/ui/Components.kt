package com.sdwan.client.ui

import androidx.compose.foundation.BorderStroke
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ColumnScope
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.Button
import androidx.compose.material3.ButtonDefaults
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import com.sdwan.client.ui.theme.DsRadius
import com.sdwan.client.ui.theme.DsSize
import com.sdwan.client.ui.theme.DsSpace
import com.sdwan.client.ui.theme.LocalSdwanColors
import com.sdwan.client.ui.theme.NumericStyle

/** 卡片：浅色主题用柔和阴影，深色主题用 1px 淡边框（规范 1.8 / 4.6）。 */
@Composable
fun SectionCard(
    modifier: Modifier = Modifier,
    title: String? = null,
    content: @Composable ColumnScope.() -> Unit,
) {
    val colors = LocalSdwanColors.current
    Surface(
        modifier = modifier.fillMaxWidth(),
        shape = RoundedCornerShape(DsRadius.r3),
        color = colors.surface,
        shadowElevation = if (colors.isDark) 0.dp else 2.dp,
        border = if (colors.isDark) BorderStroke(1.dp, colors.border) else null,
    ) {
        Column(modifier = Modifier.padding(DsSpace.s4)) {
            if (title != null) {
                Text(
                    text = title,
                    style = androidx.compose.material3.MaterialTheme.typography.bodySmall,
                    color = colors.textSecondary,
                )
                Spacer(Modifier.height(DsSpace.s2))
            }
            content()
        }
    }
}

/** 标签 + 值（数值用等宽字体，右对齐）。 */
@Composable
fun LabelValueRow(
    label: String,
    value: String,
    mono: Boolean = false,
    valueColor: Color? = null,
) {
    val colors = LocalSdwanColors.current
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .padding(vertical = DsSpace.s1),
        horizontalArrangement = Arrangement.SpaceBetween,
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Text(text = label, style = androidx.compose.material3.MaterialTheme.typography.bodyMedium, color = colors.textSecondary)
        Text(
            text = value,
            style = if (mono) NumericStyle else androidx.compose.material3.MaterialTheme.typography.bodyMedium,
            color = valueColor ?: colors.textPrimary,
            fontWeight = if (mono) FontWeight.Medium else FontWeight.Normal,
        )
    }
}

/** 状态圆点，只表达状态语义。 */
@Composable
fun StatusDot(color: Color, modifier: Modifier = Modifier) {
    Spacer(
        modifier = modifier
            .size(8.dp)
            .background(color, CircleShape),
    )
}

/** 主操作按钮：高度 44dp，满足最小点击区域。 */
@Composable
fun PrimaryButton(
    text: String,
    modifier: Modifier = Modifier,
    enabled: Boolean = true,
    onClick: () -> Unit,
) {
    val colors = LocalSdwanColors.current
    Button(
        onClick = onClick,
        enabled = enabled,
        modifier = modifier.height(DsSize.hitAreaMin),
        shape = RoundedCornerShape(DsRadius.r2),
        colors = ButtonDefaults.buttonColors(
            containerColor = colors.accent,
            contentColor = Color.White,
            disabledContainerColor = colors.border,
            disabledContentColor = colors.textMuted,
        ),
    ) {
        Text(text = text, style = androidx.compose.material3.MaterialTheme.typography.labelLarge)
    }
}

@Composable
fun SecondaryButton(
    text: String,
    modifier: Modifier = Modifier,
    enabled: Boolean = true,
    onClick: () -> Unit,
) {
    val colors = LocalSdwanColors.current
    OutlinedButton(
        onClick = onClick,
        enabled = enabled,
        modifier = modifier.height(DsSize.hitAreaMin),
        shape = RoundedCornerShape(DsRadius.r2),
        border = BorderStroke(1.dp, colors.borderStrong),
        colors = ButtonDefaults.outlinedButtonColors(contentColor = colors.textPrimary),
    ) {
        Text(text = text, style = androidx.compose.material3.MaterialTheme.typography.labelLarge)
    }
}

/** 错误提示条：只用于错误语义。 */
@Composable
fun ErrorBanner(message: String, modifier: Modifier = Modifier) {
    val colors = LocalSdwanColors.current
    Row(
        modifier = modifier
            .fillMaxWidth()
            .background(colors.danger.copy(alpha = 0.08f), RoundedCornerShape(DsRadius.r2))
            .padding(DsSpace.s3),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        StatusDot(color = colors.danger)
        Spacer(Modifier.width(DsSpace.s2))
        Text(
            text = message,
            style = androidx.compose.material3.MaterialTheme.typography.bodySmall,
            color = colors.danger,
        )
    }
}
