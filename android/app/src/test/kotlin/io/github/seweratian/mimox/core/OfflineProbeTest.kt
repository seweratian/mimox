package io.github.seweratian.mimox.core

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertThrows
import org.junit.Assert.assertTrue
import org.junit.Assume.assumeTrue
import org.junit.Before
import org.junit.Rule
import org.junit.Test
import org.junit.rules.TemporaryFolder
import java.io.File
import java.net.InetSocketAddress
import java.net.ServerSocket
import java.net.Socket

/** The Xray of a node test lives exactly as long as the test. A script stands for it. */
class OfflineProbeTest {
    @get:Rule val folder = TemporaryFolder()

    private val port = ServerSocket(0).use { it.localPort }

    @Before fun needsAShell() = assumeTrue(File("/bin/sh").exists())

    private fun script(body: String) = folder.newFile().apply {
        writeText("#!/bin/sh\n$body\n")
        setExecutable(true)
    }.path

    /** Notes its arguments, then listens as Xray would, a moment late. */
    private fun listener(args: File) = script(
        "echo \"\$@\" > '$args'\nsleep 0.3\n" +
            "exec python3 -m http.server --bind 127.0.0.1 $port",
    )

    private fun listening() = try {
        Socket().use { it.connect(InetSocketAddress("127.0.0.1", port), 200) }
        true
    } catch (_: java.io.IOException) {
        false
    }

    @Test fun measuresOnlyWhileTheSidecarListens() {
        val args = folder.newFile()
        var during = false
        OfflineProbe.run(listener(args), "/tmp/xray.json", port) { during = listening() }
        assertTrue(during)
        assertEquals("run -c /tmp/xray.json", args.readText().trim())
        assertFalse("the sidecar outlived the test", listening())
    }

    @Test fun aFailedMeasurementEndsTheSidecar() {
        assertThrows(IllegalStateException::class.java) {
            OfflineProbe.run(listener(folder.newFile()), "x", port) { error("no answer") }
        }
        assertFalse(listening())
    }

    @Test fun aSidecarThatEndsIsAFailureAndFreesItsPlace() {
        val broken = script("exit 1")
        var measured = false
        // More often than there are places for sidecars.
        repeat(3) {
            assertThrows(IllegalStateException::class.java) {
                OfflineProbe.run(broken, "x", port) { measured = true }
            }
        }
        assertFalse(measured)
    }

    @Test fun mihomoAloneStartsNothing() {
        var measured = false
        OfflineProbe.run("/nonexistent", "", 0) { measured = true }
        assertTrue(measured)
    }
}
