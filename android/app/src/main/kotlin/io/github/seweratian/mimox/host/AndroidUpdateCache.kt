package io.github.seweratian.mimox.host

import android.content.Context
import android.content.pm.PackageInfo
import android.os.Build

@Suppress("DEPRECATION")
private fun PackageInfo.apkVersion() = ApkVersion(
    packageName,
    if (Build.VERSION.SDK_INT >= 28) longVersionCode else versionCode.toLong(),
    versionName,
)

@Suppress("DEPRECATION")
internal fun Context.updateCacheStats(startupMillis: Long, clean: Boolean): Map<String, Long> {
    val pm = packageManager
    val installed = pm.getPackageInfo(packageName, 0).apkVersion()
    check(installed.pkg == packageName)
    return scanUpdateCache(cacheDir, installed, startupMillis, clean) { file ->
        pm.getPackageArchiveInfo(file.path, 0)?.apkVersion()
    }
}
