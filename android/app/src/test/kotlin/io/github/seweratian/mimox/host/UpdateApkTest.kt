package io.github.seweratian.mimox.host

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

    private val installed = ApkVersion("mimox", 2321, "3.0.2")

    @Test fun bothVersionOrdersMustAllowRemoval() {
        val beta = installed.copy(name = "3.0.2-beta.10")
        assertEquals(true, beta.copy(name = "3.0.2-beta.9").obsoleteFor(beta))
        assertEquals(false, installed.obsoleteFor(beta))
        assertEquals(false, installed.copy(name = "3.0.2-beta.11").obsoleteFor(beta))
        for (apk in listOf(
            installed.copy(pkg = "other"),
            installed.copy(name = null),
            installed.copy(name = "3.0.2-beta"),
            installed.copy(name = "3.0.10", code = 322),
            installed.copy(code = Long.MAX_VALUE),
            installed.copy(code = 0),
        )) assertEquals(false, apk.obsoleteFor(installed))
    }

    @Test fun measuredSweepRetainsNewerRetriesAndUnrelatedFiles() {
        val dir = tmp.newFolder("updates")
        fun fixture(key: Char, size: Int) = File(dir, key.toString().repeat(64) + ".apk").apply {
            writeBytes(ByteArray(size))
        }
        val old = fixture('a', 1048576)
        val beta = fixture('b', 2097152)
        val current = fixture('c', 3145728)
        val retry = fixture('d', 4194304)
        val foreign = fixture('e', 1024)
        fixture('f', 2048)
        File(dir, "other.apk").writeText("other")
        fun measured() = dir.listFiles()!!.sumOf { it.length() }
        fun scan(clean: Boolean) = scanUpdateCache(tmp.root, installed, Long.MAX_VALUE, clean) {
            when (it.name) {
                old.name -> installed.copy(code = 2320, name = "3.0.1")
                beta.name -> installed.copy(code = 2319, name = "3.0.0-beta.4")
                current.name -> installed
                retry.name -> installed.copy(code = 2322, name = "3.0.3")
                foreign.name -> installed.copy(pkg = "other")
                else -> null
            }
        }
        val before = measured()
        val stats = scan(false)
        assertEquals(before - 5, stats["bytes"])
        assertEquals(6291456L, stats["reclaimableBytes"])
        assertEquals(before, measured())
        val cleaned = scan(true)
        val after = measured()
        println("synthetic bytes before=$before after=$after stats=$cleaned")
        assertEquals(6291456L, before - after)
        assertEquals(after - 5, cleaned["bytes"])
        assertEquals(0L, cleaned["reclaimableBytes"])
        assertEquals(true, retry.exists() && foreign.exists())
        assertEquals(0L, scan(true)["deletedBytes"])
    }

    @Test fun downloadsAndChangedOrUnreadableArchivesSurvive() {
        val dir = tmp.newFolder("updates")
        val file = File(dir, "a".repeat(64) + ".apk").apply { writeText("test") }
        scanUpdateCache(tmp.root, installed, file.lastModified(), true) { error("active") }
            .also { assertEquals(0L, it["failures"]) }
        scanUpdateCache(tmp.root, installed, Long.MAX_VALUE, true) { error("unreadable") }
            .also { assertEquals(1L, it["failures"]) }
        scanUpdateCache(tmp.root, installed, Long.MAX_VALUE, true) {
            it.appendText("changed")
            installed
        }
        assertEquals("testchanged", file.readText())
    }

    @Test fun symbolicLinksToFilesAndDirectoriesAreIgnored() {
        val dir = tmp.newFolder("updates")
        val outside = tmp.newFolder("outside")
        val target = File(outside, "a".repeat(64) + ".apk").apply { writeText("test") }
        val link = File(dir, target.name)
        try {
            java.nio.file.Files.createSymbolicLink(link.toPath(), target.toPath())
        } catch (e: java.nio.file.FileSystemException) {
            org.junit.Assume.assumeNoException(e)
        }
        fun checkIgnored() {
            assertNull(updateApk(tmp.root, link.path))
            val stats = scanUpdateCache(tmp.root, installed, Long.MAX_VALUE, true) { installed }
            assertEquals(0L, stats["bytes"])
            assertEquals(true, target.exists())
        }
        checkIgnored()
        java.nio.file.Files.delete(link.toPath())
        java.nio.file.Files.delete(dir.toPath())
        java.nio.file.Files.createSymbolicLink(dir.toPath(), outside.toPath())
        checkIgnored()
        java.nio.file.Files.delete(dir.toPath())
    }
}
