package io.github.seweratian.mimox.v3

import java.io.File

/** Only a direct, digest-named APK inside the private FileProvider directory. */
internal fun updateApk(cacheDir: File, path: String?): File? {
    val file = File(path ?: return null)
    if (!file.name.matches(Regex("[0-9a-f]{64}[.]apk"))) return null
    val expected = File(File(cacheDir.canonicalFile, "updates"), file.name)
    return expected.takeIf {
        file.absoluteFile == expected && file.canonicalFile == expected &&
            it.isFile && it.length() in 1L..(512L shl 20)
    }
}
