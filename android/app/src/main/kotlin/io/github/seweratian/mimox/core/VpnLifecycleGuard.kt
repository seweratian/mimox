package io.github.seweratian.mimox.core

/** Observed state of one Android VPN runtime resource (M4-AND-02). */
enum class ResourceStopState(val wire: String) {
    STOPPED("stopped"),
    RUNNING("running"),
    UNKNOWN("unknown"),
}

/**
 * Three-resource read-back after stop/revocation (M4-AND-02):
 * VPN interface, foreground service, and native core. If any one cannot be
 * confirmed stopped, it stays [ResourceStopState.UNKNOWN] and [allStopped] is
 * false. Plain Kotlin, no Android types: JVM unit tests.
 */
data class StopReadback(
    val vpnInterface: ResourceStopState,
    val foregroundService: ResourceStopState,
    val core: ResourceStopState,
) {
    val allStopped: Boolean
        get() = vpnInterface == ResourceStopState.STOPPED &&
            foregroundService == ResourceStopState.STOPPED &&
            core == ResourceStopState.STOPPED
}

/**
 * Generation and revocation guards for [CoreVpnService] (M4-AND-02).
 * Revocation has the highest priority: once revoked (or superseded by a newer
 * generation), late start or reload work must never bring the VPN up or commit
 * state.
 */
object VpnLifecycleGuard {
    /** True only when start generation [seq] is still active and not revoked. */
    fun canCommitStart(seq: Int, currentSeq: Int, revoked: Boolean): Boolean =
        seq == currentSeq && !revoked

    /** True only when reload generation [seq] is still active, not revoked, and core runs. */
    fun canApplyReload(seq: Int, currentSeq: Int, revoked: Boolean, coreRunning: Boolean): Boolean =
        seq == currentSeq && !revoked && coreRunning

    /**
     * Whether a stop request should run. A system revocation always supersedes
     * any in-flight start, reload, or plain stop; a normal duplicate stop while
     * already stopping or idle without error is a no-op.
     */
    fun shouldAcceptStop(state: CoreProtocol.State, error: String?, isRevoke: Boolean): Boolean {
        if (isRevoke) return true
        if (state == CoreProtocol.State.STOPPING) return false
        if (state == CoreProtocol.State.IDLE && error == null) return false
        return true
    }
}
