package ai.ello.android.ui.scanner

import ai.ello.android.core.model.Base64UrlCodec
import ai.ello.android.core.model.PairingTransportHint
import ai.ello.android.testing.FakeConnectivityObserver
import ai.ello.android.testing.FakePairingDataSource
import ai.ello.android.testing.MainDispatcherRule
import ai.ello.android.testing.sampleHostProfile
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test

/**
 * Unit tests for `QrScannerViewModel` (offline QR scan + loopback interception + `13-pairing-verify`):
 * - Intercepts `127.0.0.1`, `localhost`, and `::1` loopback QR URIs locally with zero network calls;
 * - Transitions valid LAN / Tailscale pairing QR codes into `PairingVerifyScreen` with grouped
 *   11-char Ed25519 fingerprint;
 * - Preserves `PairingVerifyScreen` with inline error copy when Ed25519 signature or handshake fails,
 *   and completes cleanly on verified exchange.
 */
@OptIn(ExperimentalCoroutinesApi::class)
class QrScannerViewModelTest {

    @get:Rule
    val mainDispatcherRule = MainDispatcherRule()

    private val validCode = Base64UrlCodec.encodeNoPad(ByteArray(16) { (it + 3).toByte() })
    private val validFingerprint = Base64UrlCodec.encodeNoPad(ByteArray(8) { (it + 11).toByte() })
    private val nowEpoch = 1_700_000_000L

    private fun buildPairingUri(endpoint: String, mode: String = "d"): String {
        val encoded = Base64UrlCodec.encodeNoPad(endpoint.toByteArray(Charsets.UTF_8))
        val exp = nowEpoch + 600L
        return "ello://pair?v=1&e=$encoded&c=$validCode&fp=$validFingerprint&r=u&x=$exp&m=$mode"
    }

    @Test
    fun loopbackEndpointsAreInterceptedLocallyWithZeroNetworkRequests() = runTest(mainDispatcherRule.dispatcher) {
        val fakePairing = FakePairingDataSource(nowEpochSeconds = nowEpoch)
        val vm = QrScannerViewModel(fakePairing, FakeConnectivityObserver())

        val loopbackEndpoints = listOf(
            "http://127.0.0.1:8765",
            "http://localhost:8765",
            "http://[::1]:8765",
        )

        for (endpoint in loopbackEndpoints) {
            vm.onRawUriReceived(buildPairingUri(endpoint))
            val state = vm.uiState.value
            assertNull("Loopback $endpoint must not enter fingerprint verify screen", state.pendingConfirmation)
            assertTrue("Loopback $endpoint must set isLoopbackBlocked", state.isLoopbackBlocked)
            assertEquals(QrScannerViewModel.LOOPBACK_BLOCKED_COPY, state.errorMessage)
            assertEquals("Loopback interception must make ZERO network calls", 0, fakePairing.completePairingCalls)
            vm.clearError()
            assertNull(vm.uiState.value.errorMessage)
            assertFalse(vm.uiState.value.isLoopbackBlocked)
        }

        // Manual input with loopback address is also intercepted locally
        vm.onManualInputSubmitted(
            endpoint = "http://127.0.0.1:18421",
            code = validCode,
            fingerprint = validFingerprint,
            nowEpochSeconds = nowEpoch,
        )
        assertNull(vm.uiState.value.pendingConfirmation)
        assertTrue(vm.uiState.value.isLoopbackBlocked)
        assertEquals(0, fakePairing.completePairingCalls)
    }

    @Test
    fun validTailscaleQrAdvancesToFingerprintVerifyScreenAndHandlesHandshakeFailureAndSuccess() =
        runTest(mainDispatcherRule.dispatcher) {
            val fakePairing = FakePairingDataSource(nowEpochSeconds = nowEpoch)
            val vm = QrScannerViewModel(fakePairing, FakeConnectivityObserver())

            val tailscaleUri = buildPairingUri("https://macbook-pro.tail8a2c.ts.net")
            vm.onRawUriReceived(tailscaleUri)

            val verifyState = vm.uiState.value
            assertNotNull(verifyState.pendingConfirmation)
            assertFalse(verifyState.isLoopbackBlocked)
            assertNull(verifyState.errorMessage)
            assertEquals(0, fakePairing.completePairingCalls)

            val parsed = verifyState.pendingConfirmation!!
            assertEquals(validFingerprint, parsed.fingerprint)
            assertEquals(11, parsed.fingerprint.length)
            assertTrue(parsed.groupedFingerprintDisplay.contains(" · "))
            assertEquals(PairingTransportHint.DIRECT, parsed.transportHint)
            assertEquals("Tailscale 直连", QrScannerViewModel.formatTransportChannel(parsed))
            assertEquals("macbook-pro", QrScannerViewModel.deriveHostDisplayTitle(parsed.endpoint))
            assertEquals("macbook-pro.tail8a2c.ts.net", QrScannerViewModel.formatEndpointAddress(parsed.endpoint))

            // 1) Signature/handshake failure keeps user on PairingVerifyScreen with inline red error
            fakePairing.nextCompleteResult = Result.failure(SecurityException("主机身份验签失败"))
            vm.confirmPairing()
            runCurrent()

            assertEquals(1, fakePairing.completePairingCalls)
            assertFalse(vm.uiState.value.pairedSuccessfully)
            assertNotNull("Failure must stay on PairingVerifyScreen for inline feedback", vm.uiState.value.pendingConfirmation)
            assertEquals("主机身份验签失败", vm.uiState.value.verifyErrorMessage)

            // 2) Successful Ed25519 verified handshake completes pairing
            fakePairing.nextCompleteResult = Result.success(
                sampleHostProfile("host_new", "MacBook Pro"),
            )
            vm.confirmPairing()
            runCurrent()

            assertEquals(2, fakePairing.completePairingCalls)
            assertTrue(vm.uiState.value.pairedSuccessfully)
            assertNull(vm.uiState.value.pendingConfirmation)
            assertNull(vm.uiState.value.verifyErrorMessage)
        }

    @Test
    fun dismissConfirmationReturnsCleanlyToScanner() = runTest(mainDispatcherRule.dispatcher) {
        val fakePairing = FakePairingDataSource(nowEpochSeconds = nowEpoch)
        val vm = QrScannerViewModel(fakePairing, FakeConnectivityObserver())

        vm.onRawUriReceived(buildPairingUri("http://192.168.1.42:8765"))
        assertNotNull(vm.uiState.value.pendingConfirmation)
        assertEquals("局域网直连", QrScannerViewModel.formatTransportChannel(vm.uiState.value.pendingConfirmation!!))
        assertEquals("Ello 主机", QrScannerViewModel.deriveHostDisplayTitle("http://192.168.1.42:8765"))

        vm.dismissConfirmation()
        assertNull(vm.uiState.value.pendingConfirmation)
        assertNull(vm.uiState.value.verifyErrorMessage)
        assertNull(vm.uiState.value.errorMessage)
    }

    @Test
    fun connectivityChangesUpdatePairingVerifyOnlineStatusInRealTime() = runTest(mainDispatcherRule.dispatcher) {
        val fakePairing = FakePairingDataSource(nowEpochSeconds = nowEpoch)
        val fakeConnectivity = FakeConnectivityObserver(initialOnline = false)
        val vm = QrScannerViewModel(fakePairing, fakeConnectivity)
        runCurrent()

        assertFalse(vm.uiState.value.isOnline)
        fakeConnectivity.onlineFlow.value = true
        runCurrent()
        assertTrue(vm.uiState.value.isOnline)
    }
}
