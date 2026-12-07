package io.github.seweratian.mimox.core

import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

/** M4-AND-02: revocation priority over late start/reload and 3-resource stop read-back. */
class VpnLifecycleGuardTest {
    @Test
    fun startCannotCommitOnceRevokedOrSuperseded() {
        assertTrue(VpnLifecycleGuard.canCommitStart(seq = 1, currentSeq = 1, revoked = false))
        // Revoked during start (even before runSeq bump or after runSeq bump): never commits.
        assertFalse(VpnLifecycleGuard.canCommitStart(seq = 1, currentSeq = 1, revoked = true))
        assertFalse(VpnLifecycleGuard.canCommitStart(seq = 1, currentSeq = 2, revoked = true))
        // Superseded by a newer stop or start: late start result dropped.
        assertFalse(VpnLifecycleGuard.canCommitStart(seq = 1, currentSeq = 2, revoked = false))
    }

    @Test
    fun reloadCannotApplyWhenRevokedStaleOrStopped() {
        assertTrue(VpnLifecycleGuard.canApplyReload(seq = 3, currentSeq = 3, revoked = false, coreRunning = true))
        assertFalse(VpnLifecycleGuard.canApplyReload(seq = 3, currentSeq = 3, revoked = true, coreRunning = true))
        assertFalse(VpnLifecycleGuard.canApplyReload(seq = 3, currentSeq = 4, revoked = false, coreRunning = true))
        assertFalse(VpnLifecycleGuard.canApplyReload(seq = 3, currentSeq = 3, revoked = false, coreRunning = false))
    }

    @Test
    fun revokeAlwaysSupersedesStopEvenWhileAlreadyStoppingOrIdle() {
        assertTrue(VpnLifecycleGuard.shouldAcceptStop(CoreProtocol.State.STOPPING, "revoked", isRevoke = true))
        assertTrue(VpnLifecycleGuard.shouldAcceptStop(CoreProtocol.State.IDLE, "revoked", isRevoke = true))
        assertTrue(VpnLifecycleGuard.shouldAcceptStop(CoreProtocol.State.STARTING, "revoked", isRevoke = true))
        // Plain duplicate stop while stopping or already idle with no error is ignored.
        assertFalse(VpnLifecycleGuard.shouldAcceptStop(CoreProtocol.State.STOPPING, null, isRevoke = false))
        assertFalse(VpnLifecycleGuard.shouldAcceptStop(CoreProtocol.State.IDLE, null, isRevoke = false))
        assertTrue(VpnLifecycleGuard.shouldAcceptStop(CoreProtocol.State.RUNNING, null, isRevoke = false))
    }

    @Test
    fun stopReadbackRequiresAllThreeResourcesConfirmedStopped() {
        val allStopped = StopReadback(
            vpnInterface = ResourceStopState.STOPPED,
            foregroundService = ResourceStopState.STOPPED,
            core = ResourceStopState.STOPPED,
        )
        assertTrue(allStopped.allStopped)

        val unknownVpn = allStopped.copy(vpnInterface = ResourceStopState.UNKNOWN)
        val unknownFg = allStopped.copy(foregroundService = ResourceStopState.UNKNOWN)
        val unknownCore = allStopped.copy(core = ResourceStopState.UNKNOWN)
        val runningFg = allStopped.copy(foregroundService = ResourceStopState.RUNNING)
        assertFalse(unknownVpn.allStopped)
        assertFalse(unknownFg.allStopped)
        assertFalse(unknownCore.allStopped)
        assertFalse(runningFg.allStopped)
    }
}
