package ai.ello.android.core.network

import ai.ello.android.core.model.EndpointSecurityValidator
import ai.ello.android.core.model.PairingUriException
import dagger.Module
import dagger.Provides
import dagger.hilt.InstallIn
import dagger.hilt.components.SingletonComponent
import okhttp3.Interceptor
import okhttp3.OkHttpClient
import okhttp3.Response
import java.io.IOException
import java.util.concurrent.TimeUnit
import javax.inject.Singleton

/**
 * Network-layer interceptor that validates every outgoing request origin through
 * [EndpointSecurityValidator] right before socket transmission, blocking any cleartext public-host
 * downgrade or malformed target at the transport boundary.
 */
class EndpointSecurityNetworkInterceptor : Interceptor {
    override fun intercept(chain: Interceptor.Chain): Response {
        val request = chain.request()
        val url = request.url
        val origin = buildString {
            append(url.scheme)
            append("://")
            val host = url.host
            if (host.contains(':') && !host.startsWith('[')) {
                append('[')
                append(host)
                append(']')
            } else {
                append(host)
            }
            val isDefaultPort = (url.scheme == "http" && url.port == 80) ||
                (url.scheme == "https" && url.port == 443)
            if (!isDefaultPort) {
                append(':')
                append(url.port)
            }
        }
        try {
            EndpointSecurityValidator.validateAndNormalize(origin)
        } catch (e: PairingUriException) {
            throw IOException(e.message ?: "Blocked unsafe network endpoint", e)
        }
        return chain.proceed(request)
    }
}

@Module
@InstallIn(SingletonComponent::class)
object NetworkModule {
    /**
     * Constructs a hardened [OkHttpClient] with automatic HTTP/HTTPS redirects disabled and a
     * network-layer [EndpointSecurityNetworkInterceptor] guarding every packet.
     */
    fun createHardenedOkHttpClient(): OkHttpClient {
        val securityInterceptor = EndpointSecurityNetworkInterceptor()
        return OkHttpClient.Builder()
            .followRedirects(false)
            .followSslRedirects(false)
            .addInterceptor(securityInterceptor)
            .addNetworkInterceptor(securityInterceptor)
            .connectTimeout(15, TimeUnit.SECONDS)
            .readTimeout(30, TimeUnit.SECONDS)
            .writeTimeout(30, TimeUnit.SECONDS)
            .pingInterval(25, TimeUnit.SECONDS)
            .build()
    }

    @Provides
    @Singleton
    fun provideOkHttpClient(): OkHttpClient = createHardenedOkHttpClient()

    @Provides
    @Singleton
    fun provideConnectivityObserver(impl: NetworkConnectivityMonitor): ConnectivityObserver = impl
}
