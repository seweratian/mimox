package io.github.seweratian.mimox.v3

import java.io.File
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Rule
import org.junit.Test
import org.junit.rules.TemporaryFolder

class UpdateApkTest {
    @get:Rule val tmp = TemporaryFolder()

    @Test fun onlyPrivateDigestApksAreAccepted() {
        val root = tmp.root.canonicalFile
        val dir = tmp.newFolder("updates").canonicalFile
        val apk = File(dir, "a".repeat(64) + ".apk")
        assertNull(updateApk(root, null))
        apk.createNewFile()
        assertNull(updateApk(root, apk.path))
        apk.writeText("fixture")
        assertEquals(apk, updateApk(root, apk.path))
        for (file in listOf(File(root, apk.name), File(dir, "app.apk"), File(dir, apk.name + ".zip"))) {
            file.writeText("fixture")
            assertNull(updateApk(root, file.path))
        }
        assertNull(updateApk(root, File(dir, "../updates/" + apk.name).path))
    }
}
