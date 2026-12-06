package io.github.seweratian.mimox.core

import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Test

/** M4-AND-01: the session facts of one frame agree with each other. */
class SessionFrameTest {
    @Test
    fun instanceAndGenerationAreTheValuesGiven() {
        val f = SessionFrame.of("i1", 7, 7, revoked = false)
        assertEquals("i1", f.instance)
        assertEquals(7, f.generation)
        assertEquals(7, f.coreRun)
    }

    @Test
    fun authFollowsTheCoreRunTheFrameCarries() {
        // A core runs (this generation, or the previous one while a start or stop is on the worker).
        for ((generation, coreRun) in listOf(1 to 1, 2 to 1, 3 to 0)) {
            val f = SessionFrame.of("i", generation, coreRun, revoked = false)
            assertEquals(coreRun, f.coreRun)
            assertEquals("granted", f.auth)
        }
        // No core: unknown, never granted and never "not granted".
        val none = SessionFrame.of("i", 4, -1, revoked = false)
        assertEquals(-1, none.coreRun)
        assertNull(none.auth)
    }

    @Test
    fun aRevokeWinsOverACoreThatStillRuns() {
        // onRevoke has started the stop; the worker has not stopped the core yet.
        val stopping = SessionFrame.of("i", 5, 4, revoked = true)
        assertEquals(4, stopping.coreRun)
        assertEquals("revoked", stopping.auth)
        val stopped = SessionFrame.of("i", 5, -1, revoked = true)
        assertEquals("revoked", stopped.auth)
    }

    @Test
    fun aNewServiceObjectStartsUnknown() {
        val f = SessionFrame.of("i2", 0, -1, revoked = false)
        assertEquals("i2", f.instance)
        assertEquals(0, f.generation)
        assertNull(f.auth)
    }
}
