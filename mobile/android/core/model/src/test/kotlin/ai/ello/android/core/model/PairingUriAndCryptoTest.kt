package ai.ello.android.core.model

import com.google.crypto.tink.subtle.Ed25519Sign
import com.google.crypto.tink.subtle.Ed25519Verify
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test
import java.security.GeneralSecurityException

/**
 * Unit tests for `ello://pair?v=1&...` URI parsing, loopback QR interception,
 * role/expiry guards, 128-bit challenge generation, and Tink Ed25519 verification.
 */
class PairingUriAndCryptoTest {

    private fun sampleValidUri(
        endpoint: String = "http://100.84.12.9:18421",
        code: String = Base64UrlCodec.encodeNoPad(ByteArray(16) { (it + 1).toByte() }),
        fp: String = Base64UrlCodec.encodeNoPad(ByteArray(8) { (it + 10).toByte() }),
        role: String = "u",
        expiresUnix: Long = 2_000_000_000L,
        mode: String? = null,
    ): String {
        val encodedEndpoint = Base64UrlCodec.encodeNoPad(endpoint.toByteArray(Charsets.UTF_8))
        val suffix = if (mode != null) "&m=$mode" else ""
        return "ello://pair?v=1&e=$encodedEndpoint&c=$code&fp=$fp&r=$role&x=$expiresUnix$suffix"
    }

    @Test
    fun parsesValidUiClientPairingUriAndFormats11CharGroupedFingerprint() {
        val code = Base64UrlCodec.encodeNoPad(ByteArray(16) { (it + 3).toByte() })
        val fp = "K7mP9xQ2R4A" // 11-char canonical base64url (8 zero-padded bits -> ends with 'A')
        val uri = sampleValidUri(code = code, fp = fp, expiresUnix = 1_900_000_100L)

        val parsed = PairingUriParser.parse(uri, nowEpochSeconds = 1_900_000_000L).getOrThrow()
        assertEquals("1", parsed.version)
        assertEquals("http://100.84.12.9:18421", parsed.endpoint)
        assertEquals(code, parsed.code)
        assertEquals(fp, parsed.fingerprint)
        assertEquals("K7mP · 9xQ2 · R4A", parsed.groupedFingerprintDisplay)
        assertEquals(DeviceRole.UI_CLIENT, parsed.role)
        assertEquals(1_900_000_100L, parsed.expiresUnix)
        assertEquals(PairingTransportHint.DIRECT, parsed.transportHint)
    }

    @Test
    fun interceptsLoopbackQrEndpointsWithActionableDesktopGuidanceBeforeNetworkCall() {
        val loopbackEndpoints = listOf(
            "http://127.0.0.1:18421",
            "http://127.0.1.5:18421",
            "http://localhost:18421",
            "http://dev.localhost:18421",
            "http://[::1]:18421",
            "https://127.0.0.1:8443",
            "https://localhost:8443",
        )
        for (loopback in loopbackEndpoints) {
            val blocked = PairingUriParser.parse(sampleValidUri(endpoint = loopback), nowEpochSeconds = 100L)
            assertTrue(
                "Expected LoopbackEndpointNotReachable for $loopback, got ${blocked.exceptionOrNull()}",
                blocked.exceptionOrNull() is PairingUriException.LoopbackEndpointNotReachable,
            )
            val msg = blocked.exceptionOrNull()!!.message.orEmpty()
            assertTrue(msg.contains("Tailscale") || msg.contains("局域网"))

            // Explicit opt-in (e.g., local USB adb-reverse or MockWebServer tests) permits loopback.
            val allowedOptIn = PairingUriParser.parse(
                sampleValidUri(endpoint = loopback),
                nowEpochSeconds = 100L,
                allowLoopback = true,
            )
            assertTrue("Expected allowLoopback=true to permit $loopback", allowedOptIn.isSuccess)
        }
    }

    @Test
    fun parsesRelayTransportHintWhenPresent() {
        val uri = sampleValidUri(mode = "r", expiresUnix = 1_900_000_500L)
        val parsed = PairingUriParser.parse(uri, nowEpochSeconds = 1_900_000_000L).getOrThrow()
        assertEquals(PairingTransportHint.RELAY, parsed.transportHint)
    }

    @Test
    fun rejectsExecutionNodeRoleForAndroidClient() {
        val uri = sampleValidUri(role = "n", expiresUnix = 1_900_000_500L)
        val result = PairingUriParser.parse(uri, nowEpochSeconds = 1_900_000_000L)
        assertTrue(result.isFailure)
        val error = result.exceptionOrNull()
        assertTrue(error is PairingUriException.ExecutionNodeRoleNotSupported)
        assertTrue(error!!.message!!.contains("执行节点"))
    }

    @Test
    fun rejectsExpiredPairingUriLocally() {
        val uri = sampleValidUri(expiresUnix = 1_900_000_000L)
        val result = PairingUriParser.parse(uri, nowEpochSeconds = 1_900_000_000L)
        assertTrue(result.isFailure)
        assertTrue(result.exceptionOrNull() is PairingUriException.Expired)
    }

    @Test
    fun rejectsUnsupportedVersionAndInvalidScheme() {
        val badScheme = "https://pair?v=1&e=aHR0cDovL2xvY2FsaG9zdDo4NzY1"
        assertTrue(
            PairingUriParser.parse(badScheme, nowEpochSeconds = 100L).exceptionOrNull()
                is PairingUriException.InvalidSchemeOrHost,
        )

        val badVersion = sampleValidUri().replace("v=1", "v=2")
        assertTrue(
            PairingUriParser.parse(badVersion, nowEpochSeconds = 100L).exceptionOrNull()
                is PairingUriException.UnsupportedVersion,
        )
    }

    @Test
    fun rejectsNonCanonicalBase64UrlMalleableCode() {
        val canonicalCode = Base64UrlCodec.encodeNoPad(ByteArray(16) { 0 })
        assertEquals("AAAAAAAAAAAAAAAAAAAAAA", canonicalCode)
        val malleableCode = "AAAAAAAAAAAAAAAAAAAAAB"
        val uri = sampleValidUri(code = malleableCode, expiresUnix = 2_000_000_000L)
        assertTrue(
            PairingUriParser.parse(uri, nowEpochSeconds = 100L).exceptionOrNull()
                is PairingUriException.InvalidCode,
        )
    }

    @Test
    fun generatesValid128BitChallenge() {
        val challenge = PairingChallengeGenerator.generate()
        assertEquals(22, challenge.length)
        val decoded = Base64UrlCodec.decodeNoPad(challenge)
        assertEquals(16, decoded?.size)
    }

    @Test
    fun verifiesValidTinkEd25519ChallengeSignatureAndRejectsTampering() {
        val keyPair = Ed25519Sign.KeyPair.newKeyPair()
        val signer = Ed25519Sign(keyPair.privateKey)
        val serverPublicKeyB64 = Base64UrlCodec.encodeNoPad(keyPair.publicKey)
        val fingerprint = PairingExchangeCrypto.computePublicKeyFingerprint(keyPair.publicKey)
        assertEquals(11, fingerprint.length)

        val challenge = PairingChallengeGenerator.generate()
        val code = Base64UrlCodec.encodeNoPad(ByteArray(16) { (it + 9).toByte() })
        val serverId = "srv_01JFAKE0000000000000000001"
        val deviceId = "dev_01JFAKE0000000000000000002"

        val message = PairingExchangeCrypto.buildExchangeMessage(
            challenge = challenge,
            serverId = serverId,
            deviceId = deviceId,
            code = code,
        )
        val signatureB64 = Base64UrlCodec.encodeNoPad(signer.sign(message))

        val validResponse = PairingExchangeResponse(
            deviceId = deviceId,
            deviceToken = "ello_dev_01JFAKE0000000000000000002.secret_token_value_12345678901234567890123",
            role = DeviceRole.UI_CLIENT,
            scopes = listOf("api:read", "api:write"),
            serverId = serverId,
            serverName = "MacBook Pro",
            serverPublicKey = serverPublicKeyB64,
            serverFingerprint = fingerprint,
            challengeSignature = signatureB64,
        )

        val tinkVerifier: (ByteArray, ByteArray, ByteArray) -> Boolean = { pub, sig, msg ->
            try {
                Ed25519Verify(pub).verify(sig, msg)
                true
            } catch (_: GeneralSecurityException) {
                false
            }
        }

        assertTrue(
            PairingExchangeCrypto.verifyExchangeResponse(
                response = validResponse,
                expectedFingerprint = fingerprint,
                challenge = challenge,
                code = code,
                verifySignature = tinkVerifier,
            ),
        )

        assertFalse(
            PairingExchangeCrypto.verifyExchangeResponse(
                response = validResponse,
                expectedFingerprint = fingerprint,
                challenge = PairingChallengeGenerator.generate(),
                code = code,
                verifySignature = tinkVerifier,
            ),
        )

        val badSigBytes = Base64UrlCodec.decodeNoPad(signatureB64)!!.copyOf()
        badSigBytes[0] = (badSigBytes[0].toInt() xor 0xFF).toByte()
        assertFalse(
            PairingExchangeCrypto.verifyExchangeResponse(
                response = validResponse.copy(challengeSignature = Base64UrlCodec.encodeNoPad(badSigBytes)),
                expectedFingerprint = fingerprint,
                challenge = challenge,
                code = code,
                verifySignature = tinkVerifier,
            ),
        )

        val attackerKeyPair = Ed25519Sign.KeyPair.newKeyPair()
        val attackerSig = Base64UrlCodec.encodeNoPad(Ed25519Sign(attackerKeyPair.privateKey).sign(message))
        assertFalse(
            PairingExchangeCrypto.verifyExchangeResponse(
                response = validResponse.copy(
                    serverPublicKey = Base64UrlCodec.encodeNoPad(attackerKeyPair.publicKey),
                    challengeSignature = attackerSig,
                ),
                expectedFingerprint = fingerprint,
                challenge = challenge,
                code = code,
                verifySignature = tinkVerifier,
            ),
        )

        assertTrue(PairingExchangeCrypto.validateIssuedCredentials(validResponse, DeviceRole.UI_CLIENT))
        assertFalse(
            PairingExchangeCrypto.validateIssuedCredentials(
                validResponse.copy(role = DeviceRole.EXECUTION_NODE),
                DeviceRole.UI_CLIENT,
            ),
        )
        assertFalse(
            PairingExchangeCrypto.validateIssuedCredentials(
                validResponse.copy(deviceToken = "bad_prefix_token"),
                DeviceRole.UI_CLIENT,
            ),
        )
        assertFalse(
            PairingExchangeCrypto.validateIssuedCredentials(
                validResponse.copy(deviceToken = "ello_dev_"),
                DeviceRole.UI_CLIENT,
            ),
        )
    }

    @Test
    fun rejectsPairingUriSmugglingUserinfoPortFragmentAndDuplicateQueryParams() {
        val base = sampleValidUri(expiresUnix = 2_000_000_000L)

        val withUserInfo = base.replace("ello://pair?", "ello://attacker@pair?")
        assertTrue(
            PairingUriParser.parse(withUserInfo, nowEpochSeconds = 100L).exceptionOrNull()
                is PairingUriException.InvalidSchemeOrHost,
        )

        val withPort = base.replace("ello://pair?", "ello://pair:9999?")
        assertTrue(
            PairingUriParser.parse(withPort, nowEpochSeconds = 100L).exceptionOrNull()
                is PairingUriException.InvalidSchemeOrHost,
        )

        val withFragment = "$base#evil"
        assertTrue(
            PairingUriParser.parse(withFragment, nowEpochSeconds = 100L).exceptionOrNull()
                is PairingUriException.InvalidSchemeOrHost,
        )

        val duplicateRole = base.replace("&r=u&", "&r=n&r=u&")
        assertTrue(
            PairingUriParser.parse(duplicateRole, nowEpochSeconds = 100L).exceptionOrNull()
                is PairingUriException.DuplicateQueryParameter,
        )
    }

    @Test
    fun rejectsPublicCleartextHttpAndEndpointSmugglingWhileAllowingPrivateAndHttpsEndpoints() {
        val smuggledEndpoints = listOf(
            "http://100.64.1.1:8765?evil=1",
            "http://100.64.1.1:8765#frag",
            "http://user:pass@100.64.1.1:8765",
            "http://100.64.1.1:8765/injected",
        )
        for (bad in smuggledEndpoints) {
            val res = PairingUriParser.parse(sampleValidUri(endpoint = bad), nowEpochSeconds = 100L)
            assertTrue("Expected InvalidEndpoint for $bad", res.exceptionOrNull() is PairingUriException.InvalidEndpoint)
        }

        val publicCleartext = listOf(
            "http://8.8.8.8:8765",
            "http://1.1.1.1:8765",
            "http://100.128.0.1:8765",
            "http://172.32.0.1:8765",
            "http://host.example.com:8765",
            "http://evil.ts.net.attacker.com:8765",
            "http://[2001:4860:4860::8888]:8765",
            "http://[::ffff:8.8.8.8]:8765",
            "http://0177.0.0.1:8765",
            "http://2130706433:8765",
        )
        for (bad in publicCleartext) {
            val res = PairingUriParser.parse(sampleValidUri(endpoint = bad), nowEpochSeconds = 100L)
            assertTrue(
                "Expected CleartextPublicEndpointNotAllowed for $bad, got ${res.exceptionOrNull()}",
                res.exceptionOrNull() is PairingUriException.CleartextPublicEndpointNotAllowed,
            )
        }

        val allowed = listOf(
            "https://host.example.com:8443",
            "https://8.8.8.8:8443",
            "http://10.0.0.5:8765",
            "http://172.16.1.2:8765",
            "http://192.168.1.10:8765",
            "http://169.254.1.5:8765",
            "http://[fe80::1]:8765",
            "http://[fc00::1]:8765",
            "http://[fd7a:115c:a1e0::1]:8765",
            "http://100.64.0.1:8765",
            "http://100.127.255.254:8765",
            "http://my-mac.ts.net:8765",
            "http://my-mac.local:8765",
        )
        for (ok in allowed) {
            val res = PairingUriParser.parse(sampleValidUri(endpoint = ok), nowEpochSeconds = 100L)
            assertTrue("Expected allowed endpoint $ok, failed with ${res.exceptionOrNull()}", res.isSuccess)
        }
    }
}
