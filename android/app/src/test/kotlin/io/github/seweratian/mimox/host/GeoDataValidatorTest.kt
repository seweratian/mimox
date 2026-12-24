package io.github.seweratian.mimox.host

import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.rules.TemporaryFolder
import java.io.File

class GeoDataValidatorTest {
    @get:Rule
    val tmp = TemporaryFolder()

    @Test
    fun acceptsValidGeoSiteAndRejectsCorruptOrTruncated() {
        val valid = byteArrayOf(10, 9, 10, 2, 'C'.code.toByte(), 'N'.code.toByte(), 18, 3, 18, 1, 'a'.code.toByte())
        assertTrue(GeoDataValidator.isValidBytes("GeoSite.dat", valid))
        assertFalse(GeoDataValidator.isValidBytes("GeoSite.dat", byteArrayOf()))
        assertFalse(GeoDataValidator.isValidBytes("GeoSite.dat", "<html>502</html>".toByteArray()))
        for (i in 1 until valid.size) {
            assertFalse("truncated at $i", GeoDataValidator.isValidBytes("GeoSite.dat", valid.copyOf(i)))
        }
    }

    @Test
    fun acceptsValidMetadbMarkerAndRejectsCorrupt() {
        val valid = ByteArray(32) + byteArrayOf(
            0xAB.toByte(), 0xCD.toByte(), 0xEF.toByte(),
            'M'.code.toByte(), 'a'.code.toByte(), 'x'.code.toByte(),
            'M'.code.toByte(), 'i'.code.toByte(), 'n'.code.toByte(), 'd'.code.toByte(),
            '.'.code.toByte(), 'c'.code.toByte(), 'o'.code.toByte(), 'm'.code.toByte(),
            0xE0.toByte(),
        )
        assertTrue(GeoDataValidator.isValidBytes("geoip.metadb", valid))
        assertFalse(GeoDataValidator.isValidBytes("geoip.metadb", ByteArray(64)))
        assertFalse(GeoDataValidator.isValidBytes("geoip.metadb", "<html>err</html>".toByteArray()))
    }

    @Test
    fun validatesFilesOnDisk() {
        val f = File(tmp.root, "GeoSite.dat")
        assertFalse(GeoDataValidator.isValid("GeoSite.dat", f))
        f.writeText("corrupt")
        assertFalse(GeoDataValidator.isValid("GeoSite.dat", f))
        f.writeBytes(byteArrayOf(10, 9, 10, 2, 'C'.code.toByte(), 'N'.code.toByte(), 18, 3, 18, 1, 'a'.code.toByte()))
        assertTrue(GeoDataValidator.isValid("GeoSite.dat", f))
    }
}
