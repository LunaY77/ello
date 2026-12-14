package ai.ello.android.ui.hosts

import ai.ello.android.core.model.AgyQuotaSnapshot
import ai.ello.android.core.model.DesktopHostInfo
import ai.ello.android.core.model.DeviceView
import ai.ello.android.core.model.HostProfile
import ai.ello.android.core.model.SyncConnectionState
import ai.ello.android.core.model.ThemeMode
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
    val connectionState: SyncConnectionState = SyncConnectionState.Idle,
    val onlineNodes: List<DesktopHostInfo> = emptyList(),
    val pairedDevices: List<DeviceView> = emptyList(),
    val agyQuota: AgyQuotaSnapshot? = null,
    val themeMode: ThemeMode = ThemeMode.SYSTEM,
)

@HiltViewModel
class HostsViewModel @Inject constructor(
    private val hostCoordinator: ActiveHostCoordinator,
) : ViewModel() {

    val uiState: StateFlow<HostsDashboardUiState> = combine(
        hostCoordinator.hosts,
        hostCoordinator.activeHost,
        hostCoordinator.connectionState,
        hostCoordinator.onlineNodes,
        hostCoordinator.pairedDevices,
        hostCoordinator.agyQuota,
        hostCoordinator.themeMode,
    ) { values ->
        @Suppress("UNCHECKED_CAST")
        HostsDashboardUiState(
            hosts = values[0] as List<HostProfile>,
            activeHost = values[1] as HostProfile?,
            connectionState = values[2] as SyncConnectionState,
            onlineNodes = values[3] as List<DesktopHostInfo>,
            pairedDevices = values[4] as List<DeviceView>,
            agyQuota = values[5] as AgyQuotaSnapshot?,
            themeMode = values[6] as ThemeMode,
        )
    }.stateIn(
        scope = viewModelScope,
        started = SharingStarted.WhileSubscribed(5_000),
        initialValue = HostsDashboardUiState(),
    )

    fun switchHost(hostProfileId: String) = hostCoordinator.switchHost(hostProfileId)

    fun setThemeMode(mode: ThemeMode) = hostCoordinator.setThemeMode(mode)

    fun revokeDevice(deviceId: String) {
        viewModelScope.launch {
            hostCoordinator.revokeDevice(deviceId)
        }
    }

    fun removeLocalHost(hostProfileId: String) = hostCoordinator.removeHost(hostProfileId)

    fun retrySync() = hostCoordinator.retrySync()
}
