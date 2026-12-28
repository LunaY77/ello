package ai.ello.android.ui.common

import org.junit.Assert.assertArrayEquals
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Test
import java.io.ByteArrayInputStream

/** Unit tests for two-pass `inSampleSize` calculation and bounded media stream reading. */
class MediaAndBitmapSupportTest {

    @Test
    fun calculateInSampleSizeComputesPowerOfTwoForHighMegapixelImages() {
        assertEquals(1, ElloMediaSupport.calculateInSampleSize(0, 0, 1920))
        assertEquals(1, ElloMediaSupport.calculateInSampleSize(1200, 900, 1920))
        assertEquals(2, ElloMediaSupport.calculateInSampleSize(4000, 3000, 1920))
        assertEquals(16, ElloMediaSupport.calculateInSampleSize(4000, 3000, 224))
        assertEquals(32, ElloMediaSupport.calculateInSampleSize(4000, 3000, 96))
        assertEquals(4, ElloMediaSupport.calculateInSampleSize(8000, 6000, 1920))
    }

    @Test
    fun readStreamBoundedEnforcesHardByteCeilingAndRejectsEmptyOrOversizedStreams() {
        assertNull(ElloMediaSupport.readStreamBounded(ByteArrayInputStream(ByteArray(0)), maxBytes = 16))

        val exact = ByteArray(16) { it.toByte() }
        val ok = ElloMediaSupport.readStreamBounded(ByteArrayInputStream(exact), maxBytes = 16)
        assertArrayEquals(exact, ok)

        val oversized = ByteArray(17) { it.toByte() }
        assertNull(ElloMediaSupport.readStreamBounded(ByteArrayInputStream(oversized), maxBytes = 16))
    }
}
