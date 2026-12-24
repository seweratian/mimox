package io.github.seweratian.mimox.host

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class IncomingShareTest {
    @Test
    fun detectsImageHintsByMimeOrExtension() {
        assertTrue(IncomingShare.isImageHint("image/png", null))
        assertTrue(IncomingShare.isImageHint("image/jpeg", "share"))
        assertTrue(IncomingShare.isImageHint("application/octet-stream", "node-qr.webp"))
        assertTrue(IncomingShare.isImageHint(null, "QR.PNG"))
        assertFalse(IncomingShare.isImageHint("application/x-openvpn-profile", "office.ovpn"))
        assertFalse(IncomingShare.isImageHint("text/plain", "links.txt"))
        assertFalse(IncomingShare.isImageHint("application/zip", "vpn.zip"))
    }

    @Test
    fun sanitizesSharedFileNamesSafely() {
        assertEquals("office.ovpn", IncomingShare.sanitizeFileName("office.ovpn", "fallback"))
        assertEquals("ca.crt", IncomingShare.sanitizeFileName("foo/bar/ca.crt", "fallback"))
        assertEquals("client.key", IncomingShare.sanitizeFileName("C:\\vpn\\client.key", "fallback"))
        assertEquals("fallback", IncomingShare.sanitizeFileName("..", "fallback"))
        assertEquals("fallback", IncomingShare.sanitizeFileName("   ", "fallback"))
    }
}
