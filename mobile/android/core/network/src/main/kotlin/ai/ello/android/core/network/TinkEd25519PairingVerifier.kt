package ai.ello.android.core.network

import ai.ello.android.core.model.PairingExchangeCrypto
import ai.ello.android.core.model.PairingExchangeResponse
import com.google.crypto.tink.subtle.Ed25519Verify
import java.security.GeneralSecurityException
import javax.inject.Inject
import javax.inject.Singleton

/**
 * Verifies Ello main-brain Ed25519 pairing challenge proofs using Google Tink [Ed25519Verify].
 *
 * Ensures both:
 * 1. `SHA-256(server_public_key)[0..7]` matches the scanned QR fingerprint `fp`
 * 2. `challenge_signature` verifies over `pairing_exchange_v1|<challenge>|<server_id>|<device_id>|<sha256_hex(code)>`
 */
@Singleton
class TinkEd25519PairingVerifier @Inject constructor() {

    fun verify(
        response: PairingExchangeResponse,
        expectedFingerprint: String,
        challenge: String,
        code: String,
    ): Boolean = PairingExchangeCrypto.verifyExchangeResponse(
        response = response,
        expectedFingerprint = expectedFingerprint,
        challenge = challenge,
        code = code,
        verifySignature = { rawPublicKey, signature, message ->
            try {
                Ed25519Verify(rawPublicKey).verify(signature, message)
                true
            } catch (_: GeneralSecurityException) {
                false
            }
        },
    )
}
