package io.github.seweratian.mimox.v3

import java.io.File

/** Only a direct, digest-named APK inside the private FileProvider directory. */
internal fun updateApk(cacheDir: File, path: String?): File? {
    if (path.isNullOrEmpty()) return null
    val normalized = path.replace('\\', '/')
    if (normalized.split('/').any { it == ".." }) return null
    val file = File(path)
    if (!file.name.matches(Regex("[0-9a-f]{64}[.]apk"))) return null
    val expected = File(File(cacheDir.canonicalFile, "updates"), file.name)
    return expected.takeIf {
        runCatching { file.canonicalFile == expected }.getOrDefault(false) &&
            it.isFile && it.length() in 1L..(512L shl 20)
    }
}
