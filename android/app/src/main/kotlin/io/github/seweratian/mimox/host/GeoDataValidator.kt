package io.github.seweratian.mimox.host

import java.io.File

/**
 * Validates bundled/downloaded geodata files before seeding skips them so a
 * truncated or corrupted non-zero file never blocks engine startup.
 */
object GeoDataValidator {
    private const val MAX_BYTES = 32L * 1024L * 1024L
    private val MMDB_MARKER = byteArrayOf(
        0xAB.toByte(), 0xCD.toByte(), 0xEF.toByte(),
        'M'.code.toByte(), 'a'.code.toByte(), 'x'.code.toByte(),
        'M'.code.toByte(), 'i'.code.toByte(), 'n'.code.toByte(), 'd'.code.toByte(),
        '.'.code.toByte(), 'c'.code.toByte(), 'o'.code.toByte(), 'm'.code.toByte(),
    )

    fun isValid(name: String, file: File): Boolean {
        if (!file.isFile) return false
        val len = file.length()
        if (len <= 0L || len > MAX_BYTES) return false
        return try {
            isValidBytes(name, file.readBytes())
        } catch (_: Throwable) {
            false
        }
    }

    fun isValidBytes(name: String, data: ByteArray): Boolean {
        if (data.isEmpty() || data.size.toLong() > MAX_BYTES) return false
        return when (name) {
            "GeoSite.dat" -> isValidGeoSite(data)
            "geoip.metadb" -> isValidMetadb(data)
            else -> false
        }
    }

    // Mirrors Go controlplane/api/geodata.go validateGeo for GeoSite.dat:
    // repeated length-delimited GeoSite messages (tag 10), each with code (tag 10)
    // and repeated domain entries (tag 18).
    private fun isValidGeoSite(data: ByteArray): Boolean {
        var pos = 0
        while (pos < data.size) {
            val (msgStart, msgEnd, nextPos) = readField(data, pos, data.size, 10) ?: return false
            val (codeStart, codeEnd, afterCode) = readField(data, msgStart, msgEnd, 10) ?: return false
            if (codeEnd - codeStart > 256) return false
            var p = afterCode
            while (p < msgEnd) {
                val (_, _, nextEntry) = readField(data, p, msgEnd, 18) ?: return false
                p = nextEntry
            }
            pos = nextPos
        }
        return true
    }

    private fun readField(data: ByteArray, start: Int, end: Int, tag: Int): Triple<Int, Int, Int>? {
        if (end - start < 2 || (data[start].toInt() and 0xFF) != tag) return null
        var size = 0L
        var shift = 0
        var i = start + 1
        while (i < end && shift < 64) {
            val b = data[i++].toInt() and 0xFF
            size = size or ((b and 0x7F).toLong() shl shift)
            if ((b and 0x80) == 0) {
                if (size <= 0L || size > (end - i).toLong()) return null
                val fieldEnd = i + size.toInt()
                return Triple(i, fieldEnd, fieldEnd)
            }
            shift += 7
        }
        return null
    }

    // MaxMind DB files end with the metadata marker 0xAB 0xCD 0xEF "MaxMind.com"
    // followed by a non-empty metadata map.
    private fun isValidMetadb(data: ByteArray): Boolean {
        val m = MMDB_MARKER
        if (data.size <= m.size + 1) return false
        val searchFrom = maxOf(0, data.size - 128 * 1024)
        for (i in data.size - m.size - 1 downTo searchFrom) {
            var matched = true
            for (j in m.indices) {
                if (data[i + j] != m[j]) {
                    matched = false
                    break
                }
            }
            if (matched) return true
        }
        return false
    }
}
