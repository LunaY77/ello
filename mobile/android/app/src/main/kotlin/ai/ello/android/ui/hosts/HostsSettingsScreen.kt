package ai.ello.android.ui.hosts

import ai.ello.android.core.designsystem.BorderlessListGroup
import ai.ello.android.core.designsystem.ElloPrimaryButton
import ai.ello.android.core.designsystem.ElloRadii
import ai.ello.android.core.designsystem.ElloSecondaryButton
import ai.ello.android.core.designsystem.ElloTextActionButton
import ai.ello.android.core.designsystem.ElloTheme
import ai.ello.android.core.designsystem.HairlineIndents
import ai.ello.android.core.designsystem.IndentedHairlineDivider
import ai.ello.android.core.designsystem.OfflineStatusBanner
import ai.ello.android.core.designsystem.ProgressTrackBar
import ai.ello.android.core.designsystem.SectionHeader
import ai.ello.android.core.designsystem.StatusDot
import ai.ello.android.core.designsystem.StatusDotKind
import ai.ello.android.core.model.CalmConnectionState
import ai.ello.android.core.model.ThemeMode
import ai.ello.android.ui.common.ElloUiFormatters
import android.Manifest
import android.content.Context
import android.content.pm.PackageManager
import android.os.Build
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.rounded.ArrowBack
import androidx.compose.material.icons.rounded.Check
import androidx.compose.material.icons.rounded.QrCodeScanner
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Surface
import androidx.compose.material3.Switch
import androidx.compose.material3.SwitchDefaults
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.remember
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.core.app.NotificationManagerCompat
import androidx.core.content.ContextCompat
import androidx.hilt.navigation.compose.hiltViewModel
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.LifecycleEventObserver
import androidx.lifecycle.compose.LocalLifecycleOwner
import androidx.lifecycle.compose.collectAsStateWithLifecycle

/**
 * Hosts, dynamic 24h multi-engine usage, and local device preferences screen
 * (`12-hosts-usage-settings`).
 *
 * Strictly renders 3 borderless `16.dp` [BorderlessListGroup] sections with group-external
 * `13.sp` [SectionHeader] labels, indented hairlines, zero read-only execution nodes section,
 * zero white brick buttons, and zero explanatory gray sub-lines beneath switches or controls.
 */
@Composable
fun HostsSettingsScreen(
    onOpenScanner: () -> Unit,
    onBack: () -> Unit,
    modifier: Modifier = Modifier,
    viewModel: HostsSettingsViewModel = hiltViewModel(),
) {
    val state by viewModel.uiState.collectAsStateWithLifecycle()
    val elloColors = ElloTheme.colors
    val context = LocalContext.current
    val lifecycleOwner = LocalLifecycleOwner.current

    val notificationPermissionLauncher = rememberLauncherForActivityResult(
        contract = ActivityResultContracts.RequestPermission(),
    ) { granted ->
        if (granted && NotificationManagerCompat.from(context).areNotificationsEnabled()) {
            viewModel.setBackgroundApprovalAlerts(true)
        } else {
            viewModel.onNotificationPermissionDenied()
        }
    }

    DisposableEffect(lifecycleOwner, context) {
        val observer = LifecycleEventObserver { _, event ->
            if (event == Lifecycle.Event.ON_RESUME) {
                viewModel.syncSystemNotificationAvailability(canPostSystemNotifications(context))
            }
        }
        lifecycleOwner.lifecycle.addObserver(observer)
        onDispose { lifecycleOwner.lifecycle.removeObserver(observer) }
    }

    Box(modifier = modifier.fillMaxSize()) {
        Column(
            modifier = Modifier
                .fillMaxSize()
                .background(elloColors.groupedPage)
                .navigationBarsPadding(),
        ) {
            // Borderless secondary top bar: Back + `主机与设置`
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .height(54.dp)
                    .padding(horizontal = 6.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                IconButton(onClick = onBack, modifier = Modifier.size(44.dp)) {
                    Icon(
                        imageVector = Icons.AutoMirrored.Rounded.ArrowBack,
                        contentDescription = "返回",
                        tint = MaterialTheme.colorScheme.onSurface,
                    )
                }
                Spacer(Modifier.width(4.dp))
                Text(
                    text = "主机与设置",
                    style = MaterialTheme.typography.headlineSmall,
                    color = MaterialTheme.colorScheme.onSurface,
                )
            }

            val calm = state.calmConnectionState
            if (calm is CalmConnectionState.OfflineCached) {
                OfflineStatusBanner(
                    onRetry = viewModel::retrySync,
                    message = ElloUiFormatters.offlineBannerMessage(calm),
                )
            }

            state.errorMessage?.let { err ->
                BorderlessListGroup(
                    containerColor = elloColors.surfaceGroup,
                    contentPadding = PaddingValues(start = 14.dp, end = 6.dp, top = 6.dp, bottom = 6.dp),
                    modifier = Modifier.padding(horizontal = 16.dp, vertical = 6.dp),
                ) {
                    Row(
                        modifier = Modifier.fillMaxWidth(),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.SpaceBetween,
                    ) {
                        Row(
                            verticalAlignment = Alignment.CenterVertically,
                            modifier = Modifier.weight(1f),
                        ) {
                            StatusDot(kind = StatusDotKind.ERROR)
                            Spacer(Modifier.width(10.dp))
                            Text(
                                text = err,
                                style = MaterialTheme.typography.bodySmall,
                                color = MaterialTheme.colorScheme.onSurface,
                            )
                        }
                        ElloTextActionButton(
                            text = "关闭",
                            onClick = viewModel::clearError,
                            color = MaterialTheme.colorScheme.onSurfaceVariant,
                        )
                    }
                }
            }

            LazyColumn(
                modifier = Modifier.fillMaxSize(),
                contentPadding = PaddingValues(start = 16.dp, end = 16.dp, bottom = 32.dp),
            ) {
                // Group 1: Paired Autonomous Hosts (`已配对主机`)
                item(key = "header_hosts") {
                    SectionHeader(title = "已配对主机", isFirst = true)
                }
                item(key = "group_hosts") {
                    BorderlessListGroup {
                        state.hostRows.forEachIndexed { idx, row ->
                            if (idx > 0) {
                                IndentedHairlineDivider(startIndent = HairlineIndents.StatusDot7)
                            }
                            PairedHostRow(
                                row = row,
                                onSelect = { viewModel.switchHost(row.id) },
                                onRemove = { viewModel.requestRemoveHost(row.id) },
                            )
                        }

                        if (state.hostRows.isNotEmpty()) {
                            IndentedHairlineDivider(startIndent = HairlineIndents.KeyValue)
                        }

                        // Clean blue QR pairing link row — never a white brick button
                        Row(
                            modifier = Modifier
                                .fillMaxWidth()
                                .defaultMinSize(minHeight = 54.dp)
                                .clickable(onClick = onOpenScanner)
                                .padding(horizontal = 16.dp, vertical = 14.dp),
                            verticalAlignment = Alignment.CenterVertically,
                        ) {
                            Icon(
                                imageVector = Icons.Rounded.QrCodeScanner,
                                contentDescription = null,
                                tint = elloColors.link,
                                modifier = Modifier.size(20.dp),
                            )
                            Spacer(Modifier.width(10.dp))
                            Text(
                                text = "扫码配对新主机",
                                style = MaterialTheme.typography.titleSmall.copy(fontWeight = FontWeight.Medium),
                                color = elloColors.link,
                            )
                        }
                    }
                }

                // Group 2: Dynamic 24h Engine Usage (`24 小时引擎用量`)
                item(key = "header_usage") {
                    SectionHeader(title = "24 小时引擎用量")
                }
                item(key = "group_usage") {
                    BorderlessListGroup {
                        if (state.usageRows.isEmpty()) {
                            Row(
                                modifier = Modifier
                                    .fillMaxWidth()
                                    .defaultMinSize(minHeight = 54.dp)
                                    .padding(start = 16.dp, end = 6.dp, top = 6.dp, bottom = 6.dp),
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
                        } else {
                            state.usageRows.forEachIndexed { idx, usage ->
                                if (idx > 0) {
                                    IndentedHairlineDivider(startIndent = HairlineIndents.KeyValue)
                                }
                                EngineUsageItemRow(row = usage)
                            }
                        }
                    }
                }

                // Group 3: Device & Local Preferences (`本机与设备`)
                item(key = "header_device") {
                    SectionHeader(title = "本机与设备")
                }
                item(key = "group_device") {
                    BorderlessListGroup {
                        // Appearance 3-segment direct tap switcher
                        Row(
                            modifier = Modifier
                                .fillMaxWidth()
                                .defaultMinSize(minHeight = 58.dp)
                                .padding(horizontal = 16.dp, vertical = 10.dp),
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
                                ThemeSegmentChip(
                                    label = "跟随",
                                    selected = state.themeMode == ThemeMode.SYSTEM,
                                    onClick = { viewModel.setThemeMode(ThemeMode.SYSTEM) },
                                )
                                ThemeSegmentChip(
                                    label = "浅色",
                                    selected = state.themeMode == ThemeMode.LIGHT,
                                    onClick = { viewModel.setThemeMode(ThemeMode.LIGHT) },
                                )
                                ThemeSegmentChip(
                                    label = "深色",
                                    selected = state.themeMode == ThemeMode.DARK,
                                    onClick = { viewModel.setThemeMode(ThemeMode.DARK) },
                                )
                            }
                        }

                        IndentedHairlineDivider(startIndent = HairlineIndents.KeyValue)

                        // Native Switch — strictly ZERO gray explanatory subtext below switch
                        Row(
                            modifier = Modifier
                                .fillMaxWidth()
                                .defaultMinSize(minHeight = 56.dp)
                                .padding(horizontal = 16.dp, vertical = 8.dp),
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.SpaceBetween,
                        ) {
                            Text(
                                text = "审批到达通知",
                                style = MaterialTheme.typography.titleSmall,
                                color = MaterialTheme.colorScheme.onSurface,
                            )
                            Switch(
                                checked = state.backgroundApprovalAlerts,
                                onCheckedChange = { wantEnabled ->
                                    if (!wantEnabled) {
                                        viewModel.setBackgroundApprovalAlerts(false)
                                    } else if (
                                        Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU &&
                                        ContextCompat.checkSelfPermission(
                                            context,
                                            Manifest.permission.POST_NOTIFICATIONS,
                                        ) != PackageManager.PERMISSION_GRANTED
                                    ) {
                                        notificationPermissionLauncher.launch(Manifest.permission.POST_NOTIFICATIONS)
                                    } else if (NotificationManagerCompat.from(context).areNotificationsEnabled()) {
                                        viewModel.setBackgroundApprovalAlerts(true)
                                    } else {
                                        viewModel.onNotificationPermissionDenied()
                                    }
                                },
                                colors = SwitchDefaults.colors(
                                    checkedThumbColor = Color.White,
                                    checkedTrackColor = elloColors.voiceFabBg,
                                    uncheckedThumbColor = Color.White,
                                    uncheckedTrackColor = elloColors.translucentFill,
                                    uncheckedBorderColor = Color.Transparent,
                                ),
                            )
                        }

                        state.deviceRows.forEach { device ->
                            IndentedHairlineDivider(startIndent = HairlineIndents.KeyValue)
                            PairedDeviceRow(
                                device = device,
                                onRevoke = { viewModel.requestRevokeDevice(device.id) },
                            )
                        }
                    }
                }
            }
        }

        // Borderless confirmation dialog before `DELETE /v1/devices/{id}`
        state.pendingRevokeDevice?.let { target ->
            DeviceRevokeConfirmDialog(
                device = target,
                isSubmitting = state.isRevokingDevice,
                onDismiss = viewModel::dismissRevokeDialog,
                onConfirm = viewModel::confirmRevokeDevice,
            )
        }

        // Borderless confirmation dialog before unbinding / locally removing a host
        state.pendingRemoveHost?.let { targetHost ->
            HostRemoveConfirmDialog(
                host = targetHost,
                isSubmitting = state.isRemovingHost,
                remoteFailed = state.removeHostRemoteFailed,
                onDismiss = viewModel::dismissRemoveHostDialog,
                onConfirm = viewModel::confirmRemoveHost,
            )
        }
    }
}

private fun canPostSystemNotifications(context: Context): Boolean {
    val granted = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
        ContextCompat.checkSelfPermission(context, Manifest.permission.POST_NOTIFICATIONS) ==
            PackageManager.PERMISSION_GRANTED
    } else {
        true
    }
    return granted && NotificationManagerCompat.from(context).areNotificationsEnabled()
}

@Composable
private fun PairedHostRow(
    row: PairedHostRowUi,
    onSelect: () -> Unit,
    onRemove: () -> Unit,
) {
    val elloColors = ElloTheme.colors
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .defaultMinSize(minHeight = 66.dp)
            .clickable(enabled = !row.isActive, onClick = onSelect)
            .padding(start = 16.dp, end = 6.dp, top = 12.dp, bottom = 12.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.SpaceBetween,
    ) {
        Row(
            verticalAlignment = Alignment.CenterVertically,
            modifier = Modifier.weight(1f),
        ) {
            StatusDot(kind = row.dotKind)
            Spacer(Modifier.width(12.dp))
            Column {
                Text(
                    text = row.serverName,
                    style = MaterialTheme.typography.titleSmall.copy(fontWeight = FontWeight.SemiBold),
                    color = MaterialTheme.colorScheme.onSurface,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
                if (row.subtitle.isNotBlank()) {
                    Spacer(Modifier.height(2.dp))
                    Text(
                        text = row.subtitle,
                        style = MaterialTheme.typography.bodySmall,
                        color = MaterialTheme.colorScheme.onSurfaceVariant,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                    )
                }
            }
        }

        Spacer(Modifier.width(4.dp))

        Row(verticalAlignment = Alignment.CenterVertically) {
            if (row.isActive) {
                Icon(
                    imageVector = Icons.Rounded.Check,
                    contentDescription = "当前活跃主机",
                    tint = elloColors.link,
                    modifier = Modifier.size(18.dp),
                )
                Spacer(Modifier.width(4.dp))
            } else {
                ElloTextActionButton(
                    text = "切换",
                    onClick = onSelect,
                    color = elloColors.link,
                )
            }
            ElloTextActionButton(
                text = "移除",
                onClick = onRemove,
                color = elloColors.dotError,
            )
        }
    }
}

@Composable
private fun EngineUsageItemRow(row: EngineUsageRowUi) {
    val elloColors = ElloTheme.colors
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .padding(horizontal = 16.dp, vertical = 14.dp),
        verticalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.SpaceBetween,
        ) {
            Text(
                text = row.providerName,
                style = MaterialTheme.typography.titleSmall.copy(fontWeight = FontWeight.SemiBold),
                color = MaterialTheme.colorScheme.onSurface,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
                modifier = Modifier.weight(1f),
            )
            Row(verticalAlignment = Alignment.CenterVertically) {
                if (row.resetHint.isNotBlank()) {
                    Text(
                        text = row.resetHint,
                        style = MaterialTheme.typography.bodySmall,
                        color = elloColors.textMuted,
                    )
                    Spacer(Modifier.width(10.dp))
                }
                Text(
                    text = "${row.usedPercent}%",
                    style = MaterialTheme.typography.titleSmall.copy(fontWeight = FontWeight.SemiBold),
                    color = MaterialTheme.colorScheme.onSurface,
                )
            }
        }
        ProgressTrackBar(fraction = row.fraction)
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
private fun PairedDeviceRow(
    device: PairedDeviceRowUi,
    onRevoke: () -> Unit,
) {
    val elloColors = ElloTheme.colors
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .defaultMinSize(minHeight = 62.dp)
            .padding(start = 16.dp, end = 6.dp, top = 10.dp, bottom = 10.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.SpaceBetween,
    ) {
        Column(modifier = Modifier.weight(1f)) {
            Text(
                text = device.name,
                style = MaterialTheme.typography.titleSmall.copy(fontWeight = FontWeight.SemiBold),
                color = MaterialTheme.colorScheme.onSurface,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
            Spacer(Modifier.height(2.dp))
            Text(
                text = device.subtitle,
                style = MaterialTheme.typography.bodySmall,
                color = elloColors.textMuted,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
        }

        if (!device.isRevoked) {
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
                modifier = Modifier.padding(end = 10.dp),
            )
        }
    }
}

@Composable
private fun DeviceRevokeConfirmDialog(
    device: PairedDeviceRowUi,
    isSubmitting: Boolean,
    onDismiss: () -> Unit,
    onConfirm: () -> Unit,
) {
    val elloColors = ElloTheme.colors
    val scrimInteraction = remember { MutableInteractionSource() }
    val cardInteraction = remember { MutableInteractionSource() }

    Box(
        modifier = Modifier
            .fillMaxSize()
            .background(MaterialTheme.colorScheme.scrim)
            .clickable(
                interactionSource = scrimInteraction,
                indication = null,
                onClick = { if (!isSubmitting) onDismiss() },
            )
            .padding(horizontal = 24.dp),
        contentAlignment = Alignment.Center,
    ) {
        Surface(
            modifier = Modifier
                .fillMaxWidth()
                .clickable(
                    interactionSource = cardInteraction,
                    indication = null,
                    onClick = {},
                ),
            shape = RoundedCornerShape(ElloRadii.ModalAndDeckCard),
            color = elloColors.surfaceFloating,
            tonalElevation = 0.dp,
            shadowElevation = 0.dp,
        ) {
            Column(
                modifier = Modifier.padding(22.dp),
                verticalArrangement = Arrangement.spacedBy(14.dp),
            ) {
                Row(verticalAlignment = Alignment.CenterVertically) {
                    StatusDot(kind = StatusDotKind.ERROR)
                    Spacer(Modifier.width(9.dp))
                    Text(
                        text = "吊销 ${device.name}？",
                        style = MaterialTheme.typography.titleLarge,
                        color = MaterialTheme.colorScheme.onSurface,
                    )
                }

                Text(
                    text = if (device.isCurrentDevice) {
                        "吊销本机将撤销当前主机的访问权限并清除本机凭据，其余已配对主机不受影响。"
                    } else {
                        "吊销后该设备将立即失去当前主机的访问权限，如需恢复须重新扫码配对。"
                    },
                    style = MaterialTheme.typography.bodyMedium,
                    color = MaterialTheme.colorScheme.onSurfaceVariant,
                )

                Spacer(Modifier.height(4.dp))

                Column(verticalArrangement = Arrangement.spacedBy(10.dp)) {
                    ElloPrimaryButton(
                        text = if (isSubmitting) "正在吊销…" else "确认吊销",
                        onClick = onConfirm,
                        enabled = !isSubmitting,
                        modifier = Modifier.fillMaxWidth(),
                    )
                    ElloSecondaryButton(
                        text = "取消",
                        onClick = onDismiss,
                        enabled = !isSubmitting,
                        modifier = Modifier.fillMaxWidth(),
                    )
                }
            }
        }
    }
}

@Composable
private fun HostRemoveConfirmDialog(
    host: PairedHostRowUi,
    isSubmitting: Boolean,
    remoteFailed: Boolean,
    onDismiss: () -> Unit,
    onConfirm: (localOnly: Boolean) -> Unit,
) {
    val elloColors = ElloTheme.colors
    val scrimInteraction = remember { MutableInteractionSource() }
    val cardInteraction = remember { MutableInteractionSource() }
    val showRemoteFirst = host.canTryRemoteUnbind && !remoteFailed

    Box(
        modifier = Modifier
            .fillMaxSize()
            .background(MaterialTheme.colorScheme.scrim)
            .clickable(
                interactionSource = scrimInteraction,
                indication = null,
                onClick = { if (!isSubmitting) onDismiss() },
            )
            .padding(horizontal = 24.dp),
        contentAlignment = Alignment.Center,
    ) {
        Surface(
            modifier = Modifier
                .fillMaxWidth()
                .clickable(
                    interactionSource = cardInteraction,
                    indication = null,
                    onClick = {},
                ),
            shape = RoundedCornerShape(ElloRadii.ModalAndDeckCard),
            color = elloColors.surfaceFloating,
            tonalElevation = 0.dp,
            shadowElevation = 0.dp,
        ) {
            Column(
                modifier = Modifier.padding(22.dp),
                verticalArrangement = Arrangement.spacedBy(14.dp),
            ) {
                Row(verticalAlignment = Alignment.CenterVertically) {
                    StatusDot(kind = StatusDotKind.ERROR)
                    Spacer(Modifier.width(9.dp))
                    Text(
                        text = if (showRemoteFirst) {
                            "解绑并移除 ${host.serverName}？"
                        } else {
                            "从本机移除 ${host.serverName}？"
                        },
                        style = MaterialTheme.typography.titleLarge,
                        color = MaterialTheme.colorScheme.onSurface,
                    )
                }

                Text(
                    text = when {
                        remoteFailed ->
                            "远端主机暂不可达或凭据已失效，未能完成远端解绑。可仅从本机彻底清除该主机的加密凭据与本地缓存，其余已配对主机不受影响。"
                        showRemoteFirst ->
                            "将优先尝试向该主机撤销本机访问权，并清除本机加密凭据与该主机的本地缓存，其余已配对主机不受影响。"
                        else ->
                            "该主机当前离线、未连接或凭据已失效。将仅从本机彻底清除其加密凭据与本地缓存，其余已配对主机不受影响。"
                    },
                    style = MaterialTheme.typography.bodyMedium,
                    color = MaterialTheme.colorScheme.onSurfaceVariant,
                )

                Spacer(Modifier.height(4.dp))

                Column(verticalArrangement = Arrangement.spacedBy(10.dp)) {
                    if (showRemoteFirst) {
                        ElloPrimaryButton(
                            text = if (isSubmitting) "正在解绑…" else "解绑并移除",
                            onClick = { onConfirm(false) },
                            enabled = !isSubmitting,
                            modifier = Modifier.fillMaxWidth(),
                        )
                        ElloSecondaryButton(
                            text = "仅从本机移除",
                            onClick = { onConfirm(true) },
                            enabled = !isSubmitting,
                            destructiveText = true,
                            modifier = Modifier.fillMaxWidth(),
                        )
                    } else {
                        ElloPrimaryButton(
                            text = if (isSubmitting) "正在移除…" else "仅从本机移除",
                            onClick = { onConfirm(true) },
                            enabled = !isSubmitting,
                            modifier = Modifier.fillMaxWidth(),
                        )
                    }
                    ElloTextActionButton(
                        text = "取消",
                        onClick = onDismiss,
                        enabled = !isSubmitting,
                        color = MaterialTheme.colorScheme.onSurfaceVariant,
                        modifier = Modifier.fillMaxWidth(),
                    )
                }
            }
        }
    }
}
