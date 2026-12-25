package io.github.seweratian.mimox.host

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class SafFolderReaderTest {
    @Test
    fun sanitizeSegmentRejectsTraversalAndMetadata() {
        assertEquals("client.ovpn", SafFolderReader.sanitizeSegment(" client.ovpn "))
        assertNull(SafFolderReader.sanitizeSegment(""))
        assertNull(SafFolderReader.sanitizeSegment("."))
        assertNull(SafFolderReader.sanitizeSegment(".."))
        assertNull(SafFolderReader.sanitizeSegment("../ca.crt"))
        assertNull(SafFolderReader.sanitizeSegment("a\\b"))
        assertNull(SafFolderReader.sanitizeSegment("__MACOSX"))
        assertNull(SafFolderReader.sanitizeSegment("._client.ovpn"))
    }

    @Test
    fun isAllowedFileNameCoversAllSupportedBundleExtensions() {
        for (ok in listOf(
            "office.ovpn",
            "ca.crt",
            "client.pem",
            "client.key",
            "auth.txt",
            "wg0.conf",
            "singbox.json",
            "airport.yaml",
            "airport.yml",
            "CLIENT.OVPN",
        )) {
            assertTrue("expected allowed: $ok", SafFolderReader.isAllowedFileName(ok))
        }
        for (bad in listOf(
            "photo.png",
            "video.mp4",
            "archive.exe",
            "noext",
            ".hidden",
            "../ca.crt",
            "._office.ovpn",
        )) {
            assertFalse("expected rejected: $bad", SafFolderReader.isAllowedFileName(bad))
        }
    }
}
