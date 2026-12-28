package ai.ello.android.ui.hosts

import ai.ello.android.core.designsystem.StatusDotKind
import ai.ello.android.core.model.AgyQuotaSnapshotView
import ai.ello.android.core.model.CalmConnectionState
import ai.ello.android.core.model.DevicePlatform
import ai.ello.android.core.model.DeviceView
import ai.ello.android.core.model.HostInfo
import ai.ello.android.core.model.HostProfile
import ai.ello.android.core.model.PairingTransportHint
import ai.ello.android.core.model.ThemeMode
import ai.ello.android.core.model.UsageReportResponse
import ai.ello.android.data.HostSettingsSource
import androidx.lifecycle.ViewModel
import androidx.lifecycle.viewModelScope
import dagger.hilt.android.lifecycle.HiltViewModel
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.SharingStarted
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.combine
import kotlinx.coroutines.flow.stateIn
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.launch
import java.time.Duration
import java.time.Instant
import java.time.OffsetDateTime
import java.time.ZoneId
import java.time.format.DateTimeFormatter
import java.util.Locale
import javax.inject.Inject
import kotlin.math.roundToInt

/** Display projection of a single paired autonomous Ello host in Group 1 (`已配对主机`). */
data class PairedHostRowUi(
    val id: String,
    val serverName: String,
    val subtitle: String,
    val isActive: Boolean,
    val dotKind: StatusDotKind,
    val canTryRemoteUnbind: Boolean = false,
)

/** Display projection of a dynamic provider usage bar in Group 2 (`24 小时引擎用量`). */
data class EngineUsageRowUi(
    val id: String,
    val providerName: String,
    val resetHint: String,
    val usedPercent: Int,
    val fraction: Float,
)

/** Display projection of a paired client device in Group 3 (`本机与设备`). */
data class PairedDeviceRowUi(
    val id: String,
    val name: String,
    val subtitle: String,
    val isCurrentDevice: Boolean,
    val isRevoked: Boolean,
)

/** Immutable UI state for `12-hosts-usage-settings` (`HostsSettingsScreen`). */
data class HostsSettingsUiState(
    val hostRows: List<PairedHostRowUi> = emptyList(),
    val activeHostId: String? = null,
    val calmConnectionState: CalmConnectionState = CalmConnectionState.Connecting,
    val usageRows: List<EngineUsageRowUi> = emptyList(),
    val themeMode: ThemeMode = ThemeMode.SYSTEM,
    val backgroundApprovalAlerts: Boolean = false,
    val deviceRows: List<PairedDeviceRowUi> = emptyList(),
    val pendingRevokeDevice: PairedDeviceRowUi? = null,
    val isRevokingDevice: Boolean = false,
    val pendingRemoveHost: PairedHostRowUi? = null,
    val isRemovingHost: Boolean = false,
    val removeHostRemoteFailed: Boolean = false,
    val errorMessage: String? = null,
)

/**
 * ViewModel for `12-hosts-usage-settings`:
 * - Multi-host switching and safe unbind/local removal (including offline / 401 dead hosts);
 * - Dynamic 24h multi-engine usage rendering from `GET /v1/usage` and AGY quota buckets
 *   (filtering `concurrent_runs`, deduplicating AGY quota buckets by normalized ID, and
 *   always surfacing active `by_harness` 24h usage without fabricating rows when empty);
 * - Real-time `ThemeMode` persistence (`跟随` / `浅色` / `深色`) and permission-backed
 *   approval notification toggle;
 * - Two-step device revocation (`DELETE /v1/devices/{id}`) with local cleanup when revoking self.
 */
@HiltViewModel
class HostsSettingsViewModel @Inject constructor(
    private val hostSettings: HostSettingsSource,
) : ViewModel() {

    private data class LocalDialogState(
        val pendingRevokeDeviceId: String? = null,
        val isRevokingDevice: Boolean = false,
        val pendingRemoveHostId: String? = null,
        val isRemovingHost: Boolean = false,
        val removeHostRemoteFailed: Boolean = false,
        val errorMessage: String? = null,
    )

    private val localState = MutableStateFlow(LocalDialogState())

    init {
        if (hostSettings.backgroundApprovalAlerts.value && !hostSettings.canPostApprovalNotifications()) {
            hostSettings.setBackgroundApprovalAlerts(false)
        }
    }

    val uiState: StateFlow<HostsSettingsUiState> = combine(
        hostSettings.hosts,
        hostSettings.activeHost,
        hostSettings.calmConnectionState,
        hostSettings.onlineNodes,
        hostSettings.pairedDevices,
        hostSettings.agyQuota,
        hostSettings.usageReport,
        hostSettings.themeMode,
        hostSettings.backgroundApprovalAlerts,
        localState,
    ) { values ->
        @Suppress("UNCHECKED_CAST")
        val hosts = values[0] as List<HostProfile>
        val activeHost = values[1] as HostProfile?
        val calm = values[2] as CalmConnectionState
        @Suppress("UNCHECKED_CAST")
        val onlineNodes = values[3] as List<HostInfo>
        @Suppress("UNCHECKED_CAST")
        val pairedDevices = values[4] as List<DeviceView>
        val agyQuota = values[5] as AgyQuotaSnapshotView?
        val usageReport = values[6] as UsageReportResponse?
        val themeMode = values[7] as ThemeMode
        val bgAlerts = values[8] as Boolean
        val local = values[9] as LocalDialogState

        val hostRows = hosts.map { host ->
            buildPairedHostRow(
                host = host,
                isActive = host.id == activeHost?.id,
                calmState = calm,
                onlineNodes = onlineNodes,
            )
        }

        val usageRows = buildEngineUsageRows(
            usageReport = usageReport,
            agyQuota = agyQuota,
        )

        val currentDeviceId = activeHost?.deviceId
        val deviceRows = pairedDevices
            .sortedWith(
                compareByDescending<DeviceView> { it.id == currentDeviceId }
                    .thenBy { it.revokedAt != null }
                    .thenByDescending { it.createdAt },
            )
            .map { device ->
                buildDeviceRow(
                    device = device,
                    isCurrentDevice = device.id == currentDeviceId,
                )
            }

        val pendingRevoke = local.pendingRevokeDeviceId?.let { targetId ->
            deviceRows.firstOrNull { it.id == targetId && !it.isRevoked }
        }
        val pendingRemoveHost = local.pendingRemoveHostId?.let { targetHostId ->
            hostRows.firstOrNull { it.id == targetHostId }
        }

        HostsSettingsUiState(
            hostRows = hostRows,
            activeHostId = activeHost?.id,
            calmConnectionState = calm,
            usageRows = usageRows,
            themeMode = themeMode,
            backgroundApprovalAlerts = bgAlerts,
            deviceRows = deviceRows,
            pendingRevokeDevice = pendingRevoke,
            isRevokingDevice = local.isRevokingDevice,
            pendingRemoveHost = pendingRemoveHost,
            isRemovingHost = local.isRemovingHost,
            removeHostRemoteFailed = local.removeHostRemoteFailed,
            errorMessage = local.errorMessage,
        )
    }.stateIn(
        scope = viewModelScope,
        started = SharingStarted.WhileSubscribed(5_000),
        initialValue = HostsSettingsUiState(),
    )

    fun switchHost(hostProfileId: String) {
        if (hostProfileId == hostSettings.activeHost.value?.id) return
        localState.update { it.copy(pendingRevokeDeviceId = null, errorMessage = null) }
        hostSettings.switchHost(hostProfileId)
    }

    fun setThemeMode(mode: ThemeMode) {
        hostSettings.setThemeMode(mode)
    }

    fun setBackgroundApprovalAlerts(enabled: Boolean) {
        if (enabled && !hostSettings.canPostApprovalNotifications()) {
            onNotificationPermissionDenied()
            return
        }
        localState.update { it.copy(errorMessage = null) }
        hostSettings.setBackgroundApprovalAlerts(enabled)
    }

    /** Called when Android 13+ notification permission or OS channel notification setting is denied. */
    fun onNotificationPermissionDenied() {
        hostSettings.setBackgroundApprovalAlerts(false)
        localState.update {
            it.copy(errorMessage = "未获得系统通知权限，请在系统设置中允许 Ello 发送通知")
        }
    }

    /** Re-syncs the persisted switch when returning from system notification settings. */
    fun syncSystemNotificationAvailability(canPostNotifications: Boolean) {
        if (!canPostNotifications && hostSettings.backgroundApprovalAlerts.value) {
            hostSettings.setBackgroundApprovalAlerts(false)
        }
    }

    fun requestRemoveHost(hostProfileId: String) {
        localState.update {
            it.copy(
                pendingRemoveHostId = hostProfileId,
                isRemovingHost = false,
                removeHostRemoteFailed = false,
                errorMessage = null,
            )
        }
    }

    fun dismissRemoveHostDialog() {
        if (localState.value.isRemovingHost) return
        localState.update {
            it.copy(
                pendingRemoveHostId = null,
                removeHostRemoteFailed = false,
            )
        }
    }

    /**
     * Unbinds or locally removes a paired host without affecting any other paired hosts.
     *
     * When [localOnly] is false and the host is currently active & connected, attempts remote
     * `DELETE /v1/devices/{self}` first; if the remote call fails (offline, uninstalled, or 401),
     * keeps the dialog open with an explicit one-tap local-only removal option.
     */
    fun confirmRemoveHost(localOnly: Boolean = false) {
        val targetHostId = localState.value.pendingRemoveHostId ?: return
        if (localState.value.isRemovingHost) return
        val targetHost = hostSettings.hosts.value.firstOrNull { it.id == targetHostId } ?: run {
            localState.update { it.copy(pendingRemoveHostId = null, removeHostRemoteFailed = false) }
            return
        }
        val shouldTryRemote = !localOnly &&
            targetHost.id == hostSettings.activeHost.value?.id &&
            hostSettings.calmConnectionState.value is CalmConnectionState.Connected &&
            targetHost.deviceId.isNotBlank()

        localState.update { it.copy(isRemovingHost = true, errorMessage = null) }
        viewModelScope.launch {
            if (shouldTryRemote) {
                val remoteResult = hostSettings.revokeDeviceForHost(targetHost.id, targetHost.deviceId)
                if (remoteResult.isFailure) {
                    localState.update {
                        it.copy(
                            isRemovingHost = false,
                            removeHostRemoteFailed = true,
                        )
                    }
                    return@launch
                }
            }
            hostSettings.removeHostLocally(targetHost.id)
            localState.update {
                it.copy(
                    pendingRemoveHostId = null,
                    isRemovingHost = false,
                    removeHostRemoteFailed = false,
                )
            }
        }
    }

    fun refreshUsage() {
        localState.update { it.copy(errorMessage = null) }
        hostSettings.refreshUsage()
    }

    fun retrySync() {
        localState.update { it.copy(errorMessage = null) }
        hostSettings.retrySync()
    }

    fun requestRevokeDevice(deviceId: String) {
        localState.update { it.copy(pendingRevokeDeviceId = deviceId, errorMessage = null) }
    }

    fun dismissRevokeDialog() {
        if (localState.value.isRevokingDevice) return
        localState.update { it.copy(pendingRevokeDeviceId = null) }
    }

    fun clearError() {
        localState.update { it.copy(errorMessage = null) }
    }

    /** Executes `DELETE /v1/devices/{id}` after explicit confirmation; cleans local profile if revoking self. */
    fun confirmRevokeDevice() {
        val targetId = localState.value.pendingRevokeDeviceId ?: return
        if (localState.value.isRevokingDevice) return
        val activeHost = hostSettings.activeHost.value
        val revokingSelf = activeHost != null && activeHost.deviceId == targetId

        localState.update { it.copy(isRevokingDevice = true, errorMessage = null) }
        viewModelScope.launch {
            val result = hostSettings.revokeDevice(targetId)
            result.onSuccess {
                localState.update { it.copy(pendingRevokeDeviceId = null, isRevokingDevice = false) }
                if (revokingSelf && activeHost != null) {
                    hostSettings.removeHost(activeHost.id)
                }
            }.onFailure { err ->
                localState.update {
                    it.copy(
                        pendingRevokeDeviceId = null,
                        isRevokingDevice = false,
                        errorMessage = err.message ?: "吊销设备失败，请稍后重试",
                    )
                }
            }
        }
    }

    companion object {
        private val addedDateFormatter: DateTimeFormatter = DateTimeFormatter.ofPattern("M 月 d 日", Locale.CHINA)
        private val resetTimeFormatter: DateTimeFormatter = DateTimeFormatter.ofPattern("HH:mm", Locale.US)

        fun buildPairedHostRow(
            host: HostProfile,
            isActive: Boolean,
            calmState: CalmConnectionState,
            onlineNodes: List<HostInfo>,
        ): PairedHostRowUi {
            val dotKind = when {
                !isActive -> StatusDotKind.IDLE
                calmState is CalmConnectionState.Connected -> StatusDotKind.SUCCESS
                calmState is CalmConnectionState.Connecting -> StatusDotKind.RUNNING
                calmState is CalmConnectionState.Unauthorized401 -> StatusDotKind.ERROR
                else -> StatusDotKind.IDLE
            }
            val matchedNode = if (isActive) {
                onlineNodes.firstOrNull {
                    it.displayName.equals(host.serverName, ignoreCase = true) ||
                        it.hostId == host.serverId
                } ?: onlineNodes.firstOrNull()
            } else {
                null
            }
            val osLabel = formatOsLabel(matchedNode?.os)
            val channelLabel = formatTransportChannel(host)

            val subtitle = when {
                isActive && calmState is CalmConnectionState.OfflineCached -> {
                    val cacheSuffix = calmState.lastSyncedLabel?.let { "离线缓存于 $it" } ?: "离线缓存"
                    listOfNotNull(osLabel, cacheSuffix).joinToString(" · ")
                }

                isActive && calmState is CalmConnectionState.Unauthorized401 -> {
                    listOfNotNull(osLabel, "凭据已失效").joinToString(" · ")
                }

                else -> {
                    val cleanHost = host.endpoint
                        .removePrefix("https://")
                        .removePrefix("http://")
                    listOfNotNull(osLabel, channelLabel, cleanHost.takeIf { osLabel == null }).joinToString(" · ")
                }
            }

            return PairedHostRowUi(
                id = host.id,
                serverName = host.serverName,
                subtitle = subtitle,
                isActive = isActive,
                dotKind = dotKind,
                canTryRemoteUnbind = isActive && calmState is CalmConnectionState.Connected && host.deviceId.isNotBlank(),
            )
        }

        /**
         * Dynamically builds provider usage rows from `GET /v1/usage` (`limits` / `by_harness`)
         * and `GET /v1/harnesses/agy/quota` (`buckets`):
         * - Excludes `unit == "concurrent_runs"` concurrency slots;
         * - Deduplicates `quota_percent` limits and AGY quota buckets by normalized bucket ID
         *   (stripping `"agy:"` prefix) while preserving richer reset time and group labels;
         * - Always surfaces active `by_harness` 24h usage alongside quota buckets;
         * - Never fabricates rows when no real data exists.
         */
        fun buildEngineUsageRows(
            usageReport: UsageReportResponse?,
            agyQuota: AgyQuotaSnapshotView?,
            now: Instant = Instant.now(),
            zoneId: ZoneId = ZoneId.systemDefault(),
        ): List<EngineUsageRowUi> {
            val rows = mutableListOf<EngineUsageRowUi>()
            val seenQuotaBucketIds = mutableSetOf<String>()
            val agyByNormId = agyQuota?.buckets.orEmpty().associateBy { normalizeQuotaBucketId(it.id) }

            usageReport?.limits.orEmpty().forEach { limit ->
                val normalizedUnit = limit.unit.trim().lowercase(Locale.ROOT)
                if (normalizedUnit == "concurrent_runs") return@forEach
                if (normalizedUnit.isNotEmpty() && normalizedUnit != "quota_percent") return@forEach

                val normId = normalizeQuotaBucketId(limit.id)
                if (normId.isEmpty() || !seenQuotaBucketIds.add(normId)) return@forEach

                val matchedAgy = agyByNormId[normId]
                val pct = (matchedAgy?.usedPercent ?: limit.usedPercent.roundToInt()).coerceIn(0, 100)
                val name = if (matchedAgy != null) {
                    formatQuotaBucketName(matchedAgy.group, matchedAgy.label)
                } else {
                    formatProviderName(limit.label.ifBlank { limit.harness.orEmpty() })
                }
                val resetsAt = matchedAgy?.resetsAt?.takeIf { it.isNotBlank() } ?: limit.resetsAt
                if (name.isNotBlank()) {
                    rows += EngineUsageRowUi(
                        id = "quota_$normId",
                        providerName = name,
                        resetHint = formatResetHint(resetsAt, now, zoneId),
                        usedPercent = pct,
                        fraction = pct / 100f,
                    )
                }
            }

            agyQuota?.buckets.orEmpty().forEach { bucket ->
                val normId = normalizeQuotaBucketId(bucket.id)
                if (normId.isEmpty() || !seenQuotaBucketIds.add(normId)) return@forEach
                val pct = bucket.usedPercent.coerceIn(0, 100)
                val name = formatQuotaBucketName(bucket.group, bucket.label)
                if (name.isNotBlank()) {
                    rows += EngineUsageRowUi(
                        id = "quota_$normId",
                        providerName = name,
                        resetHint = formatResetHint(bucket.resetsAt, now, zoneId),
                        usedPercent = pct,
                        fraction = pct / 100f,
                    )
                }
            }

            val activeHarnesses = usageReport?.byHarness.orEmpty().filter { item ->
                item.totalTokens > 0L || item.runCount > 0L || item.costUsdEst > 0.0
            }
            val totalActiveTokens = activeHarnesses.sumOf { it.totalTokens.coerceAtLeast(0L) }
            activeHarnesses.forEach { item ->
                val name = formatProviderName(item.harness)
                if (name.isBlank()) return@forEach
                val computedShare = when {
                    item.tokenShare > 0.0 -> item.tokenShare
                    totalActiveTokens > 0L -> item.totalTokens.toDouble() / totalActiveTokens.toDouble()
                    else -> 0.0
                }
                val pct = (computedShare * 100.0).roundToInt().coerceIn(0, 100)
                val hint = formatHarnessUsageHint(
                    totalTokens = item.totalTokens,
                    runCount = item.runCount,
                    costUsdEst = item.costUsdEst,
                )
                rows += EngineUsageRowUi(
                    id = "harness_${item.harness.trim().lowercase(Locale.ROOT)}",
                    providerName = name,
                    resetHint = hint,
                    usedPercent = pct,
                    fraction = pct / 100f,
                )
            }

            return rows
        }

        private fun normalizeQuotaBucketId(rawId: String): String =
            rawId.trim()
                .lowercase(Locale.ROOT)
                .removePrefix("agy:")
                .trim()

        private fun formatQuotaBucketName(group: String, label: String): String {
            val cleanGroup = group.trim()
            val cleanLabel = label.trim()
            return when {
                cleanLabel.isEmpty() -> formatProviderName(cleanGroup)
                cleanGroup.isEmpty() -> formatProviderName(cleanLabel)
                cleanLabel.contains(cleanGroup, ignoreCase = true) || cleanLabel.contains('·') ->
                    formatProviderName(cleanLabel)
                else -> "${formatProviderName(cleanGroup)} · $cleanLabel"
            }
        }

        private fun formatHarnessUsageHint(
            totalTokens: Long,
            runCount: Long,
            costUsdEst: Double,
        ): String {
            val parts = buildList {
                if (totalTokens > 0L) {
                    add(formatCompactTokens(totalTokens))
                } else if (runCount > 0L) {
                    add("$runCount 次运行")
                }
                if (costUsdEst >= 0.01) {
                    add(String.format(Locale.US, "$%.2f", costUsdEst))
                }
            }
            return parts.joinToString(" · ").ifBlank { "24h" }
        }

        fun buildDeviceRow(
            device: DeviceView,
            isCurrentDevice: Boolean,
            zoneId: ZoneId = ZoneId.systemDefault(),
        ): PairedDeviceRowUi {
            val dateLabel = formatAddedDate(device.createdAt, zoneId)
            val prefix = if (isCurrentDevice) "本机" else formatPlatformLabel(device.platform)
            val subtitle = if (dateLabel.isNotBlank()) {
                "$prefix · 添加于 $dateLabel"
            } else {
                prefix
            }
            return PairedDeviceRowUi(
                id = device.id,
                name = device.name,
                subtitle = subtitle,
                isCurrentDevice = isCurrentDevice,
                isRevoked = device.revokedAt != null,
            )
        }

        fun formatResetHint(
            resetsAt: String?,
            now: Instant = Instant.now(),
            zoneId: ZoneId = ZoneId.systemDefault(),
        ): String {
            val raw = resetsAt?.trim().orEmpty()
            if (raw.isEmpty()) return ""
            val target = parseInstantOrNull(raw) ?: return ""
            val duration = Duration.between(now, target)
            if (duration.isNegative || duration.isZero) return "即将重置"

            val totalMinutes = duration.toMinutes()
            if (totalMinutes < 60L) {
                return "${totalMinutes.coerceAtLeast(1L)} 分钟后重置"
            }
            val hours = duration.toHours()
            if (hours < 12L) {
                return "$hours 小时后重置"
            }

            val targetZoned = target.atZone(zoneId)
            val nowDate = now.atZone(zoneId).toLocalDate()
            val targetDate = targetZoned.toLocalDate()
            val hhmm = resetTimeFormatter.format(targetZoned)
            return when {
                targetDate == nowDate -> "今日 $hhmm 重置"
                targetDate == nowDate.plusDays(1) -> "明日 $hhmm 重置"
                else -> "${addedDateFormatter.format(targetZoned)} 重置"
            }
        }

        private fun formatAddedDate(rawCreatedAt: String, zoneId: ZoneId): String {
            val instant = parseInstantOrNull(rawCreatedAt.trim()) ?: return ""
            return addedDateFormatter.format(instant.atZone(zoneId))
        }

        private fun parseInstantOrNull(raw: String): Instant? =
            runCatching { Instant.parse(raw) }.getOrNull()
                ?: runCatching { OffsetDateTime.parse(raw).toInstant() }.getOrNull()

        private fun formatOsLabel(rawOs: String?): String? = when (rawOs?.trim()?.lowercase(Locale.ROOT)) {
            "darwin", "macos", "osx" -> "macOS"
            "linux" -> "Linux"
            "windows", "win32" -> "Windows"
            null, "" -> null
            else -> rawOs.trim()
        }

        private fun formatTransportChannel(host: HostProfile): String = when {
            host.transportHint == PairingTransportHint.RELAY -> "Relay"
            host.endpoint.contains(".ts.net", ignoreCase = true) || host.endpoint.contains("://100.") -> "Tailscale"
            host.endpoint.startsWith("https://", ignoreCase = true) -> "HTTPS"
            else -> "局域网"
        }

        private fun formatProviderName(raw: String): String {
            val clean = raw.trim()
            return when (clean.lowercase(Locale.ROOT)) {
                "claude", "claude_code", "anthropic" -> "Claude"
                "gemini", "agy", "antigravity" -> "Gemini"
                "codex", "openai" -> "Codex"
                "native" -> "Ello Native"
                else -> clean.replaceFirstChar { it.titlecase(Locale.ROOT) }
            }
        }

        private fun formatPlatformLabel(platform: DevicePlatform): String = when (platform) {
            DevicePlatform.ANDROID -> "Android"
            DevicePlatform.MACOS -> "macOS"
            DevicePlatform.WINDOWS -> "Windows"
            DevicePlatform.LINUX -> "Linux"
            DevicePlatform.WEB -> "Web"
            DevicePlatform.UNKNOWN -> "其他设备"
        }

        private fun formatCompactTokens(tokens: Long): String = when {
            tokens <= 0L -> "24h"
            tokens < 1_000L -> "$tokens tok"
            tokens < 1_000_000L -> String.format(Locale.US, "%.1fK tok", tokens / 1_000.0)
            else -> String.format(Locale.US, "%.1fM tok", tokens / 1_000_000.0)
        }
    }
}
