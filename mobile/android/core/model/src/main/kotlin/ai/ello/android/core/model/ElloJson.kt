package ai.ello.android.core.model

import kotlinx.serialization.ExperimentalSerializationApi
import kotlinx.serialization.KSerializer
import kotlinx.serialization.descriptors.PrimitiveKind
import kotlinx.serialization.descriptors.PrimitiveSerialDescriptor
import kotlinx.serialization.descriptors.SerialDescriptor
import kotlinx.serialization.encoding.Decoder
import kotlinx.serialization.encoding.Encoder
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonNull
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.booleanOrNull
import kotlinx.serialization.json.contentOrNull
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
 * Generic forward-compatible serializer for wire-string enums that maps unrecognized server
 * values to [fallback] instead of throwing a serialization error.
 */
abstract class FallbackEnumSerializer<T : Enum<T>>(
    serialName: String,
    private val wireValueOf: (T) -> String,
    entries: List<T>,
    private val fallback: T,
) : KSerializer<T> {
    override val descriptor: SerialDescriptor =
        PrimitiveSerialDescriptor(serialName, PrimitiveKind.STRING)

    private val byWireValue: Map<String, T> = entries
        .filter { it != fallback }
        .associateBy(wireValueOf)

    override fun serialize(encoder: Encoder, value: T) {
        encoder.encodeString(wireValueOf(value))
    }

    override fun deserialize(decoder: Decoder): T {
        val raw = decoder.decodeString()
        return byWireValue[raw] ?: fallback
    }
}

/** Safely extracts a non-null string value from a [JsonPrimitive], returning `null` for objects, arrays, or JSON null. */
fun JsonElement?.asStringOrNull(): String? {
    val primitive = this as? JsonPrimitive ?: return null
    if (primitive is JsonNull) return null
    return primitive.contentOrNull
}

/** Safely extracts a [Boolean] from a [JsonPrimitive], returning `null` for non-boolean or non-primitive JSON values. */
fun JsonElement?.asBooleanOrNull(): Boolean? {
    val primitive = this as? JsonPrimitive ?: return null
    if (primitive is JsonNull) return null
    return primitive.booleanOrNull
}

/** Safely casts to [JsonObject], returning `null` for non-object JSON elements. */
fun JsonElement?.asJsonObjectOrNull(): JsonObject? = this as? JsonObject

/** Safely casts to [JsonArray], returning `null` for non-array JSON elements. */
fun JsonElement?.asJsonArrayOrNull(): JsonArray? = this as? JsonArray

/**
 * Formats any [JsonElement] (`JsonPrimitive`, `JsonObject`, `JsonArray`, or `JsonNull`) into
 * readable text without ever throwing on structured payloads.
 */
fun JsonElement?.toDisplayText(): String? {
    return when (this) {
        null, is JsonNull -> null
        is JsonPrimitive -> contentOrNull
        is JsonObject -> if (isEmpty()) {
            ""
        } else {
            ElloJson.encodeToString(JsonObject.serializer(), this)
        }
        is JsonArray -> if (isEmpty()) {
            ""
        } else {
            ElloJson.encodeToString(JsonArray.serializer(), this)
        }
    }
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
