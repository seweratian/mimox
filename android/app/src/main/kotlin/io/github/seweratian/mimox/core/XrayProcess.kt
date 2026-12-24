package io.github.seweratian.mimox.core

import java.util.concurrent.TimeUnit

/**
 * The Xray sidecar inside `:core`. Our own uid stays outside the VPN, so its
 * outbound sockets never loop back into the TUN. Plain Kotlin.
 */
internal class XrayProcess {
    private val lock = Any()
    private var process: Process? = null

    val alive: Boolean get() = synchronized(lock) { process?.isAlive == true }

    /** Checks [config] with `run -test`; returns what is wrong, or null. */
    fun validate(binary: String, config: String): String? {
        val run = try {
            Run(binary, "run", "-test", "-c", config)
        } catch (e: Exception) {
            return e.message ?: e.toString()
        }
        if (!run.process.waitFor(10, TimeUnit.SECONDS)) {
            run.process.destroyForcibly()
            return "xray config validation timed out"
        }
        val code = run.process.exitValue()
        return if (code == 0) null else run.output().ifEmpty { "xray -test exited with code $code" }
    }

    /** Replaces the running sidecar; returns why it did not start, or null. */
    fun start(binary: String, config: String): String? {
        stop()
        val run = try {
            Run(binary, "run", "-c", config)
        } catch (e: Exception) {
            return e.message ?: e.toString()
        }
        // A short wait, so a refused config or port surfaces right away.
        if (run.process.waitFor(150, TimeUnit.MILLISECONDS)) {
            return run.output().ifEmpty { "xray exited immediately with code ${run.process.exitValue()}" }
        }
        synchronized(lock) { process = run.process }
        return null
    }

    /** Ends the sidecar, if any. */
    fun stop() {
        val ending = synchronized(lock) { process.also { process = null } } ?: return
        runCatching { ending.destroy() }
        if (!runCatching { ending.waitFor(2, TimeUnit.SECONDS) }.getOrDefault(false)) {
            runCatching { ending.destroyForcibly() }
            runCatching { ending.waitFor(1, TimeUnit.SECONDS) }
        }
    }

    /** A started process whose output is drained, its end kept for the error. */
    private class Run(vararg command: String) {
        val process: Process = ProcessBuilder(*command).redirectErrorStream(true).start()
        private val tail = StringBuilder()
        private val reader = Thread {
            runCatching {
                process.inputStream.bufferedReader().use { input ->
                    val buf = CharArray(1024)
                    while (true) {
                        val n = input.read(buf)
                        if (n < 0) break
                        synchronized(tail) {
                            tail.append(buf, 0, n)
                            if (tail.length > KEEP) tail.delete(0, tail.length - KEEP)
                        }
                    }
                }
            }
        }.apply { isDaemon = true; start() }

        /** What an ended process printed last. */
        fun output(): String {
            runCatching { reader.join(1000) }
            return synchronized(tail) { tail.toString().trim() }
        }
    }

    private companion object {
        const val KEEP = 4096
    }
}
