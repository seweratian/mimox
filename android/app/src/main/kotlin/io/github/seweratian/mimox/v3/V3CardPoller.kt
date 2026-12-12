package io.github.seweratian.mimox.v3

import java.util.concurrent.ExecutorService
import java.util.concurrent.atomic.AtomicBoolean

/**
 * The notification card's periodic reads of the control plane, apart from
 * the user's commands: one round at a time (a slow control plane skips
 * rounds instead of piling them up), over a transport [close] can cut. Once
 * closed nothing is read, and a round still in flight delivers nothing, at
 * any point it was: before the read, after it, or already posted.
 */
internal class V3CardPoller(
    private val executor: ExecutorService,
    /** Runs a delivery on the main thread. */
    private val post: (Runnable) -> Unit,
    private val transport: V3Transport,
    /** Ends the exchange in flight (the transport's close). */
    private val cancelTransport: () -> Unit,
) {
    private val polling = AtomicBoolean(false)

    @Volatile
    var closed = false
        private set

    fun <R> poll(read: (V3SessionApi) -> R, deliver: (R) -> Unit) {
        if (closed || !polling.compareAndSet(false, true)) return
        val queued = runCatching {
            executor.execute {
                try {
                    if (closed) return@execute
                    val result = read(V3SessionApi(transport))
                    if (closed) return@execute
                    post(Runnable { if (!closed) deliver(result) })
                } finally {
                    polling.set(false)
                }
            }
        }.isSuccess
        if (!queued) polling.set(false)
    }

    /** First thing on destroy: no delivery after this returns. */
    fun close() {
        closed = true
        cancelTransport()
        executor.shutdownNow()
    }
}
