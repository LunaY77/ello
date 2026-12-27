package ai.ello.android.ui.hosts

import ai.ello.android.core.model.AgyQuotaSnapshotView
import ai.ello.android.core.model.CalmConnectionState
import ai.ello.android.core.model.DeviceView
import ai.ello.android.core.model.HostInfo
import ai.ello.android.core.model.HostProfile
import ai.ello.android.core.model.ThemeMode
import ai.ello.android.core.model.UsageReportResponse
import ai.ello.android.data.ActiveHostCoordinator
import androidx.lifecycle.ViewModel
import androidx.lifecycle.viewModelScope
import dagger.hilt.android.lifecycle.HiltViewModel
import kotlinx.coroutines.flow.SharingStarted
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.combine
import kotlinx.coroutines.flow.stateIn
import kotlinx.coroutines.launch
import javax.inject.Inject

data class HostsDashboardUiState(
    val hosts: List<HostProfile> = emptyList(),
    val activeHost: HostProfile? = null,
    val calmConnectionState: CalmConnectionState = CalmConnectionState.Connecting,
    val onlineNodes: List<HostInfo> = emptyList(),
    val pairedDevices: List<DeviceView> = emptyList(),
    val agyQuota: AgyQuotaSnapshotView? = null,
    val usageReport: UsageReportResponse? = null,
    val themeMode: ThemeMode = ThemeMode.SYSTEM,
    val backgroundApprovalAlerts: Boolean = false,
)

@HiltViewModel
class HostsViewModel @Inject constructor(
    private val hostCoordinator: ActiveHostCoordinator,
) : ViewModel() {

    val uiState: StateFlow<HostsDashboardUiState> = combine(
        hostCoordinator.hosts,
        hostCoordinator.activeHost,
        hostCoordinator.calmConnectionState,
        hostCoordinator.onlineNodes,
        hostCoordinator.pairedDevices,
        hostCoordinator.agyQuota,
        hostCoordinator.usageReport,
        hostCoordinator.themeMode,
        hostCoordinator.backgroundApprovalAlerts,
    ) { values ->
        @Suppress("UNCHECKED_CAST")
        HostsDashboardUiState(
            hosts = values[0] as List<HostProfile>,
            activeHost = values[1] as HostProfile?,
            calmConnectionState = values[2] as CalmConnectionState,
            onlineNodes = values[3] as List<HostInfo>,
            pairedDevices = values[4] as List<DeviceView>,
            agyQuota = values[5] as AgyQuotaSnapshotView?,
            usageReport = values[6] as UsageReportResponse?,
            themeMode = values[7] as ThemeMode,
            backgroundApprovalAlerts = values[8] as Boolean,
        )
    }.stateIn(
        scope = viewModelScope,
        started = SharingStarted.WhileSubscribed(5_000),
        initialValue = HostsDashboardUiState(),
    )

    fun switchHost(hostProfileId: String) = hostCoordinator.switchHost(hostProfileId)

    fun setThemeMode(mode: ThemeMode) = hostCoordinator.setThemeMode(mode)

    fun setBackgroundApprovalAlerts(enabled: Boolean) =
        hostCoordinator.setBackgroundApprovalAlerts(enabled)

    fun refreshUsage() = hostCoordinator.refreshUsage()

    fun revokeDevice(deviceId: String) {
        viewModelScope.launch {
            hostCoordinator.revokeDevice(deviceId)
        }
    }

    fun removeLocalHost(hostProfileId: String) = hostCoordinator.removeHost(hostProfileId)

    fun retrySync() = hostCoordinator.retrySync()
}
