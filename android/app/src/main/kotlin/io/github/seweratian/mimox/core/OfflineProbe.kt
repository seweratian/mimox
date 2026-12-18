package io.github.seweratian.mimox.core

import java.io.File
import java.io.IOException
import java.net.InetSocketAddress
import java.net.Socket
import java.util.concurrent.Semaphore
import java.util.concurrent.TimeUnit

/** A standalone URL test never borrows or stops the live VPN's sidecar. */
internal object OfflineProbe {
    private val children = Semaphore(2)

    fun run(input: String, output: String, binary: String, config: String, port: Int) =
        run(binary, config, port) { check(NativeCore.nativeCall(input, output) == null) }

    /** Runs [measure] while a sidecar of its own listens on [port]; no [config] needs none. */
    fun run(binary: String, config: String, port: Int, measure: () -> Unit) {
        if (config.isEmpty()) return measure()
        require(port in 1..65535)
        children.acquire()
        try {
            val child = ProcessBuilder(binary, "run", "-c", config)
                .redirectErrorStream(true)
                .redirectOutput(File("/dev/null"))
                .start()
            try {
                val deadline = System.nanoTime() + TimeUnit.SECONDS.toNanos(3)
                val address = InetSocketAddress("127.0.0.1", port)
                while (true) {
                    check(child.isAlive && System.nanoTime() < deadline)
                    try {
                        Socket().use { it.connect(address, 100) }
                        break
                    } catch (_: IOException) {
                        Thread.sleep(20)
                    }
                }
                measure()
            } finally {
                child.destroyForcibly()
                child.waitFor(2, TimeUnit.SECONDS)
            }
        } finally {
            children.release()
        }
    }
}
