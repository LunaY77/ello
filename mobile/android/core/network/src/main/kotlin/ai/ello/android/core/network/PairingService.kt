package ai.ello.android.core.network

import ai.ello.android.core.model.DevicePlatform
import ai.ello.android.core.model.DeviceRole
import ai.ello.android.core.model.EndpointSecurityValidator
import ai.ello.android.core.model.HostCredentials
import ai.ello.android.core.model.HostProfile
import ai.ello.android.core.model.PairingChallengeGenerator
import ai.ello.android.core.model.PairingExchangeCrypto
import ai.ello.android.core.model.PairingExchangeRequest
import ai.ello.android.core.model.PairingUriParser
import ai.ello.android.core.model.ParsedPairingUri
import android.os.Build
import java.util.UUID
import javax.inject.Inject
import javax.inject.Singleton

/** Thrown when the remote brain fails Ed25519 challenge proof or QR fingerprint verification. */
class PairingSecurityException(message: String) : SecurityException(message)

/**
 * End-to-end RFC-3A pairing coordinator:
 * 1. Parses and validates `ello://pair?v=1&...` locally (`v=1`, `r=u`, unexpired `x`)
 * 2. Generates a fresh 128-bit challenge and exchanges code via `POST /v1/pairing/exchange`
 * 3. Verifies `SHA-256(server_public_key)[0..7] == fp` and Tink `Ed25519Verify` signature
 * 4. Persists credentials into Tink AEAD + Android Keystore DataStore ONLY on verified proof
 */
@Singleton
class PairingService @Inject constructor(
    private val apiClient: ElloApiClient,
    private val verifier: TinkEd25519PairingVerifier,
    private val hostStore: EncryptedHostStore,
) {
    /** Parses [rawUri] locally without performing network I/O (used to render the confirmation card). */
    fun parseForConfirmation(
        rawUri: String,
        nowEpochSeconds: Long = System.currentTimeMillis() / 1000L,
    ): Result<ParsedPairingUri> = PairingUriParser.parse(rawUri, nowEpochSeconds = nowEpochSeconds)

    /** Executes the challenge-response exchange and persists the host only after Ed25519 proof succeeds. */
    suspend fun completePairing(
        parsedUri: ParsedPairingUri,
        deviceName: String = defaultAndroidDeviceName(),
        nowEpochSeconds: Long = System.currentTimeMillis() / 1000L,
    ): Result<HostProfile> = runCatching {
        if (parsedUri.expiresUnix <= nowEpochSeconds) {
            throw ai.ello.android.core.model.PairingUriException.Expired()
        }
        val validatedEndpoint = EndpointSecurityValidator.validateAndNormalize(parsedUri.endpoint)

        val challenge = PairingChallengeGenerator.generate()
        val response = apiClient.exchangePairingCode(
            endpoint = validatedEndpoint,
            request = PairingExchangeRequest(
                code = parsedUri.code,
                challenge = challenge,
                deviceName = deviceName.ifBlank { "Android Companion" },
                platform = DevicePlatform.ANDROID,
            ),
        )

        val verified = verifier.verify(
            response = response,
            expectedFingerprint = parsedUri.fingerprint,
            challenge = challenge,
            code = parsedUri.code,
        )
        if (!verified) {
            // Immediately discard untrusted credentials; never write to Keystore or DataStore.
            throw PairingSecurityException("主脑身份验签失败：公钥指纹或 Ed25519 挑战签名不匹配，已拒绝保存凭据")
        }
        if (!PairingExchangeCrypto.validateIssuedCredentials(response, expectedRole = DeviceRole.UI_CLIENT)) {
            throw PairingSecurityException("主脑返回了非法的设备角色或令牌格式（仅允许 ui_client 与 ello_dev_ 令牌），已拒绝保存凭据")
        }

        val profileId = "host_${response.serverId}_${UUID.randomUUID().toString().take(8)}"
        val tokenPrefix = response.deviceId.removePrefix("dev_").take(8)
        val profile = HostProfile(
            id = profileId,
            serverId = response.serverId,
            serverName = response.serverName,
            endpoint = validatedEndpoint,
            serverFingerprint = response.serverFingerprint,
            deviceId = response.deviceId,
            tokenPrefix = tokenPrefix,
            transportHint = parsedUri.transportHint,
            addedAtEpochMs = System.currentTimeMillis(),
        )
        val credentials = HostCredentials(
            hostProfileId = profileId,
            deviceId = response.deviceId,
            deviceToken = response.deviceToken,
            serverPublicKey = response.serverPublicKey,
            serverFingerprint = response.serverFingerprint,
        )

        hostStore.savePairedHost(profile, credentials)
        profile
    }

    private fun defaultAndroidDeviceName(): String {
        val model = runCatching { Build.MODEL }.getOrNull().orEmpty().trim()
        val manufacturer = runCatching { Build.MANUFACTURER }.getOrNull().orEmpty().trim()
        return when {
            model.isNotEmpty() && manufacturer.isNotEmpty() && !model.startsWith(manufacturer, ignoreCase = true) ->
                "$manufacturer $model"
            model.isNotEmpty() -> model
            else -> "Android Companion"
        }.take(64)
    }
}
