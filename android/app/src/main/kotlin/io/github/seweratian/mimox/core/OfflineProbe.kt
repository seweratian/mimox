package io.github.seweratian.mimox.core

import java.io.DataInputStream
import java.io.File
import java.io.IOException
import java.net.InetSocketAddress
import java.net.Socket
import java.util.concurrent.Semaphore
import java.util.concurrent.TimeUnit

/** A standalone URL test never borrows or stops the live VPN's sidecar. */
internal object OfflineProbe {
    private val children = Semaphore(2)

    /**
     * Runs [measure] while a sidecar of its own serves the account of [user] on
     * [port]; no [config] needs none.
     */
    fun run(
        binary: String, config: String, port: Int, user: String, password: String, measure: () -> Unit,
    ) {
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
                while (true) {
                    check(child.isAlive && System.nanoTime() < deadline)
                    if (answers(port, user, password)) break
                    Thread.sleep(20)
                }
                measure()
            } finally {
                // Its place is free only once it has ended.
                child.destroyForcibly().waitFor()
            }
        } finally {
            children.release()
        }
    }

    /**
     * Whether SOCKS5 on [port] takes the account. It is new for each test, so
     * another program that holds the port does not know it.
     */
    private fun answers(port: Int, user: String, password: String): Boolean = try {
        Socket().use {
            it.connect(InetSocketAddress("127.0.0.1", port), 100)
            it.soTimeout = 1000
            val input = DataInputStream(it.getInputStream())
            val output = it.getOutputStream()
            output.write(byteArrayOf(5, 1, 2))
            if (input.readUnsignedShort() != 0x0502) return false
            val name = user.toByteArray()
            val word = password.toByteArray()
            output.write(byteArrayOf(1, name.size.toByte()) + name + word.size.toByte() + word)
            input.readUnsignedShort() == 0x0100
        }
    } catch (_: IOException) {
        false
    }
}
