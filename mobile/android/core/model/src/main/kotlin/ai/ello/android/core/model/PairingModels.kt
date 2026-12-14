package ai.ello.android.core.model

import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import java.net.URI
import java.net.URLDecoder
import java.security.SecureRandom

/** Device authorization role issued by Ello brain (`DeviceRole` in OpenAPI). */
@Serializable
enum class DeviceRole {
    @SerialName("ui_client")
    UI_CLIENT,

    @SerialName("execution_node")
    EXECUTION_NODE,
}

/** Device operating system platform (`DevicePlatform` in OpenAPI). */
@Serializable
enum class DevicePlatform {
    @SerialName("macos")
    MACOS,

    @SerialName("windows")
    WINDOWS,

    @SerialName("linux")
    LINUX,

    @SerialName("android")
    ANDROID,

    @SerialName("web")
    WEB,
}

/** Transport hint encoded in `ello://pair` QR codes (`m` query param). */
@Serializable
enum class PairingTransportHint {
    @SerialName("direct")
    DIRECT,

    @SerialName("relay")
    RELAY,
}

/** Validated fields parsed from an `ello://pair?v=1&...` QR URI. */
data class ParsedPairingUri(
    val version: String,
    val endpoint: String,
    val code: String,
    val fingerprint: String,
    val role: DeviceRole,
    val expiresUnix: Long,
    val transportHint: PairingTransportHint,
) {
    /** Formatted 8-char human-readable short fingerprint for confirmation UI (`XXXX · XXXX`). */
    val shortFingerprintDisplay: String
        get() {
            val upper = fingerprint.uppercase()
            return if (upper.length >= 8) {
                "${upper.substring(0, 4)} · ${upper.substring(4, 8)}"
            } else {
                upper
            }
        }
}

/** Typed failure reasons when validating a pairing URI before calling `/v1/pairing/exchange`. */
sealed class PairingUriException(message: String) : IllegalArgumentException(message) {
    class InvalidSchemeOrHost : PairingUriException("无效配对链接：必须以 ello://pair 开头")
    class UnsupportedVersion(version: String) :
        PairingUriException("不支持的配对协议版本：$version")
    class InvalidEndpoint : PairingUriException("配对链接中的主脑地址无效")
    class InvalidCode : PairingUriException("配对码格式无效")
    class InvalidFingerprint : PairingUriException("主脑公钥指纹格式无效")
    class ExecutionNodeRoleNotSupported :
        PairingUriException("这是执行节点配对码，请在主脑生成客户端配对码")
    class InvalidRole(role: String) : PairingUriException("不支持的配对角色：$role")
    class InvalidExpiration : PairingUriException("配对链接缺少有效过期时间")
    class Expired : PairingUriException("该配对码已过期，请在主脑重新生成")
    class InvalidTransportMode(mode: String) : PairingUriException("不支持的传输模式：$mode")
}

/**
 * Strict parser for `ello://pair?v=1&e=<b64url>&c=<code>&fp=<fp>&r=u&x=<ts>[&m=r]`.
 *
 * Enforces RFC-3A §3.2 rules locally before any network exchange:
 * - scheme == `ello`, host == `pair`, path in `""` / `"/"`
 * - `v == "1"`
 * - `r == "u"` (`r == "n"` returns a dedicated user-facing error)
 * - `c` is a strict 128-bit (22-char) unpadded Base64URL token
 * - `fp` is a strict 64-bit (11-char) unpadded Base64URL fingerprint
 * - `x` is a positive Unix timestamp in seconds strictly greater than [nowEpochSeconds]
 */
object PairingUriParser {
    private val codePattern = Regex("^[A-Za-z0-9_-]{22}$")
    private val fingerprintPattern = Regex("^[A-Za-z0-9_-]{11}$")
    private val digitsPattern = Regex("^\\d+$")

    /**
     * Parses and validates [rawUri] against [nowEpochSeconds].
     *
     * When [requireUiClient] is `true` (default for the Android companion app),
     * execution node codes (`r=n`) are rejected with [PairingUriException.ExecutionNodeRoleNotSupported].
     */
    fun parse(
        rawUri: String,
        nowEpochSeconds: Long = System.currentTimeMillis() / 1000L,
        requireUiClient: Boolean = true,
    ): Result<ParsedPairingUri> = runCatching {
        val trimmed = rawUri.trim()
        val uri = try {
            URI(trimmed)
        } catch (_: Exception) {
            throw PairingUriException.InvalidSchemeOrHost()
        }

        if (uri.scheme != "ello" || uri.host != "pair" || (uri.path != "" && uri.path != "/")) {
            throw PairingUriException.InvalidSchemeOrHost()
        }

        val params = parseQueryParams(uri.rawQuery.orEmpty())

        val version = params["v"].orEmpty()
        if (version != "1") {
            throw PairingUriException.UnsupportedVersion(version)
        }

        val rawEndpointBytes = Base64UrlCodec.decodeNoPad(params["e"].orEmpty())
            ?: throw PairingUriException.InvalidEndpoint()
        val endpoint = rawEndpointBytes.toString(Charsets.UTF_8).trim().trimEnd('/')
        if (endpoint.isEmpty() || (!endpoint.startsWith("http://") && !endpoint.startsWith("https://"))) {
            throw PairingUriException.InvalidEndpoint()
        }

        val code = params["c"].orEmpty()
        val decodedCode = if (codePattern.matches(code)) Base64UrlCodec.decodeNoPad(code) else null
        if (decodedCode == null || decodedCode.size != 16) {
            throw PairingUriException.InvalidCode()
        }

        val fingerprint = params["fp"].orEmpty()
        val decodedFp = if (fingerprintPattern.matches(fingerprint)) Base64UrlCodec.decodeNoPad(fingerprint) else null
        if (decodedFp == null || decodedFp.size != 8) {
            throw PairingUriException.InvalidFingerprint()
        }

        val roleShort = params["r"].orEmpty()
        val role = when (roleShort) {
            "u" -> DeviceRole.UI_CLIENT
            "n" -> {
                if (requireUiClient) {
                    throw PairingUriException.ExecutionNodeRoleNotSupported()
                }
                DeviceRole.EXECUTION_NODE
            }
            else -> throw PairingUriException.InvalidRole(roleShort)
        }

        val rawExp = params["x"].orEmpty()
        if (!digitsPattern.matches(rawExp)) {
            throw PairingUriException.InvalidExpiration()
        }
        val expiresUnix = rawExp.toLongOrNull() ?: throw PairingUriException.InvalidExpiration()
        if (expiresUnix <= nowEpochSeconds) {
            throw PairingUriException.Expired()
        }

        val transportHint = when (val mode = params["m"]) {
            null, "d" -> PairingTransportHint.DIRECT
            "r" -> PairingTransportHint.RELAY
            else -> throw PairingUriException.InvalidTransportMode(mode)
        }

        ParsedPairingUri(
            version = version,
            endpoint = endpoint,
            code = code,
            fingerprint = fingerprint,
            role = role,
            expiresUnix = expiresUnix,
            transportHint = transportHint,
        )
    }

    private fun parseQueryParams(rawQuery: String): Map<String, String> {
        if (rawQuery.isEmpty()) return emptyMap()
        val result = LinkedHashMap<String, String>()
        for (pair in rawQuery.split('&')) {
            if (pair.isEmpty()) continue
            val idx = pair.indexOf('=')
            val key = if (idx >= 0) pair.substring(0, idx) else pair
            val value = if (idx >= 0) pair.substring(idx + 1) else ""
            val decodedKey = URLDecoder.decode(key, Charsets.UTF_8.name())
            val decodedValue = URLDecoder.decode(value, Charsets.UTF_8.name())
            result[decodedKey] = decodedValue
        }
        return result
    }
}

/** Generates cryptographically secure 128-bit unpadded Base64URL challenges (22 chars). */
object PairingChallengeGenerator {
    private val secureRandom = SecureRandom()

    /** Returns a fresh 128-bit random challenge accepted by Ello's `is_valid_challenge`. */
    fun generate(): String {
        val bytes = ByteArray(16)
        secureRandom.nextBytes(bytes)
        return Base64UrlCodec.encodeNoPad(bytes)
    }
}

/**
 * Cryptographic contract helpers matching Ello `identity.py` & `principal.py` 1:1.
 *
 * Verifies both:
 * 1. `SHA-256(raw_32byte_server_public_key)[0..7]` encoded as unpadded Base64URL equals QR `fp`
 * 2. Ed25519 signature over `pairing_exchange_v1|<challenge>|<server_id>|<device_id>|<sha256_hex(code)>`
 */
object PairingExchangeCrypto {
    private const val SIGN_PREFIX = "pairing_exchange_v1"

    /** Computes the 11-char unpadded Base64URL fingerprint of a 32-byte raw Ed25519 public key. */
    fun computePublicKeyFingerprint(rawPublicKey: ByteArray): String {
        require(rawPublicKey.size == 32) { "Ed25519 raw public key must be exactly 32 bytes" }
        val prefix = sha256Bytes(rawPublicKey).copyOfRange(0, 8)
        return Base64UrlCodec.encodeNoPad(prefix)
    }

    /** Builds the exact UTF-8 byte message signed by the Ello brain during `/v1/pairing/exchange`. */
    fun buildExchangeMessage(
        challenge: String,
        serverId: String,
        deviceId: String,
        code: String,
    ): ByteArray {
        val codeSha256Hex = sha256Hex(code)
        return "$SIGN_PREFIX|$challenge|$serverId|$deviceId|$codeSha256Hex".toByteArray(Charsets.UTF_8)
    }

    /**
     * Verifies a [PairingExchangeResponse] against the QR [expectedFingerprint], local [challenge],
     * and one-time [code] using the injected Ed25519 [verifySignature] primitive (backed by Tink).
     */
    fun verifyExchangeResponse(
        response: PairingExchangeResponse,
        expectedFingerprint: String,
        challenge: String,
        code: String,
        verifySignature: (rawPublicKey: ByteArray, signature: ByteArray, message: ByteArray) -> Boolean,
    ): Boolean {
        val rawPublicKey = Base64UrlCodec.decodeNoPad(response.serverPublicKey) ?: return false
        val rawSignature = Base64UrlCodec.decodeNoPad(response.challengeSignature) ?: return false
        if (rawPublicKey.size != 32 || rawSignature.size != 64) return false

        val computedFingerprint = computePublicKeyFingerprint(rawPublicKey)
        if (computedFingerprint != expectedFingerprint) return false
        if (response.serverFingerprint != expectedFingerprint) return false

        val message = buildExchangeMessage(
            challenge = challenge,
            serverId = response.serverId,
            deviceId = response.deviceId,
            code = code,
        )
        return verifySignature(rawPublicKey, rawSignature, message)
    }
}

/** `POST /v1/pairing/exchange` request payload. */
@Serializable
data class PairingExchangeRequest(
    val code: String,
    val challenge: String,
    @SerialName("device_name") val deviceName: String,
    val platform: DevicePlatform = DevicePlatform.ANDROID,
    @SerialName("host_id") val hostId: String? = null,
    @SerialName("public_key") val publicKey: String? = null,
)

/** `POST /v1/pairing/exchange` response payload with Ed25519 server proof. */
@Serializable
data class PairingExchangeResponse(
    @SerialName("device_id") val deviceId: String,
    @SerialName("device_token") val deviceToken: String,
    val role: DeviceRole,
    val scopes: List<String> = emptyList(),
    @SerialName("server_id") val serverId: String,
    @SerialName("server_name") val serverName: String,
    @SerialName("server_public_key") val serverPublicKey: String,
    @SerialName("server_fingerprint") val serverFingerprint: String,
    @SerialName("challenge_signature") val challengeSignature: String,
)

/** `GET /v1/devices` device record (never contains raw tokens). */
@Serializable
data class DeviceView(
    val id: String,
    val name: String,
    val role: DeviceRole,
    val scopes: List<String> = emptyList(),
    @SerialName("token_prefix") val tokenPrefix: String,
    val platform: DevicePlatform,
    @SerialName("public_key") val publicKey: String? = null,
    @SerialName("host_id") val hostId: String? = null,
    val online: Boolean = false,
    val capabilities: List<String> = emptyList(),
    @SerialName("created_at") val createdAt: String,
    @SerialName("last_seen_at") val lastSeenAt: String? = null,
    @SerialName("revoked_at") val revokedAt: String? = null,
    @SerialName("last_ip") val lastIp: String? = null,
)

/** `GET /v1/devices` response envelope. */
@Serializable
data class DeviceListResponse(
    val items: List<DeviceView> = emptyList(),
)

/** `PATCH /v1/devices/{device_id}` rename payload. */
@Serializable
data class DevicePatchRequest(
    val name: String,
)

/** Non-secret host profile metadata stored locally for multi-host switching. */
@Serializable
data class HostProfile(
    val id: String,
    val serverId: String,
    val serverName: String,
    val endpoint: String,
    val serverFingerprint: String,
    val deviceId: String,
    val tokenPrefix: String,
    val transportHint: PairingTransportHint = PairingTransportHint.DIRECT,
    val addedAtEpochMs: Long,
)

/** Sensitive host credentials stored exclusively inside Tink AEAD + Android Keystore encrypted DataStore. */
@Serializable
data class HostCredentials(
    val hostProfileId: String,
    val deviceId: String,
    val deviceToken: String,
    val serverPublicKey: String,
    val serverFingerprint: String,
)
