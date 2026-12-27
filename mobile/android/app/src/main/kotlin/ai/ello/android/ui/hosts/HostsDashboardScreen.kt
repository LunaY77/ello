package ai.ello.android.ui.hosts

import ai.ello.android.core.designsystem.BorderlessListGroup
import ai.ello.android.core.designsystem.ElloRadii
import ai.ello.android.core.designsystem.ElloTextActionButton
import ai.ello.android.core.designsystem.ElloTheme
import ai.ello.android.core.designsystem.HairlineIndents
import ai.ello.android.core.designsystem.IndentedHairlineDivider
import ai.ello.android.core.designsystem.OfflineStatusBanner
import ai.ello.android.core.designsystem.SectionHeader
import ai.ello.android.core.designsystem.StatusDot
import ai.ello.android.core.designsystem.StatusDotKind
import ai.ello.android.core.model.CalmConnectionState
import ai.ello.android.core.model.DeviceView
import ai.ello.android.core.model.ThemeMode
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.rounded.ArrowBack
import androidx.compose.material.icons.rounded.Check
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Switch
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.hilt.navigation.compose.hiltViewModel
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import java.util.Locale

/**
 * Multi-host switcher, dynamic 24h engine usage, and local device preferences (`HostsDashboardScreen`).
 *
 * Strictly uses borderless `16.dp` `BorderlessListGroup` sections and zero gray explanatory
 * sub-lines beneath controls or switches.
 */
@Composable
fun HostsDashboardScreen(
    onOpenScanner: () -> Unit,
    modifier: Modifier = Modifier,
    onBack: (() -> Unit)? = null,
    viewModel: HostsViewModel = hiltViewModel(),
) {
    val state by viewModel.uiState.collectAsStateWithLifecycle()
    val elloColors = ElloTheme.colors

    Column(
        modifier = modifier
            .fillMaxSize()
            .background(elloColors.groupedPage),
    ) {
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .padding(horizontal = if (onBack != null) 6.dp else 16.dp, vertical = 10.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            if (onBack != null) {
                IconButton(onClick = onBack, modifier = Modifier.size(44.dp)) {
                    Icon(
                        imageVector = Icons.AutoMirrored.Rounded.ArrowBack,
                        contentDescription = "返回",
                        tint = MaterialTheme.colorScheme.onSurface,
                    )
                }
            }
            Text(
                text = "主机与设置",
                style = if (onBack != null) {
                    MaterialTheme.typography.titleMedium
                } else {
                    MaterialTheme.typography.headlineMedium
                },
                color = MaterialTheme.colorScheme.onSurface,
            )
        }

        val calm = state.calmConnectionState
        if (calm is CalmConnectionState.OfflineCached) {
            val syncedLabel = calm.lastSyncedLabel
            val msg = if (syncedLabel != null) {
                "已离线 · 显示缓存于 $syncedLabel"
            } else {
                "已离线 · 显示本地缓存"
            }
            OfflineStatusBanner(onRetry = viewModel::retrySync, message = msg)
        }

        LazyColumn(
            modifier = Modifier.fillMaxSize(),
            contentPadding = PaddingValues(start = 16.dp, end = 16.dp, bottom = 28.dp),
        ) {
            // Group 1: Paired Hosts
            item(key = "header_hosts") {
                SectionHeader(title = "已配对主机", isFirst = true)
            }
            item(key = "group_hosts") {
                BorderlessListGroup {
                    state.hosts.forEachIndexed { idx, host ->
                        if (idx > 0) {
                            IndentedHairlineDivider(startIndent = HairlineIndents.StatusDot7)
                        }
                        val isActive = host.id == state.activeHost?.id
                        val dotKind = when {
                            !isActive -> StatusDotKind.IDLE
                            state.calmConnectionState is CalmConnectionState.Connected -> StatusDotKind.SUCCESS
                            state.calmConnectionState is CalmConnectionState.Connecting -> StatusDotKind.RUNNING
                            else -> StatusDotKind.IDLE
                        }
                        Row(
                            modifier = Modifier
                                .fillMaxWidth()
                                .defaultMinSize(minHeight = 60.dp)
                                .clickable { viewModel.switchHost(host.id) }
                                .padding(horizontal = 16.dp, vertical = 10.dp),
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.SpaceBetween,
                        ) {
                            Row(
                                verticalAlignment = Alignment.CenterVertically,
                                modifier = Modifier.weight(1f),
                            ) {
                                StatusDot(kind = dotKind)
                                Spacer(Modifier.width(12.dp))
                                Column {
                                    Text(
                                        text = host.serverName,
                                        style = MaterialTheme.typography.titleSmall,
                                        color = MaterialTheme.colorScheme.onSurface,
                                        maxLines = 1,
                                        overflow = TextOverflow.Ellipsis,
                                    )
                                    val endpointClean = host.endpoint
                                        .removePrefix("http://")
                                        .removePrefix("https://")
                                    Text(
                                        text = endpointClean,
                                        style = MaterialTheme.typography.bodySmall,
                                        color = MaterialTheme.colorScheme.onSurfaceVariant,
                                        maxLines = 1,
                                        overflow = TextOverflow.Ellipsis,
                                    )
                                }
                            }
                            Spacer(Modifier.width(8.dp))
                            if (isActive) {
                                Icon(
                                    imageVector = Icons.Rounded.Check,
                                    contentDescription = "当前主机",
                                    tint = elloColors.link,
                                )
                            } else {
                                Text(
                                    text = "切换",
                                    style = MaterialTheme.typography.labelLarge,
                                    color = elloColors.link,
                                )
                            }
                        }
                    }

                    if (state.hosts.isNotEmpty()) {
                        IndentedHairlineDivider(startIndent = HairlineIndents.KeyValue)
                    }

                    Row(
                        modifier = Modifier
                            .fillMaxWidth()
                            .defaultMinSize(minHeight = 52.dp)
                            .clickable(onClick = onOpenScanner)
                            .padding(horizontal = 16.dp, vertical = 12.dp),
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        Text(
                            text = "扫码配对新主机",
                            style = MaterialTheme.typography.titleSmall,
                            color = elloColors.link,
                        )
                    }
                }
            }

            // Group 2: 24h Multi-Engine Usage (/v1/usage + AGY quota)
            item(key = "header_usage") {
                SectionHeader(title = "24 小时引擎用量")
            }
            item(key = "group_usage") {
                val usage = state.usageReport
                val quotaBuckets = state.agyQuota?.buckets.orEmpty()
                BorderlessListGroup {
                    when {
                        usage != null && usage.byHarness.isNotEmpty() -> {
                            usage.byHarness.forEachIndexed { idx, row ->
                                if (idx > 0) {
                                    IndentedHairlineDivider(startIndent = HairlineIndents.KeyValue)
                                }
                                val sharePct = (row.tokenShare * 100.0).coerceIn(0.0, 100.0)
                                Column(
                                    modifier = Modifier
                                        .fillMaxWidth()
                                        .padding(horizontal = 16.dp, vertical = 12.dp),
                                    verticalArrangement = Arrangement.spacedBy(8.dp),
                                ) {
                                    Row(
                                        modifier = Modifier.fillMaxWidth(),
                                        horizontalArrangement = Arrangement.SpaceBetween,
                                        verticalAlignment = Alignment.CenterVertically,
                                    ) {
                                        Text(
                                            text = row.harness.replaceFirstChar { it.titlecase(Locale.ROOT) },
                                            style = MaterialTheme.typography.titleSmall,
                                            color = MaterialTheme.colorScheme.onSurface,
                                        )
                                        Text(
                                            text = String.format(Locale.US, "%.0f%% · %,d tok", sharePct, row.totalTokens),
                                            style = MaterialTheme.typography.bodySmall,
                                            color = MaterialTheme.colorScheme.onSurfaceVariant,
                                        )
                                    }
                                    ThinUsageBar(fraction = (sharePct / 100.0).toFloat())
                                }
                            }
                        }

                        quotaBuckets.isNotEmpty() -> {
                            quotaBuckets.forEachIndexed { idx, bucket ->
                                if (idx > 0) {
                                    IndentedHairlineDivider(startIndent = HairlineIndents.KeyValue)
                                }
                                val usedPct = bucket.usedPercent.coerceIn(0, 100)
                                Column(
                                    modifier = Modifier
                                        .fillMaxWidth()
                                        .padding(horizontal = 16.dp, vertical = 12.dp),
                                    verticalArrangement = Arrangement.spacedBy(8.dp),
                                ) {
                                    Row(
                                        modifier = Modifier.fillMaxWidth(),
                                        horizontalArrangement = Arrangement.SpaceBetween,
                                        verticalAlignment = Alignment.CenterVertically,
                                    ) {
                                        Text(
                                            text = bucket.label,
                                            style = MaterialTheme.typography.titleSmall,
                                            color = MaterialTheme.colorScheme.onSurface,
                                        )
                                        Text(
                                            text = "$usedPct%",
                                            style = MaterialTheme.typography.bodySmall,
                                            color = MaterialTheme.colorScheme.onSurfaceVariant,
                                        )
                                    }
                                    ThinUsageBar(fraction = usedPct / 100f)
                                }
                            }
                        }

                        else -> {
                            Row(
                                modifier = Modifier
                                    .fillMaxWidth()
                                    .defaultMinSize(minHeight = 52.dp)
                                    .padding(horizontal = 16.dp, vertical = 8.dp),
                                verticalAlignment = Alignment.CenterVertically,
                                horizontalArrangement = Arrangement.SpaceBetween,
                            ) {
                                Text(
                                    text = "当前主机暂无用量数据",
                                    style = MaterialTheme.typography.bodyMedium,
                                    color = MaterialTheme.colorScheme.onSurfaceVariant,
                                )
                                ElloTextActionButton(
                                    text = "重试",
                                    onClick = viewModel::refreshUsage,
                                    color = elloColors.link,
                                )
                            }
                        }
                    }
                }
            }

            // Group 3: Device & Local Preferences
            item(key = "header_prefs") {
                SectionHeader(title = "本机与设备")
            }
            item(key = "group_prefs") {
                BorderlessListGroup {
                    // Appearance 3-segment switcher
                    Row(
                        modifier = Modifier
                            .fillMaxWidth()
                            .defaultMinSize(minHeight = 54.dp)
                            .padding(horizontal = 16.dp, vertical = 8.dp),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.SpaceBetween,
                    ) {
                        Text(
                            text = "外观",
                            style = MaterialTheme.typography.titleSmall,
                            color = MaterialTheme.colorScheme.onSurface,
                        )
                        Row(
                            modifier = Modifier
                                .clip(RoundedCornerShape(10.dp))
                                .background(elloColors.insetSurface)
                                .padding(3.dp),
                        ) {
                            ThemeSegmentChip("跟随", state.themeMode == ThemeMode.SYSTEM) {
                                viewModel.setThemeMode(ThemeMode.SYSTEM)
                            }
                            ThemeSegmentChip("浅色", state.themeMode == ThemeMode.LIGHT) {
                                viewModel.setThemeMode(ThemeMode.LIGHT)
                            }
                            ThemeSegmentChip("深色", state.themeMode == ThemeMode.DARK) {
                                viewModel.setThemeMode(ThemeMode.DARK)
                            }
                        }
                    }

                    IndentedHairlineDivider(startIndent = HairlineIndents.KeyValue)

                    // Background alerts switch — strictly ZERO gray explanatory sub-line
                    Row(
                        modifier = Modifier
                            .fillMaxWidth()
                            .defaultMinSize(minHeight = 54.dp)
                            .padding(horizontal = 16.dp, vertical = 6.dp),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.SpaceBetween,
                    ) {
                        Text(
                            text = "后台常驻提醒",
                            style = MaterialTheme.typography.titleSmall,
                            color = MaterialTheme.colorScheme.onSurface,
                        )
                        Switch(
                            checked = state.backgroundApprovalAlerts,
                            onCheckedChange = viewModel::setBackgroundApprovalAlerts,
                        )
                    }

                    state.pairedDevices.forEach { device ->
                        IndentedHairlineDivider(startIndent = HairlineIndents.KeyValue)
                        DeviceRow(
                            device = device,
                            isCurrentDevice = device.id == state.activeHost?.deviceId,
                            onRevoke = { viewModel.revokeDevice(device.id) },
                        )
                    }
                }
            }
        }
    }
}

@Composable
private fun ThinUsageBar(fraction: Float) {
    val elloColors = ElloTheme.colors
    Box(
        modifier = Modifier
            .fillMaxWidth()
            .height(5.dp)
            .clip(RoundedCornerShape(3.dp))
            .background(elloColors.translucentFill),
    ) {
        Box(
            modifier = Modifier
                .fillMaxHeight()
                .fillMaxWidth(fraction = fraction.coerceIn(0f, 1f))
                .clip(RoundedCornerShape(3.dp))
                .background(MaterialTheme.colorScheme.primary),
        )
    }
}

@Composable
private fun ThemeSegmentChip(
    label: String,
    selected: Boolean,
    onClick: () -> Unit,
) {
    val elloColors = ElloTheme.colors
    Box(
        modifier = Modifier
            .clip(RoundedCornerShape(8.dp))
            .background(if (selected) elloColors.surfaceGroup else Color.Transparent)
            .clickable(onClick = onClick)
            .padding(horizontal = 12.dp, vertical = 6.dp),
        contentAlignment = Alignment.Center,
    ) {
        Text(
            text = label,
            style = MaterialTheme.typography.labelLarge.copy(
                fontWeight = if (selected) FontWeight.SemiBold else FontWeight.Medium,
            ),
            color = if (selected) {
                MaterialTheme.colorScheme.onSurface
            } else {
                MaterialTheme.colorScheme.onSurfaceVariant
            },
        )
    }
}

@Composable
private fun DeviceRow(
    device: DeviceView,
    isCurrentDevice: Boolean,
    onRevoke: () -> Unit,
) {
    val elloColors = ElloTheme.colors
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .defaultMinSize(minHeight = 56.dp)
            .padding(start = 16.dp, end = 8.dp, top = 8.dp, bottom = 8.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.SpaceBetween,
    ) {
        Column(modifier = Modifier.weight(1f)) {
            Row(verticalAlignment = Alignment.CenterVertically) {
                StatusDot(kind = if (device.online) StatusDotKind.SUCCESS else StatusDotKind.IDLE)
                Spacer(Modifier.width(8.dp))
                Text(
                    text = if (isCurrentDevice) "${device.name} · 本机" else device.name,
                    style = MaterialTheme.typography.titleSmall,
                    color = MaterialTheme.colorScheme.onSurface,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
            }
            Spacer(Modifier.height(2.dp))
            Text(
                text = "ello_dev_${device.tokenPrefix} · ${device.platform.name.lowercase(Locale.ROOT)}",
                style = ElloTheme.monospaceCodeStyle,
                color = MaterialTheme.colorScheme.onSurfaceVariant,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
        }
        if (device.revokedAt == null) {
            ElloTextActionButton(
                text = "吊销",
                onClick = onRevoke,
                color = elloColors.dotError,
            )
        } else {
            Text(
                text = "已吊销",
                style = MaterialTheme.typography.bodySmall,
                color = elloColors.textMuted,
                modifier = Modifier.padding(end = 8.dp),
            )
        }
    }
}
