package ai.ello.android.core.network

import android.content.Context
import android.net.ConnectivityManager
import android.net.Network
import android.net.NetworkCapabilities
import dagger.hilt.android.qualifiers.ApplicationContext
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import javax.inject.Inject
import javax.inject.Singleton

/** Reactive network availability contract consumed by sync recovery and pairing verification. */
interface ConnectivityObserver {
    val isOnline: StateFlow<Boolean>
}

/**
 * Zero-dependency reactive network monitor backed by [ConnectivityManager.registerDefaultNetworkCallback].
 *
 * Treats both internet-capable networks and VPN/Tailscale transports as online so LAN/Tailscale
 * hosts recover immediately when leaving airplane mode or switching between Wi-Fi and 5G.
 */
@Singleton
class NetworkConnectivityMonitor @Inject constructor(
    @ApplicationContext context: Context,
) : ConnectivityObserver {

    private val connectivityManager: ConnectivityManager? =
        context.getSystemService(ConnectivityManager::class.java)

    private val _isOnline = MutableStateFlow(computeOnlineNow())
    override val isOnline: StateFlow<Boolean> = _isOnline.asStateFlow()

    private val networkCallback = object : ConnectivityManager.NetworkCallback() {
        override fun onAvailable(network: Network) {
            _isOnline.value = computeOnlineNow()
        }

        override fun onLost(network: Network) {
            _isOnline.value = computeOnlineNow()
        }

        override fun onCapabilitiesChanged(network: Network, networkCapabilities: NetworkCapabilities) {
            _isOnline.value = isCapabilitiesReachable(networkCapabilities) || computeOnlineNow()
        }

        override fun onUnavailable() {
            _isOnline.value = false
        }
    }

    init {
        runCatching {
            connectivityManager?.registerDefaultNetworkCallback(networkCallback)
        }
    }

    private fun computeOnlineNow(): Boolean {
        val cm = connectivityManager ?: return true
        val active = runCatching { cm.activeNetwork }.getOrNull() ?: return false
        val caps = runCatching { cm.getNetworkCapabilities(active) }.getOrNull() ?: return false
        return isCapabilitiesReachable(caps)
    }

    companion object {
        internal fun isCapabilitiesReachable(caps: NetworkCapabilities): Boolean {
            if (caps.hasCapability(NetworkCapabilities.NET_CAPABILITY_INTERNET)) return true
            if (caps.hasTransport(NetworkCapabilities.TRANSPORT_VPN)) return true
            return false
        }
    }
}
