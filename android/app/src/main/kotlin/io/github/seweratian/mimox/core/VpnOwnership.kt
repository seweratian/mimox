package io.github.seweratian.mimox.core

import java.util.concurrent.atomic.AtomicReference

enum class VpnOwner { NONE, STARTING, RUNNING }

/**
 * Whether the V3 host holds the VPN of `:core`. Claimed before anything
 * starts and given back only once everything it started is really stopped,
 * so the tiles and the card know a start under way, and a failed stop, from
 * idle. Lock-free: read from the main thread and the tiles.
 */
class VpnOwnership {
    private val state = AtomicReference(VpnOwner.NONE)

    val owner: VpnOwner get() = state.get()

    val holds: Boolean get() = owner != VpnOwner.NONE

    fun claim() = state.set(VpnOwner.STARTING)

    /** Only a claim still held becomes running. */
    fun coreRunning(): Boolean = state.compareAndSet(VpnOwner.STARTING, VpnOwner.RUNNING)

    fun release() = state.set(VpnOwner.NONE)
}
