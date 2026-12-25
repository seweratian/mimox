package io.github.seweratian.mimox.core

import java.util.concurrent.atomic.AtomicReference

enum class VpnOwner { NONE, V3_STARTING, V3_RUNNING }

/**
 * Whether the V3 host holds the VPN of `:core`. Claimed before anything
 * starts and given back only once everything it started is really stopped,
 * so the tiles and the card know a start under way, and a failed stop, from
 * idle. Lock-free: read from the main thread and the tiles.
 */
class VpnOwnership {
    private val state = AtomicReference(VpnOwner.NONE)

    val owner: VpnOwner get() = state.get()

    val v3Holds: Boolean get() = owner != VpnOwner.NONE

    fun claimV3() = state.set(VpnOwner.V3_STARTING)

    /** Only a claim still held becomes running. */
    fun v3Running(): Boolean = state.compareAndSet(VpnOwner.V3_STARTING, VpnOwner.V3_RUNNING)

    fun releaseV3() = state.set(VpnOwner.NONE)
}
