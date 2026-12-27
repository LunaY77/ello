package ai.ello.android.ui.common

import android.content.Context
import android.graphics.Bitmap
import android.graphics.BitmapFactory
import android.net.Uri
import android.provider.OpenableColumns
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.graphics.asImageBitmap
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext
import java.io.ByteArrayOutputStream
import java.io.File
import java.io.InputStream
import kotlin.math.max
import kotlin.math.roundToInt

/** Bounded media payload loaded off the Main thread from Android `ContentResolver`. */
class BoundedUriImage(
    val filename: String,
    val contentType: String,
    val bytes: ByteArray,
)

/**
 * Shared off-Main-thread media I/O and two-pass `BitmapFactory.Options` (`inSampleSize`) bitmap
 * downsampling utilities preventing Main-thread stalls and high-megapixel OOMs.
 */
object ElloMediaSupport {
    /** Hard byte ceiling (25 MiB) when streaming media from `ContentResolver`. */
    const val MAX_MEDIA_READ_BYTES = 25 * 1024 * 1024
    private const val STREAM_CHUNK_BYTES = 16 * 1024

    /**
     * Computes the largest power-of-two `inSampleSize` keeping the decoded bitmap's longest edge
     * near or above [reqMaxDimensionPx] while dramatically lowering decode memory allocation.
     */
    fun calculateInSampleSize(
        srcWidth: Int,
        srcHeight: Int,
        reqMaxDimensionPx: Int,
    ): Int {
        if (srcWidth <= 0 || srcHeight <= 0 || reqMaxDimensionPx <= 0) return 1
        var inSampleSize = 1
        val maxSide = max(srcWidth, srcHeight)
        if (maxSide > reqMaxDimensionPx) {
            val halfMax = maxSide / 2
            while ((halfMax / inSampleSize) >= reqMaxDimensionPx) {
                inSampleSize *= 2
            }
        }
        return inSampleSize.coerceAtLeast(1)
    }

    /**
     * Streams up to [maxBytes] from [input], returning `null` if the stream exceeds [maxBytes]
     * or yields zero bytes so huge picker files cannot exhaust heap memory.
     */
    fun readStreamBounded(
        input: InputStream,
        maxBytes: Int = MAX_MEDIA_READ_BYTES,
    ): ByteArray? {
        if (maxBytes <= 0) return null
        val buffer = ByteArray(STREAM_CHUNK_BYTES)
        val out = ByteArrayOutputStream()
        var total = 0
        while (true) {
            val read = input.read(buffer)
            if (read <= 0) break
            total += read
            if (total > maxBytes) return null
            out.write(buffer, 0, read)
        }
        return out.toByteArray().takeIf { it.isNotEmpty() }
    }

    /** Loads metadata and bounded bytes from [uri] strictly on [Dispatchers.IO]. */
    suspend fun readBoundedUriImage(
        context: Context,
        uri: Uri,
        fallbackPrefix: String,
        maxBytes: Int = MAX_MEDIA_READ_BYTES,
    ): BoundedUriImage? = withContext(Dispatchers.IO) {
        runCatching {
            val mime = context.contentResolver.getType(uri)?.takeIf { it.isNotBlank() } ?: "image/jpeg"
            val ext = mime.substringAfter('/', "jpg").substringBefore(';')
            var displayName = "${fallbackPrefix}_${System.currentTimeMillis()}.$ext"
            context.contentResolver.query(uri, arrayOf(OpenableColumns.DISPLAY_NAME), null, null, null)
                ?.use { cursor ->
                    if (cursor.moveToFirst()) {
                        val idx = cursor.getColumnIndex(OpenableColumns.DISPLAY_NAME)
                        if (idx >= 0) {
                            cursor.getString(idx)?.takeIf { it.isNotBlank() }?.let { displayName = it }
                        }
                    }
                }
            val bytes = context.contentResolver.openInputStream(uri)?.use { stream ->
                readStreamBounded(stream, maxBytes = maxBytes)
            } ?: return@runCatching null
            BoundedUriImage(
                filename = displayName,
                contentType = mime,
                bytes = bytes,
            )
        }.getOrNull()
    }

    /** Persists a shareable cached file under `cacheDir/<subdir>/<safeFilename>` strictly on [Dispatchers.IO]. */
    suspend fun writeCacheShareFile(
        context: Context,
        subdir: String,
        safeFilename: String,
        bytes: ByteArray,
    ): File = withContext(Dispatchers.IO) {
        val dir = File(context.cacheDir, subdir).apply { mkdirs() }
        val target = File(dir, safeFilename)
        target.writeBytes(bytes)
        target
    }

    /**
     * Two-pass `BitmapFactory` decoder that first inspects dimensions (`inJustDecodeBounds`),
     * decodes with a power-of-two `inSampleSize`, scales down if still above [maxDimensionPx],
     * and recycles any intermediate bitmap immediately.
     */
    fun decodeDownsampledBitmap(
        bytes: ByteArray,
        maxDimensionPx: Int,
    ): Bitmap? {
        if (bytes.isEmpty() || maxDimensionPx <= 0) return null
        val boundsOpts = BitmapFactory.Options().apply { inJustDecodeBounds = true }
        BitmapFactory.decodeByteArray(bytes, 0, bytes.size, boundsOpts)
        if (boundsOpts.outWidth <= 0 || boundsOpts.outHeight <= 0) return null

        val decodeOpts = BitmapFactory.Options().apply {
            inSampleSize = calculateInSampleSize(
                srcWidth = boundsOpts.outWidth,
                srcHeight = boundsOpts.outHeight,
                reqMaxDimensionPx = maxDimensionPx,
            )
        }
        val decoded = runCatching {
            BitmapFactory.decodeByteArray(bytes, 0, bytes.size, decodeOpts)
        }.getOrNull() ?: return null

        val maxSide = max(decoded.width, decoded.height)
        if (maxSide <= maxDimensionPx) return decoded

        val ratio = maxDimensionPx.toFloat() / maxSide.toFloat()
        val targetW = (decoded.width * ratio).roundToInt().coerceAtLeast(1)
        val targetH = (decoded.height * ratio).roundToInt().coerceAtLeast(1)
        val scaled = runCatching {
            Bitmap.createScaledBitmap(decoded, targetW, targetH, true)
        }.getOrNull()
        if (scaled != null && scaled !== decoded) {
            decoded.recycle()
            return scaled
        }
        return decoded
    }
}

/**
 * Decodes an [ImageBitmap] off the Main thread via two-pass `inSampleSize` downsampling,
 * keeping Compose recomposition and scroll frames smooth even for high-megapixel images.
 */
@Composable
fun rememberDownsampledImageBitmap(
    cacheKey: Any?,
    maxDimensionPx: Int,
    bytesProvider: () -> ByteArray?,
): ImageBitmap? {
    var imageBitmap by remember(cacheKey, maxDimensionPx) {
        mutableStateOf<ImageBitmap?>(null)
    }
    LaunchedEffect(cacheKey, maxDimensionPx) {
        imageBitmap = withContext(Dispatchers.Default) {
            val raw = bytesProvider()
            if (raw == null || raw.isEmpty()) {
                null
            } else {
                ElloMediaSupport.decodeDownsampledBitmap(raw, maxDimensionPx)?.asImageBitmap()
            }
        }
    }
    return imageBitmap
}
