package io.github.seweratian.mimox.core

import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test
import java.io.File

/**
 * Regression guard for the Android revocation P1: passive notification
 * rendering and refresh in CoreVpnService must never call VpnService.prepare()
 * (which silently takes VPN consent back from another active VPN app).
 * Consent checks stay in explicit user-initiated connect paths.
 */
class IdleNotificationPassiveGuardTest {
    private fun coreVpnServiceSource(): String {
        val candidates = listOf(
            File("src/main/kotlin/io/github/seweratian/mimox/core/CoreVpnService.kt"),
            File("app/src/main/kotlin/io/github/seweratian/mimox/core/CoreVpnService.kt"),
            File("android/app/src/main/kotlin/io/github/seweratian/mimox/core/CoreVpnService.kt"),
        )
        val file = candidates.firstOrNull { it.isFile }
            ?: error("CoreVpnService.kt not found from ${File(".").absolutePath}")
        return file.readText()
    }

    private fun extractMethod(src: String, signature: String): String {
        val start = src.indexOf(signature)
        assertTrue("Method not found: $signature", start >= 0)
        val bodyStart = src.indexOf('{', start)
        assertTrue("Opening brace not found for: $signature", bodyStart >= 0)
        var depth = 0
        for (i in bodyStart until src.length) {
            when (src[i]) {
                '{' -> depth++
                '}' -> {
                    depth--
                    if (depth == 0) return src.substring(start, i + 1)
                }
            }
        }
        error("Unclosed method: $signature")
    }

    @Test
    fun buildIdleNotificationDoesNotCallVpnServicePrepare() {
        val src = coreVpnServiceSource()
        val body = extractMethod(src, "private fun buildIdleNotification(")
        assertFalse(
            "Passive idle notification rendering must never call VpnService.prepare()",
            body.contains("VpnService.prepare("),
        )
        assertTrue(
            "Idle notification Connect action must route to MainActivity ACTION_TILE_CONNECT",
            body.contains("CoreProtocol.ACTION_TILE_CONNECT"),
        )
    }

    @Test
    fun buildNotificationDoesNotCallVpnServicePrepare() {
        val src = coreVpnServiceSource()
        val body = extractMethod(src, "private fun buildNotification(")
        assertFalse(
            "Active notification rendering must never call VpnService.prepare()",
            body.contains("VpnService.prepare("),
        )
    }
}
