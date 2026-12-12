package io.github.seweratian.mimox.core

import java.util.concurrent.atomic.AtomicReference

enum class VpnOwner { NONE, LEGACY_STARTING, LEGACY_RUNNING, V3_STARTING, V3_RUNNING }

/**
 * Which path of `:core` may build the VPN: the legacy core or the V3 host,
 * never both. Each claims the slot before `VpnService.Builder.establish()`
 * and gives it back only once everything it started is really stopped, so
 * two TUNs and two cores can never race in. Lock-free: no claim ever waits
 * on a blocking call of the other path.
 */
class VpnOwnership {
    private val state = AtomicReference(VpnOwner.NONE)

    val owner: VpnOwner get() = state.get()

    val v3Holds: Boolean get() = owner.let { it == VpnOwner.V3_STARTING || it == VpnOwner.V3_RUNNING }

    /** NONE, or a legacy restart, to LEGACY_STARTING; false while V3 holds it. */
    fun claimLegacy(): Boolean = claim(VpnOwner.LEGACY_STARTING, VpnOwner.LEGACY_RUNNING)

    /** NONE, or a V3 restart, to V3_STARTING; false while legacy holds it. */
    fun claimV3(): Boolean = claim(VpnOwner.V3_STARTING, VpnOwner.V3_RUNNING)

    fun legacyRunning(): Boolean = state.compareAndSet(VpnOwner.LEGACY_STARTING, VpnOwner.LEGACY_RUNNING)

    fun v3Running(): Boolean = state.compareAndSet(VpnOwner.V3_STARTING, VpnOwner.V3_RUNNING)

    /** Gives the slot back if legacy holds it; never the other path's. */
    fun releaseLegacy(): Boolean = release(VpnOwner.LEGACY_STARTING, VpnOwner.LEGACY_RUNNING)

    fun releaseV3(): Boolean = release(VpnOwner.V3_STARTING, VpnOwner.V3_RUNNING)

    private fun claim(starting: VpnOwner, running: VpnOwner): Boolean {
        while (true) {
            val cur = state.get()
            if (cur != VpnOwner.NONE && cur != starting && cur != running) return false
            if (state.compareAndSet(cur, starting)) return true
        }
    }

    private fun release(starting: VpnOwner, running: VpnOwner): Boolean {
        while (true) {
            val cur = state.get()
            if (cur != starting && cur != running) return false
            if (state.compareAndSet(cur, VpnOwner.NONE)) return true
        }
    }
}
