package ai.ello.android.core.model

import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import java.net.Inet4Address
import java.net.Inet6Address
import java.net.InetAddress
import java.net.URI
import java.net.URLDecoder
import java.security.SecureRandom
import java.util.Locale

/** Device authorization role issued by `ello-server` (`DeviceRole` in OpenAPI), with unknown fallback. */
@Serializable(with = DeviceRoleSerializer::class)
enum class DeviceRole(val wireValue: String) {
    UI_CLIENT("ui_client"),
    EXECUTION_NODE("execution_node"),
    UNKNOWN("unknown"),
    ;

    companion object {
        fun knownEntries(): List<DeviceRole> = entries.filter { it != UNKNOWN }
    }
}

object DeviceRoleSerializer : FallbackEnumSerializer<DeviceRole>(
    serialName = "ai.ello.android.core.model.DeviceRole",
    wireValueOf = { it.wireValue },
    entries = DeviceRole.entries,
    fallback = DeviceRole.UNKNOWN,
)

/** Device operating system platform (`DevicePlatform` in OpenAPI), with unknown fallback. */
@Serializable(with = DevicePlatformSerializer::class)
enum class DevicePlatform(val wireValue: String) {
    MACOS("macos"),
    WINDOWS("windows"),
    LINUX("linux"),
    ANDROID("android"),
    WEB("web"),
    UNKNOWN("unknown"),
    ;

    companion object {
        fun knownEntries(): List<DevicePlatform> = entries.filter { it != UNKNOWN }
    }
}

object DevicePlatformSerializer : FallbackEnumSerializer<DevicePlatform>(
    serialName = "ai.ello.android.core.model.DevicePlatform",
    wireValueOf = { it.wireValue },
    entries = DevicePlatform.entries,
    fallback = DevicePlatform.UNKNOWN,
)

/** Transport hint encoded in `ello://pair` QR codes (`m` query param), with unknown fallback. */
@Serializable(with = PairingTransportHintSerializer::class)
enum class PairingTransportHint(val wireValue: String) {
    DIRECT("direct"),
    RELAY("relay"),
    UNKNOWN("unknown"),
    ;

    companion object {
        fun knownEntries(): List<PairingTransportHint> = entries.filter { it != UNKNOWN }
    }
}

object PairingTransportHintSerializer : FallbackEnumSerializer<PairingTransportHint>(
    serialName = "ai.ello.android.core.model.PairingTransportHint",
    wireValueOf = { it.wireValue },
    entries = PairingTransportHint.entries,
    fallback = PairingTransportHint.UNKNOWN,
)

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
    /**
     * Full 11-character case-preserving Ed25519 public-key fingerprint grouped as
     * `XXXX · XXXX · XXX` (e.g. `K7mP · 9xQ2 · R4v`) for identity verification screens.
     */
    val groupedFingerprintDisplay: String
        get() = formatEd25519FingerprintGroups(fingerprint)

    /** Short fingerprint display alias (`XXXX · XXXX · XXX`). */
    val shortFingerprintDisplay: String
        get() = groupedFingerprintDisplay
}

/** Formats an 11-char Base64URL Ed25519 fingerprint into `XXXX · XXXX · XXX` groups. */
fun formatEd25519FingerprintGroups(fingerprint: String): String {
    val clean = fingerprint.trim()
    return when {
        clean.length >= 11 -> "${clean.substring(0, 4)} · ${clean.substring(4, 8)} · ${clean.substring(8, 11)}"
        clean.length >= 8 -> "${clean.substring(0, 4)} · ${clean.substring(4, 8)}"
        else -> clean
    }
}

/** Typed failure reasons when validating a pairing URI before calling `/v1/pairing/exchange`. */
sealed class PairingUriException(message: String) : IllegalArgumentException(message) {
    class InvalidSchemeOrHost : PairingUriException("无效配对链接：必须以 ello://pair 开头")
    class DuplicateQueryParameter(param: String) :
        PairingUriException("配对链接包含重复参数：$param")
    class UnsupportedVersion(version: String) :
        PairingUriException("不支持的配对协议版本：$version")
    class InvalidEndpoint : PairingUriException("配对链接中的主机地址无效")
    class LoopbackEndpointNotReachable(val endpoint: String) :
        PairingUriException("当前二维码指向桌面本机地址，手机无法直连。请在桌面端切换局域网或 Tailscale 地址后重新生成。")
    class CleartextPublicEndpointNotAllowed(host: String) :
        PairingUriException("禁止通过公网明文 HTTP 连接主机（$host），请使用 HTTPS 或 Tailscale/局域网地址")
    class InvalidCode : PairingUriException("配对码格式无效")
    class InvalidFingerprint : PairingUriException("主机公钥指纹格式无效")
    class ExecutionNodeRoleNotSupported :
        PairingUriException("这是执行节点配对码，请在桌面端生成客户端配对码")
    class InvalidRole(role: String) : PairingUriException("不支持的配对角色：$role")
    class InvalidExpiration : PairingUriException("配对链接缺少有效过期时间")
    class Expired : PairingUriException("该配对码已过期，请在桌面端重新生成")
    class InvalidTransportMode(mode: String) : PairingUriException("不支持的传输模式：$mode")
}

/**
 * Enforces URL structural integrity and cleartext transport boundaries for `ello-server` endpoints,
 * matching `server/pkg/pairing/uri.go`.
 *
 * Rules:
 * - Only `http` and `https` schemes are allowed; userinfo, query, fragment, and non-root paths
 *   are rejected to block URL/query smuggling before appending `/v1/...` routes.
 * - `https://` is permitted for any valid host.
 * - `http://` (cleartext) is permitted ONLY for Loopback (`127.0.0.0/8`, `::1`, `localhost`,
 *   `*.localhost`), RFC1918 private networks (`10.0.0.0/8`, `172.16.0.0/12`, `192.168.0.0/16`),
 *   Link-Local (`169.254.0.0/16`, `fe80::/10`), IPv6 ULA (`fc00::/7`, including Tailscale
 *   `fd7a:115c:a1e0::/48`), Tailscale CGNAT (`100.64.0.0/10`), `*.ts.net`, and `*.local`.
 * - Public IPv4/IPv6 addresses and public hostnames MUST use `https://`.
 */
object EndpointSecurityValidator {
    private val ipv4StrictPattern = Regex("^(\\d{1,3})\\.(\\d{1,3})\\.(\\d{1,3})\\.(\\d{1,3})$")
    private val ipv6SyntaxPattern = Regex("^[0-9A-Fa-f:.]+$")
    private val numericObfuscatedHostPattern = Regex("^(0x[0-9a-fA-F]+|\\d+)$")

    /**
     * Validates and normalizes [rawEndpoint] (stripping any trailing `/`), throwing
     * [PairingUriException.InvalidEndpoint] or [PairingUriException.CleartextPublicEndpointNotAllowed]
     * if any structural or transport security rule is violated.
     */
    fun validateAndNormalize(rawEndpoint: String): String {
        val trimmed = rawEndpoint.trim()
        if (trimmed.isEmpty() || trimmed.any { it.isWhitespace() || it.isISOControl() }) {
            throw PairingUriException.InvalidEndpoint()
        }

        val uri = try {
            URI(trimmed)
        } catch (_: Exception) {
            throw PairingUriException.InvalidEndpoint()
        }

        val scheme = uri.scheme?.lowercase(Locale.ROOT) ?: throw PairingUriException.InvalidEndpoint()
        if (scheme != "http" && scheme != "https") {
            throw PairingUriException.InvalidEndpoint()
        }
        if (uri.rawUserInfo != null || uri.rawQuery != null || uri.rawFragment != null) {
            throw PairingUriException.InvalidEndpoint()
        }
        val rawPath = uri.rawPath.orEmpty()
        if (rawPath.isNotEmpty() && rawPath != "/") {
            throw PairingUriException.InvalidEndpoint()
        }

        val host = uri.host?.takeIf { it.isNotBlank() } ?: throw PairingUriException.InvalidEndpoint()
        val port = uri.port
        if (port != -1 && port !in 1..65535) {
            throw PairingUriException.InvalidEndpoint()
        }

        if (scheme == "http" && !isCleartextAllowedHost(host)) {
            throw PairingUriException.CleartextPublicEndpointNotAllowed(host)
        }

        val normalizedHost = host.lowercase(Locale.ROOT)
        val authority = if (port != -1) "$normalizedHost:$port" else normalizedHost
        return "$scheme://$authority"
    }

    /**
     * Returns `true` when [rawEndpoint] resolves to a loopback interface (`127.0.0.0/8`,
     * `localhost`, `*.localhost`, or `::1`), which a mobile phone cannot reach over Wi-Fi/Tailscale.
     */
    fun isLoopbackEndpoint(rawEndpoint: String): Boolean {
        val uri = runCatching { URI(rawEndpoint.trim()) }.getOrNull() ?: return false
        val host = uri.host ?: return false
        return isLoopbackHost(host)
    }

    /** Returns `true` when [rawHost] is a loopback hostname or IPv4/IPv6 loopback literal. */
    fun isLoopbackHost(rawHost: String): Boolean {
        val host = rawHost
            .trim()
            .removePrefix("[")
            .removeSuffix("]")
            .trimEnd('.')
            .lowercase(Locale.ROOT)
        if (host.isEmpty() || numericObfuscatedHostPattern.matches(host)) return false
        if (host == "localhost" || (host.endsWith(".localhost") && !host.startsWith('.') && !host.contains(".."))) {
            return true
        }
        val ipv4Match = ipv4StrictPattern.matchEntire(host)
        if (ipv4Match != null) {
            val octets = ipv4Match.groupValues.drop(1).map { part ->
                if (part.length > 1 && part.startsWith('0')) return false
                val num = part.toIntOrNull() ?: return false
                if (num !in 0..255) return false
                num
            }
            return octets[0] == 127
        }
        if (host.contains(':') && ipv6SyntaxPattern.matches(host)) {
            val address = runCatching { InetAddress.getByName(host) }.getOrNull() ?: return false
            return address.isLoopbackAddress
        }
        return false
    }

    /** Returns `true` iff [rawHost] is a loopback, private LAN, link-local, ULA, or Tailscale host. */
    fun isCleartextAllowedHost(rawHost: String): Boolean {
        val host = rawHost
            .trim()
            .removePrefix("[")
            .removeSuffix("]")
            .trimEnd('.')
            .lowercase(Locale.ROOT)
        if (host.isEmpty()) return false

        // Reject decimal-integer / hex IP obfuscations (e.g. 2130706433 or 0x7f000001).
        if (numericObfuscatedHostPattern.matches(host)) return false

        if (host == "localhost" || host.endsWith(".localhost")) {
            return !host.startsWith('.') && !host.contains("..")
        }
        if (host.endsWith(".ts.net") && host.length > ".ts.net".length) {
            return !host.startsWith('.') && !host.contains("..")
        }
        if (host.endsWith(".local") && host.length > ".local".length) {
            return !host.startsWith('.') && !host.contains("..")
        }

        // Strict IPv4 literal check (reject octal leading-zero forms like 0177.0.0.1).
        val ipv4Match = ipv4StrictPattern.matchEntire(host)
        if (ipv4Match != null) {
            val octets = ipv4Match.groupValues.drop(1).map { part ->
                if (part.length > 1 && part.startsWith('0')) return false
                val num = part.toIntOrNull() ?: return false
                if (num !in 0..255) return false
                num
            }
            return isCleartextAllowedIpv4(octets[0], octets[1])
        }

        // Strict IPv6 literal check (syntax-validated before InetAddress.getByName to avoid DNS).
        if (host.contains(':') && ipv6SyntaxPattern.matches(host)) {
            val address = runCatching { InetAddress.getByName(host) }.getOrNull() ?: return false
            return when (address) {
                is Inet4Address -> {
                    val b = address.address
                    isCleartextAllowedIpv4(b[0].toInt() and 0xFF, b[1].toInt() and 0xFF)
                }
                is Inet6Address -> {
                    val b = address.address
                    val firstByte = b[0].toInt() and 0xFF
                    val isUla = (firstByte and 0xFE) == 0xFC // fc00::/7 (includes Tailscale fd7a:115c:a1e0::/48)
                    address.isLoopbackAddress || address.isLinkLocalAddress || isUla
                }
                else -> false
            }
        }

        return false
    }

    private fun isCleartextAllowedIpv4(b0: Int, b1: Int): Boolean {
        return when {
            b0 == 127 -> true // Loopback 127.0.0.0/8
            b0 == 10 -> true // RFC1918 10.0.0.0/8
            b0 == 172 && b1 in 16..31 -> true // RFC1918 172.16.0.0/12
            b0 == 192 && b1 == 168 -> true // RFC1918 192.168.0.0/16
            b0 == 169 && b1 == 254 -> true // Link-Local 169.254.0.0/16
            b0 == 100 && b1 in 64..127 -> true // Tailscale / CGNAT 100.64.0.0/10
            else -> false
        }
    }
}

/**
 * Strict parser for `ello://pair?v=1&e=<b64url>&c=<code>&fp=<fp>&r=u&x=<ts>[&m=r]`,
 * matching `server/pkg/pairing/uri.go` protocol invariants locally before any network exchange:
 * - scheme == `ello`, host == `pair`, path in `""` / `"/"`
 * - `v == "1"`
 * - `r == "u"` (`r == "n"` returns a dedicated user-facing error)
 * - `c` is a strict 128-bit (22-char) unpadded Base64URL token
 * - `fp` is a strict 64-bit (11-char) unpadded Base64URL fingerprint
 * - `x` is a positive Unix timestamp in seconds strictly greater than [nowEpochSeconds]
 * - Loopback endpoints (`127.0.0.1` / `localhost` / `::1`) are intercepted locally with
 *   [PairingUriException.LoopbackEndpointNotReachable] unless [allowLoopback] is explicitly set.
 */
object PairingUriParser {
    private val codePattern = Regex("^[A-Za-z0-9_-]{22}$")
    private val fingerprintPattern = Regex("^[A-Za-z0-9_-]{11}$")
    private val digitsPattern = Regex("^\\d+$")

    /**
     * Parses and validates [rawUri] against [nowEpochSeconds].
     *
     * When [allowLoopback] is `false` (default for mobile QR scanning), `127.0.0.1` / `localhost` /
     * `::1` QR codes immediately fail with [PairingUriException.LoopbackEndpointNotReachable] so the
     * scanner surfaces clear LAN/Tailscale switching guidance without issuing a network request.
     */
    fun parse(
        rawUri: String,
        nowEpochSeconds: Long = System.currentTimeMillis() / 1000L,
        requireUiClient: Boolean = true,
        allowLoopback: Boolean = false,
    ): Result<ParsedPairingUri> = runCatching {
        val trimmed = rawUri.trim()
        val uri = try {
            URI(trimmed)
        } catch (_: Exception) {
            throw PairingUriException.InvalidSchemeOrHost()
        }

        if (
            uri.scheme != "ello" ||
            uri.rawAuthority != "pair" ||
            uri.host != "pair" ||
            uri.rawUserInfo != null ||
            uri.port != -1 ||
            uri.rawFragment != null ||
            (uri.rawPath != "" && uri.rawPath != "/")
        ) {
            throw PairingUriException.InvalidSchemeOrHost()
        }

        val params = parseQueryParamsStrict(uri.rawQuery.orEmpty())

        val version = params["v"].orEmpty()
        if (version != "1") {
            throw PairingUriException.UnsupportedVersion(version)
        }

        val rawEndpointBytes = Base64UrlCodec.decodeNoPad(params["e"].orEmpty())
            ?: throw PairingUriException.InvalidEndpoint()
        val rawEndpoint = rawEndpointBytes.toString(Charsets.UTF_8)
        val endpoint = EndpointSecurityValidator.validateAndNormalize(rawEndpoint)
        if (!allowLoopback && EndpointSecurityValidator.isLoopbackEndpoint(endpoint)) {
            throw PairingUriException.LoopbackEndpointNotReachable(endpoint)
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

    private fun parseQueryParamsStrict(rawQuery: String): Map<String, String> {
        if (rawQuery.isEmpty()) return emptyMap()
        val result = LinkedHashMap<String, String>()
        for (pair in rawQuery.split('&')) {
            if (pair.isEmpty()) continue
            val idx = pair.indexOf('=')
            val key = if (idx >= 0) pair.substring(0, idx) else pair
            val value = if (idx >= 0) pair.substring(idx + 1) else ""
            val decodedKey = try {
                URLDecoder.decode(key, Charsets.UTF_8.name())
            } catch (_: Exception) {
                throw PairingUriException.InvalidSchemeOrHost()
            }
            val decodedValue = try {
                URLDecoder.decode(value, Charsets.UTF_8.name())
            } catch (_: Exception) {
                throw PairingUriException.InvalidSchemeOrHost()
            }
            if (result.containsKey(decodedKey)) {
                throw PairingUriException.DuplicateQueryParameter(decodedKey)
            }
            result[decodedKey] = decodedValue
        }
        return result
    }
}

/** Generates cryptographically secure 128-bit unpadded Base64URL challenges (22 chars). */
object PairingChallengeGenerator {
    private val secureRandom = SecureRandom()

    /** Returns a fresh 128-bit random challenge accepted by `server/pkg/pairing.IsValidChallenge`. */
    fun generate(): String {
        val bytes = ByteArray(16)
        secureRandom.nextBytes(bytes)
        return Base64UrlCodec.encodeNoPad(bytes)
    }
}

/**
 * Cryptographic contract helpers matching `server/pkg/pairing/pairing.go` byte-for-byte.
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

    /** Builds the exact UTF-8 byte message signed by `ello-server` during `/v1/pairing/exchange`. */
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

    /**
     * Validates that the server-issued credentials match the expected client role (`ui_client`)
     * and carry a non-empty `ello_dev_` device token before persisting anything locally.
     */
    fun validateIssuedCredentials(
        response: PairingExchangeResponse,
        expectedRole: DeviceRole = DeviceRole.UI_CLIENT,
    ): Boolean {
        if (response.role != DeviceRole.UI_CLIENT || response.role != expectedRole) return false
        if (!response.deviceToken.startsWith("ello_dev_")) return false
        if (response.deviceToken.length <= "ello_dev_".length) return false
        return true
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

/** `PATCH /v1/devices/{device_id}` rename payload (`RenameDeviceRequest` in OpenAPI). */
@Serializable
data class RenameDeviceRequest(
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
