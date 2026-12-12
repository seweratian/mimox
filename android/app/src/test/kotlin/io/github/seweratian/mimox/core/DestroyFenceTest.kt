package io.github.seweratian.mimox.core

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import java.util.concurrent.CountDownLatch
import java.util.concurrent.TimeUnit

/** V3-R2 audit: nothing the card makes outlives the service's destroy (P2-05). */
class DestroyFenceTest {

    /** Stands for a MediaSession or the foreground: made, then released. */
    private class Held {
        @Volatile var released = false
    }

    @Test
    fun makingRacingADestroyIsEitherReleasedOrRefused() {
        var made = 0
        var refused = 0
        repeat(2_000) {
            val fence = DestroyFence()
            val live = mutableListOf<Held>()
            val ready = CountDownLatch(2)
            val go = CountDownLatch(1)
            var result: Held? = null
            val maker = Thread {
                ready.countDown()
                go.await()
                // session() / enterV3Foreground()
                result = fence.ifAlive { Held().also { live += it } }
            }
            val destroyer = Thread {
                ready.countDown()
                go.await()
                // onDestroy(): release whatever was made.
                fence.destroy {
                    live.forEach { it.released = true }
                    live.clear()
                }
            }
            maker.start()
            destroyer.start()
            assertTrue(ready.await(5, TimeUnit.SECONDS))
            go.countDown()
            maker.join(5_000)
            destroyer.join(5_000)

            assertTrue(fence.destroyed)
            assertTrue(live.isEmpty())
            val r = result
            if (r == null) refused++ else {
                made++
                assertTrue(r.released)
            }
            // Nothing is made after the destroy.
            assertNull(fence.ifAlive { Held() })
        }
        assertEquals(2_000, made + refused)
    }

    @Test
    fun legacyLeftUnknownKeepsTheVpnAcrossADestroy() {
        val ownership = VpnOwnership()
        assertTrue(ownership.claimLegacy())
        assertTrue(ownership.legacyRunning())

        // nativeStop failed: the core and the TUN read back UNKNOWN (ERROR).
        val unknown = ResourceStopState.UNKNOWN
        assertFalse(VpnLifecycleGuard.releaseLegacyIfStopped(ownership, unknown, unknown))
        // Hiding the card asks whether the service may go: no.
        assertFalse(
            VpnLifecycleGuard.idleEverywhere(
                legacyActive = false,
                legacyCore = unknown,
                legacyVpnInterface = unknown,
                owner = ownership.owner,
                v3Active = false,
                v3Connecting = false,
            ),
        )
        // onDestroy runs the same release: still kept, V3 cannot take it.
        assertFalse(VpnLifecycleGuard.releaseLegacyIfStopped(ownership, unknown, unknown))
        assertEquals(VpnOwner.LEGACY_RUNNING, ownership.owner)
        assertFalse(ownership.claimV3())

        // A later stop that succeeds hands it over.
        val stopped = ResourceStopState.STOPPED
        assertTrue(VpnLifecycleGuard.releaseLegacyIfStopped(ownership, stopped, stopped))
        assertTrue(
            VpnLifecycleGuard.idleEverywhere(false, stopped, stopped, ownership.owner, false, false),
        )
        assertTrue(ownership.claimV3())
    }

    @Test
    fun idleEverywhereCountsEveryHolder() {
        val s = ResourceStopState.STOPPED
        fun idle(
            legacyActive: Boolean = false,
            core: ResourceStopState = s,
            vpn: ResourceStopState = s,
            owner: VpnOwner = VpnOwner.NONE,
            v3Active: Boolean = false,
            v3Connecting: Boolean = false,
        ) = VpnLifecycleGuard.idleEverywhere(legacyActive, core, vpn, owner, v3Active, v3Connecting)

        assertTrue(idle())
        assertFalse(idle(legacyActive = true))
        assertFalse(idle(core = ResourceStopState.UNKNOWN))
        assertFalse(idle(vpn = ResourceStopState.UNKNOWN))
        assertFalse(idle(owner = VpnOwner.LEGACY_STARTING))
        assertFalse(idle(owner = VpnOwner.LEGACY_RUNNING))
        assertFalse(idle(owner = VpnOwner.V3_STARTING))
        assertFalse(idle(v3Active = true))
        assertFalse(idle(v3Connecting = true))
    }
}
