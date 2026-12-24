package io.github.seweratian.mimox.host

import android.content.ContentResolver
import android.content.Intent
import android.graphics.Bitmap
import android.graphics.BitmapFactory
import android.net.Uri
import android.provider.OpenableColumns
import java.io.ByteArrayOutputStream

/**
 * Extracts user-shared text, single/multiple files, "Open With" config files,
 * and shared QR code images into a uniform MethodChannel payload for Flutter.
 */
internal object IncomingShare {
    const val MAX_FILES = 256
    const val MAX_TOTAL_BYTES = 16 * 1024 * 1024
    const val MAX_QR_DIMENSION = 1600

    private val imageExtensions = setOf("png", "jpg", "jpeg", "webp", "bmp", "gif")

    internal fun isImageHint(mime: String?, fileName: String?): Boolean {
        if (mime != null && mime.lowercase().startsWith("image/")) return true
        val dot = fileName?.lastIndexOf('.') ?: -1
        if (dot <= 0 || fileName == null || dot == fileName.length - 1) return false
        return imageExtensions.contains(fileName.substring(dot + 1).lowercase())
    }

    internal fun sanitizeFileName(raw: String?, fallback: String): String {
        val candidate = raw?.trim()?.substringAfterLast('/')?.substringAfterLast('\\').orEmpty()
        if (candidate.isEmpty() || candidate == "." || candidate == "..") return fallback
        return candidate
    }

    fun isSupportedIntent(intent: Intent?): Boolean {
        val action = intent?.action ?: return false
        return when (action) {
            Intent.ACTION_SEND, Intent.ACTION_SEND_MULTIPLE -> true
            Intent.ACTION_VIEW -> {
                val scheme = intent.data?.scheme?.lowercase()
                scheme == "content" || scheme == "file"
            }
            else -> false
        }
    }

    fun readIntent(resolver: ContentResolver, intent: Intent): Map<String, Any?>? {
        return when (intent.action) {
            Intent.ACTION_SEND -> readSingleSend(resolver, intent)
            Intent.ACTION_SEND_MULTIPLE -> readMultipleSend(resolver, intent)
            Intent.ACTION_VIEW -> {
                val uri = intent.data ?: return null
                val scheme = uri.scheme?.lowercase()
                if (scheme != "content" && scheme != "file") return null
                readUriList(resolver, listOf(uri), intent.type)
            }
            else -> null
        }
    }

    private fun readSingleSend(resolver: ContentResolver, intent: Intent): Map<String, Any?>? {
        @Suppress("DEPRECATION")
        val stream = intent.getParcelableExtra<Uri>(Intent.EXTRA_STREAM)
            ?: intent.clipData?.takeIf { it.itemCount > 0 }?.getItemAt(0)?.uri
        if (stream != null) {
            return readUriList(resolver, listOf(stream), intent.type)
        }
        val text = intent.getCharSequenceExtra(Intent.EXTRA_TEXT)?.toString()?.trim()
        if (!text.isNullOrEmpty()) {
            return mapOf("kind" to "text", "text" to text)
        }
        return null
    }

    private fun readMultipleSend(resolver: ContentResolver, intent: Intent): Map<String, Any?>? {
        val uris = ArrayList<Uri>()
        @Suppress("DEPRECATION")
        val list = intent.getParcelableArrayListExtra<Uri>(Intent.EXTRA_STREAM)
        if (list != null) {
            uris.addAll(list)
        }
        if (uris.isEmpty()) {
            val clip = intent.clipData
            if (clip != null) {
                for (i in 0 until clip.itemCount) {
                    clip.getItemAt(i)?.uri?.let { uris.add(it) }
                }
            }
        }
        if (uris.isEmpty()) {
            val text = intent.getCharSequenceExtra(Intent.EXTRA_TEXT)?.toString()?.trim()
            if (!text.isNullOrEmpty()) return mapOf("kind" to "text", "text" to text)
            return null
        }
        return readUriList(resolver, uris, intent.type)
    }

    private fun readUriList(
        resolver: ContentResolver,
        uris: List<Uri>,
        intentMime: String?,
    ): Map<String, Any?>? {
        if (uris.isEmpty()) return null
        if (uris.size == 1) {
            val uri = uris.first()
            val name = queryDisplayName(resolver, uri)
            val mime = runCatching { resolver.getType(uri) }.getOrNull() ?: intentMime
            if (isImageHint(mime, name)) {
                val decoded = decodeQrFromUri(resolver, uri)
                return if (!decoded.isNullOrEmpty()) {
                    mapOf("kind" to "qrText", "text" to decoded)
                } else {
                    mapOf("kind" to "qrError")
                }
            }
        }

        val files = ArrayList<Map<String, Any>>()
        var totalBytes = 0
        for ((index, uri) in uris.take(MAX_FILES).withIndex()) {
            if (totalBytes >= MAX_TOTAL_BYTES) break
            val name = sanitizeFileName(queryDisplayName(resolver, uri), "shared_${index + 1}")
            val remaining = MAX_TOTAL_BYTES - totalBytes
            val bytes = readBoundedBytes(resolver, uri, remaining) ?: continue
            if (bytes.isEmpty()) continue
            totalBytes += bytes.size
            files.add(mapOf("name" to name, "bytes" to bytes))
        }
        if (files.isEmpty()) return null
        return mapOf("kind" to "files", "files" to files)
    }

    private fun queryDisplayName(resolver: ContentResolver, uri: Uri): String? {
        runCatching {
            resolver.query(uri, arrayOf(OpenableColumns.DISPLAY_NAME), null, null, null)?.use { c ->
                if (c.moveToFirst()) {
                    val idx = c.getColumnIndex(OpenableColumns.DISPLAY_NAME)
                    if (idx >= 0) {
                        val value = c.getString(idx)
                        if (!value.isNullOrBlank()) return value
                    }
                }
            }
        }
        return uri.lastPathSegment
    }

    private fun readBoundedBytes(resolver: ContentResolver, uri: Uri, maxBytes: Int): ByteArray? {
        if (maxBytes <= 0) return null
        return runCatching {
            resolver.openInputStream(uri)?.use { input ->
                val out = ByteArrayOutputStream()
                val buf = ByteArray(8192)
                var total = 0
                while (true) {
                    val n = input.read(buf)
                    if (n <= 0) break
                    total += n
                    if (total > maxBytes) return null
                    out.write(buf, 0, n)
                }
                out.toByteArray()
            }
        }.getOrNull()
    }

    private fun decodeQrFromUri(resolver: ContentResolver, uri: Uri): String? {
        val raw = readBoundedBytes(resolver, uri, MAX_TOTAL_BYTES) ?: return null
        val bounds = BitmapFactory.Options().apply { inJustDecodeBounds = true }
        BitmapFactory.decodeByteArray(raw, 0, raw.size, bounds)
        if (bounds.outWidth <= 0 || bounds.outHeight <= 0) return null

        var sample = 1
        while (bounds.outWidth / sample > MAX_QR_DIMENSION || bounds.outHeight / sample > MAX_QR_DIMENSION) {
            sample *= 2
        }
        val opts = BitmapFactory.Options().apply {
            inSampleSize = sample
            inPreferredConfig = Bitmap.Config.ARGB_8888
        }
        val decoded = BitmapFactory.decodeByteArray(raw, 0, raw.size, opts) ?: return null
        val bitmap = if (decoded.config == Bitmap.Config.ARGB_8888) {
            decoded
        } else {
            val copy = decoded.copy(Bitmap.Config.ARGB_8888, false)
            decoded.recycle()
            copy ?: return null
        }
        return try {
            val pixels = IntArray(bitmap.width * bitmap.height)
            bitmap.getPixels(pixels, 0, bitmap.width, 0, 0, bitmap.width, bitmap.height)
            QrDecoder.decodeRgb(pixels, bitmap.width, bitmap.height)
        } finally {
            bitmap.recycle()
        }
    }
}
