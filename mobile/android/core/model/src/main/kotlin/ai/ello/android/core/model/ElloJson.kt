package ai.ello.android.core.model

import kotlinx.serialization.ExperimentalSerializationApi
import kotlinx.serialization.json.Json
import java.security.MessageDigest
import java.util.Base64

/**
 * Shared JSON serializer for Ello REST and SSE payloads.
 *
 * `ignoreUnknownKeys = true` keeps mobile builds forward-compatible when the control plane
 * appends additive fields; `explicitNulls = false` omits unset optional fields so strict
 * request decoders in `server/biz/handler/` accept every payload cleanly.
 */
@OptIn(ExperimentalSerializationApi::class)
val ElloJson: Json = Json {
    ignoreUnknownKeys = true
    explicitNulls = false
    encodeDefaults = true
    isLenient = false
}

/**
 * Strict unpadded Base64URL codec matching `server/pkg/pairing/pairing.go` anti-malleability rules.
 */
object Base64UrlCodec {
    private val allowedPattern = Regex("^[A-Za-z0-9_-]+$")
    private val encoder = Base64.getUrlEncoder().withoutPadding()
    private val decoder = Base64.getUrlDecoder()

    /** Encodes [bytes] to an ASCII unpadded Base64URL string. */
    fun encodeNoPad(bytes: ByteArray): String = encoder.encodeToString(bytes)

    /**
     * Decodes an unpadded Base64URL [value].
     *
     * Returns `null` when [value] contains non-Base64URL characters, invalid length,
     * or non-canonical trailing bits (malleable encoding).
     */
    fun decodeNoPad(value: String): ByteArray? {
        if (value.isEmpty() || !allowedPattern.matches(value)) return null
        if (value.length % 4 == 1) return null
        val decoded = try {
            decoder.decode(value)
        } catch (_: IllegalArgumentException) {
            return null
        }
        // Re-encode check rejects non-canonical trailing padding bits.
        if (encodeNoPad(decoded) != value) return null
        return decoded
    }
}

/** Computes lowercase hex SHA-256 of UTF-8 [input]. */
fun sha256Hex(input: String): String {
    val digest = MessageDigest.getInstance("SHA-256").digest(input.toByteArray(Charsets.UTF_8))
    return digest.joinToString(separator = "") { byte -> "%02x".format(byte.toInt() and 0xFF) }
}

/** Computes SHA-256 digest bytes of [input]. */
fun sha256Bytes(input: ByteArray): ByteArray =
    MessageDigest.getInstance("SHA-256").digest(input)
