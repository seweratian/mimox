package io.github.seweratian.mimox.host

import com.google.zxing.BarcodeFormat
import com.google.zxing.BinaryBitmap
import com.google.zxing.DecodeHintType
import com.google.zxing.LuminanceSource
import com.google.zxing.PlanarYUVLuminanceSource
import com.google.zxing.RGBLuminanceSource
import com.google.zxing.common.GlobalHistogramBinarizer
import com.google.zxing.common.HybridBinarizer
import com.google.zxing.qrcode.QRCodeReader
import java.util.EnumMap

/** Pure-JVM QR code decoder supporting both normal and dark-mode inverted QR codes. */
internal object QrDecoder {
    private val hints: Map<DecodeHintType, Any> = EnumMap<DecodeHintType, Any>(DecodeHintType::class.java).apply {
        put(DecodeHintType.POSSIBLE_FORMATS, listOf(BarcodeFormat.QR_CODE))
        put(DecodeHintType.TRY_HARDER, true)
        put(DecodeHintType.ALSO_INVERTED, true)
        put(DecodeHintType.CHARACTER_SET, "UTF-8")
    }

    /** Decodes a QR code from a tightly packed YUV luma plane ([width] * [height] bytes). */
    fun decodeLuma(luma: ByteArray, width: Int, height: Int): String? {
        if (width <= 0 || height <= 0 || luma.size < width * height) return null
        val source = PlanarYUVLuminanceSource(
            luma, width, height, 0, 0, width, height, false,
        )
        return decodeSource(source)
    }

    /** Decodes a QR code from an ARGB_8888 pixel array ([width] * [height] ints). */
    fun decodeRgb(pixels: IntArray, width: Int, height: Int): String? {
        if (width <= 0 || height <= 0 || pixels.size < width * height) return null
        val source = RGBLuminanceSource(width, height, pixels)
        return decodeSource(source)
    }

    private fun decodeSource(source: LuminanceSource): String? {
        val reader = QRCodeReader()
        for (candidate in listOf(source, source.invert())) {
            for (bitmap in listOf(
                BinaryBitmap(HybridBinarizer(candidate)),
                BinaryBitmap(GlobalHistogramBinarizer(candidate)),
            )) {
                val text = runCatching { reader.decode(bitmap, hints)?.text?.trim() }.getOrNull()
                reader.reset()
                if (!text.isNullOrEmpty()) return text
            }
        }
        return null
    }
}
