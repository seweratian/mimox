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

    /** SOCKS5 with the account of u and one password, as Xray serves it. */
    private fun server(password: String) = """
        exec python3 -c '
        import socket
        server = socket.create_server(("127.0.0.1", $port))
        account = b"\x01\x01u" + bytes([len("$password")]) + b"$password"
        while True:
            c = server.accept()[0]
            if c.recv(3) == b"\x05\x01\x02":
                c.sendall(b"\x05\x02")
                c.sendall(b"\x01\x00" if c.recv(99) == account else b"\x01\x01")
            c.close()
        '
    """.trimIndent()

    /** Notes its arguments, then listens as Xray would, a moment late. */
    private fun listener(args: File) = script("echo \"\$@\" > '$args'\nsleep 0.3\n${server("p")}")

    private fun run(binary: String, config: String = "x", measure: () -> Unit) =
        OfflineProbe.run(binary, config, port, "u", "p", measure)

    private fun listening() = try {
        Socket().use { it.connect(InetSocketAddress("127.0.0.1", port), 200) }
        true
    } catch (_: java.io.IOException) {
        false
    }

    @Test fun measuresOnlyWhileTheSidecarListens() {
        val args = folder.newFile()
        var during = false
        run(listener(args), "/tmp/xray.json") { during = listening() }
        assertTrue(during)
        assertEquals("run -c /tmp/xray.json", args.readText().trim())
        assertFalse("the sidecar outlived the test", listening())
    }

    @Test fun aFailedMeasurementEndsTheSidecar() {
        assertThrows(IllegalStateException::class.java) {
            run(listener(folder.newFile())) { error("no answer") }
        }
        assertFalse(listening())
    }

    @Test fun aSidecarThatEndsIsAFailureAndFreesItsPlace() {
        val broken = script("exit 1")
        var measured = false
        // More often than there are places for sidecars.
        repeat(3) {
            assertThrows(IllegalStateException::class.java) {
                run(broken) { measured = true }
            }
        }
        assertFalse(measured)
    }

    @Test fun anotherProgramOnThePortIsNotTheSidecar() {
        val stranger = ProcessBuilder(script(server("another"))).start()
        try {
            while (!listening()) Thread.sleep(20)
            var measured = false
            assertThrows(IllegalStateException::class.java) {
                run(script("exec sleep 30")) { measured = true }
            }
            assertFalse(measured)
        } finally {
            stranger.destroyForcibly().waitFor()
        }
    }

    @Test fun mihomoAloneStartsNothing() {
        var measured = false
        run("/nonexistent", "") { measured = true }
        assertTrue(measured)
    }
}
