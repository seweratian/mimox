package io.github.seweratian.mimox.host

import android.content.ContentResolver
import android.net.Uri
import android.provider.DocumentsContract
import java.io.ByteArrayOutputStream

/**
 * Reads user-selected SAF folders (`ACTION_OPEN_DOCUMENT_TREE`) without
 * requesting broad storage permissions. Traverses at most [MAX_DEPTH] levels
 * and enforces file-count and byte-size caps, returning `relativePath -> UTF-8`
 * text maps suitable for the client-side bundle importer.
 */
internal object SafFolderReader {
    const val MAX_DEPTH = 2
    const val MAX_FILES = 256
    const val MAX_FILE_BYTES = 2 * 1024 * 1024
    const val MAX_TOTAL_BYTES = 16 * 1024 * 1024

    private val allowedExtensions = setOf(
        "ovpn",
        "crt",
        "cer",
        "pem",
        "key",
        "txt",
        "auth",
        "conf",
        "json",
        "yaml",
        "yml",
    )

    internal fun sanitizeSegment(name: String?): String? {
        val trimmed = name?.trim().orEmpty()
        if (trimmed.isEmpty() || trimmed == "." || trimmed == "..") return null
        if (trimmed.contains('/') || trimmed.contains('\\')) return null
        if (trimmed == "__MACOSX" || trimmed.startsWith("._")) return null
        return trimmed
    }

    internal fun isAllowedFileName(name: String): Boolean {
        val seg = sanitizeSegment(name) ?: return false
        val dot = seg.lastIndexOf('.')
        if (dot <= 0 || dot == seg.length - 1) return false
        return allowedExtensions.contains(seg.substring(dot + 1).lowercase())
    }

    fun readTree(
        resolver: ContentResolver,
        treeUri: Uri,
        maxTotalBytes: Int = MAX_TOTAL_BYTES,
        maxFiles: Int = MAX_FILES,
    ): Map<String, String> {
        val rootDocId = DocumentsContract.getTreeDocumentId(treeUri)
        val out = LinkedHashMap<String, String>()
        var totalBytes = 0

        fun walk(parentDocId: String, prefix: String, depth: Int) {
            if (out.size >= maxFiles || totalBytes >= maxTotalBytes) return
            val childrenUri = DocumentsContract.buildChildDocumentsUriUsingTree(treeUri, parentDocId)
            val projection = arrayOf(
                DocumentsContract.Document.COLUMN_DOCUMENT_ID,
                DocumentsContract.Document.COLUMN_DISPLAY_NAME,
                DocumentsContract.Document.COLUMN_MIME_TYPE,
                DocumentsContract.Document.COLUMN_SIZE,
            )
            val cursor = runCatching {
                resolver.query(childrenUri, projection, null, null, null)
            }.getOrNull() ?: return

            cursor.use { c ->
                val idIdx = c.getColumnIndex(DocumentsContract.Document.COLUMN_DOCUMENT_ID)
                val nameIdx = c.getColumnIndex(DocumentsContract.Document.COLUMN_DISPLAY_NAME)
                val mimeIdx = c.getColumnIndex(DocumentsContract.Document.COLUMN_MIME_TYPE)
                val sizeIdx = c.getColumnIndex(DocumentsContract.Document.COLUMN_SIZE)
                if (idIdx < 0 || nameIdx < 0 || mimeIdx < 0) return

                while (c.moveToNext()) {
                    if (out.size >= maxFiles || totalBytes >= maxTotalBytes) break
                    val docId = c.getString(idIdx) ?: continue
                    val rawName = c.getString(nameIdx) ?: continue
                    val seg = sanitizeSegment(rawName) ?: continue
                    val mime = c.getString(mimeIdx) ?: ""
                    val rel = if (prefix.isEmpty()) seg else "$prefix/$seg"

                    if (mime == DocumentsContract.Document.MIME_TYPE_DIR) {
                        if (depth < MAX_DEPTH) {
                            walk(docId, rel, depth + 1)
                        }
                        continue
                    }

                    if (!isAllowedFileName(seg)) continue
                    val reportedSize = if (sizeIdx >= 0 && !c.isNull(sizeIdx)) c.getLong(sizeIdx) else -1L
                    if (reportedSize > MAX_FILE_BYTES) continue
                    if (reportedSize > 0 && totalBytes + reportedSize > maxTotalBytes) continue

                    val docUri = DocumentsContract.buildDocumentUriUsingTree(treeUri, docId)
                    val remaining = minOf(MAX_FILE_BYTES, maxTotalBytes - totalBytes)
                    val bytes = readBoundedBytes(resolver, docUri, remaining) ?: continue
                    totalBytes += bytes.size
                    out[rel] = bytes.toString(Charsets.UTF_8)
                }
            }
        }

        walk(rootDocId, "", 0)
        return out
    }

    internal fun readBoundedBytes(resolver: ContentResolver, uri: Uri, maxBytes: Int): ByteArray? {
        if (maxBytes <= 0) return null
        return runCatching {
            resolver.openInputStream(uri)?.use { input ->
                val buffer = ByteArrayOutputStream()
                val chunk = ByteArray(8192)
                var total = 0
                while (true) {
                    val n = input.read(chunk)
                    if (n <= 0) break
                    total += n
                    if (total > maxBytes) return null
                    buffer.write(chunk, 0, n)
                }
                buffer.toByteArray()
            }
        }.getOrNull()
    }
}
