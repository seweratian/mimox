package io.github.seweratian.mimox.host

import com.google.zxing.BarcodeFormat
import com.google.zxing.qrcode.QRCodeWriter
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Test

class QrDecoderTest {
    private fun renderQr(text: String, size: Int = 256, inverted: Boolean = false): Pair<ByteArray, IntArray> {
        val matrix = QRCodeWriter().encode(text, BarcodeFormat.QR_CODE, size, size)
        val luma = ByteArray(size * size)
        val pixels = IntArray(size * size)
        val fg = if (inverted) 0xFF.toByte() else 0x00.toByte()
        val bg = if (inverted) 0x00.toByte() else 0xFF.toByte()
        val fgRgb = if (inverted) -1 else -16777216
        val bgRgb = if (inverted) -16777216 else -1
        for (y in 0 until size) {
            for (x in 0 until size) {
                val dark = matrix.get(x, y)
                luma[y * size + x] = if (dark) fg else bg
                pixels[y * size + x] = if (dark) fgRgb else bgRgb
            }
        }
        return luma to pixels
    }

    @Test
    fun decodesNormalAndInvertedQrFromLumaAndRgb() {
        val sample = "vless://uuid-1234@example.invalid:443?security=reality#JP-Node"
        val (luma, rgb) = renderQr(sample, inverted = false)
        assertEquals(sample, QrDecoder.decodeLuma(luma, 256, 256))
        assertEquals(sample, QrDecoder.decodeRgb(rgb, 256, 256))

        val (invLuma, invRgb) = renderQr(sample, inverted = true)
        assertEquals(sample, QrDecoder.decodeLuma(invLuma, 256, 256))
        assertEquals(sample, QrDecoder.decodeRgb(invRgb, 256, 256))

        assertNull(QrDecoder.decodeLuma(ByteArray(16), 4, 4))
        assertNull(QrDecoder.decodeRgb(IntArray(16), 4, 4))
    }
}
