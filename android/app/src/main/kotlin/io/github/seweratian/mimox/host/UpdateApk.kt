package io.github.seweratian.mimox.host

import java.io.File
import java.nio.file.Files
import java.nio.file.LinkOption.NOFOLLOW_LINKS
import java.nio.file.attribute.BasicFileAttributes

private val digestApk = Regex("[0-9a-f]{64}[.]apk")
private val release = Regex("""(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)(?:-beta\.([1-9]\d*))?""")

private fun updatesDirectory(cache: File): File? {
    if (Files.isSymbolicLink(cache.toPath())) return null
    val dir = File(cache.canonicalFile, "updates")
    return dir.takeIf { Files.isDirectory(it.toPath(), NOFOLLOW_LINKS) }
}

/** Only a direct, digest-named APK inside the private FileProvider directory. */
internal fun updateApk(cacheDir: File, path: String?): File? {
    if (path.isNullOrEmpty()) return null
    val file = File(path)
    if (!digestApk.matches(file.name)) return null
    val expected = File(updatesDirectory(cacheDir) ?: return null, file.name)
    if (path != expected.path && path != File(File(cacheDir, "updates"), file.name).path) return null
    return expected.takeIf {
        Files.isRegularFile(it.toPath(), NOFOLLOW_LINKS) && it.length() in 1L..(512L shl 20)
    }
}

internal data class ApkVersion(val pkg: String, val code: Long, val name: String?) {
    // Flutter splits add ABI offsets to versionCode. Require both orderings to agree
    // before removing a download (e.g. a newer universal APK can have a lower code).
    fun obsoleteFor(installed: ApkVersion): Boolean {
        if (pkg.isBlank() || pkg != installed.pkg || code !in 1L..installed.code) return false
        val candidate = release.matchEntire(name ?: return false)?.groupValues ?: return false
        val current = release.matchEntire(installed.name ?: return false)?.groupValues ?: return false
        for (i in 1..4) {
            val a = candidate[i]
            val b = current[i]
            if (a == b) continue
            if (a.isEmpty() || b.isEmpty()) return b.isEmpty()
            return if (a.length == b.length) a < b else a.length < b.length
        }
        return true
    }
}

private fun File.snapshot() = Files.readAttributes(toPath(), BasicFileAttributes::class.java, NOFOLLOW_LINKS)

/** Called on host IO. Count retained files even if their metadata cannot be read. */
internal fun scanUpdateCache(
    cache: File,
    installed: ApkVersion,
    startupMillis: Long,
    clean: Boolean,
    archive: (File) -> ApkVersion?,
): Map<String, Long> {
    var bytes = 0L
    var reclaimable = 0L
    var deleted = 0L
    var failures = 0L
    val dir = updatesDirectory(cache)
    val files = dir?.listFiles()
    if (dir != null && files == null) failures++
    for (file in files.orEmpty()) {
        if (!digestApk.matches(file.name)) continue
        try {
            val before = file.snapshot()
            if (!before.isRegularFile) continue
            val size = before.size()
            bytes += size
            // Dart streams directly to the final digest name. Never inspect this
            // process's downloads, including permission and background retries.
            if (size !in 1L..(512L shl 20) || before.lastModifiedTime().toMillis() >= startupMillis) continue
            if (archive(file)?.obsoleteFor(installed) != true) continue
            if (updateApk(cache, file.path) == null) continue
            val after = file.snapshot()
            if (before.fileKey() != after.fileKey() || size != after.size() ||
                before.lastModifiedTime() != after.lastModifiedTime() || !after.isRegularFile
            ) continue
            if (clean && file.delete()) {
                bytes -= size
                deleted += size
            } else {
                if (clean) failures++
                reclaimable += size
            }
        } catch (_: Exception) {
            failures++
        }
    }
    return mapOf("bytes" to bytes, "reclaimableBytes" to reclaimable, "deletedBytes" to deleted, "failures" to failures)
}
