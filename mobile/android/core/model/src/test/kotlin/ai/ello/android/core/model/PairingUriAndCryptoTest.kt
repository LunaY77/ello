package ai.ello.android.core.model

import com.google.crypto.tink.subtle.Ed25519Sign
import com.google.crypto.tink.subtle.Ed25519Verify
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test
import java.security.GeneralSecurityException

/**
 * Unit tests for `ello://pair?v=1&...` URI parsing, role/expiry guards,
 * 128-bit challenge generation, and Tink Ed25519 anti-spoofing verification.
 */
class PairingUriAndCryptoTest {

    private fun sampleValidUri(
        endpoint: String = "http://100.84.12.9:8765",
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
    fun parsesValidUiClientPairingUri() {
        val code = Base64UrlCodec.encodeNoPad(ByteArray(16) { (it + 3).toByte() })
        val fp = Base64UrlCodec.encodeNoPad(ByteArray(8) { (it + 7).toByte() })
        val uri = sampleValidUri(code = code, fp = fp, expiresUnix = 1_900_000_100L)

        val parsed = PairingUriParser.parse(uri, nowEpochSeconds = 1_900_000_000L).getOrThrow()
        assertEquals("1", parsed.version)
        assertEquals("http://100.84.12.9:8765", parsed.endpoint)
        assertEquals(code, parsed.code)
        assertEquals(fp, parsed.fingerprint)
        assertEquals(DeviceRole.UI_CLIENT, parsed.role)
        assertEquals(1_900_000_100L, parsed.expiresUnix)
        assertEquals(PairingTransportHint.DIRECT, parsed.transportHint)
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
        // 16 bytes -> 22 chars; last char in standard base64url only uses top 2 bits (A, Q, g, w).
        // Flipping trailing unused bit ('B') must be rejected.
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
            serverName = "Windows Main Brain",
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

        // Valid proof passes
        assertTrue(
            PairingExchangeCrypto.verifyExchangeResponse(
                response = validResponse,
                expectedFingerprint = fingerprint,
                challenge = challenge,
                code = code,
                verifySignature = tinkVerifier,
            ),
        )

        // Tampered challenge fails
        assertFalse(
            PairingExchangeCrypto.verifyExchangeResponse(
                response = validResponse,
                expectedFingerprint = fingerprint,
                challenge = PairingChallengeGenerator.generate(),
                code = code,
                verifySignature = tinkVerifier,
            ),
        )

        // Tampered signature fails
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

        // Impersonated server keypair (fingerprint mismatch) fails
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
    }
}
