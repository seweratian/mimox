package io.github.seweratian.mimox.v3

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import java.io.File
import java.io.IOException

/** V3-D3a: the Kotlin half of the androidhost contract, on the JVM. */
class V3HostContractTest {
    private val closed = mutableListOf<Int>()
    private val gate = V3VpnGate { fd -> closed += fd }

    @Test
    fun successHandsTheFdToNativeAndKotlinNeverClosesIt() {
        val lease = gate.adopt(gate.admit()!!, fd = 40)!!
        assertEquals(V3StartOutcome.Started, gate.start(lease) { fd -> assertEquals(40, fd); null })
        assertTrue(lease.ownedByNative)
        gate.revoke() // the core owns it now; stopping the core closes it
        assertEquals(emptyList<Int>(), closed)
        assertEquals(emptyList<V3FdRelease>(), gate.releases)
    }

    @Test
    fun aRejectedStartReturnsTheFdAndItIsClosedOnce() {
        val lease = gate.adopt(gate.admit()!!, fd = 41)!!
        val outcome = gate.start(lease) { "mihomo refused the config" }
        assertEquals(V3StartOutcome.Failed("mihomo refused the config"), outcome)
        gate.revoke()
        assertEquals(listOf(41), closed)
        assertEquals(V3ReleasePath.REJECTED, gate.releases.single().path)
    }

    @Test
    fun aNativeStartThatThrowsLeavesTheFdNativeAndForgetsTheLease() {
        for (thrown in listOf<Throwable>(IllegalStateException("go panic"), OutOfMemoryError("jni"))) {
            val lease = gate.adopt(gate.admit()!!, fd = 45)!!
            val outcome = gate.start(lease) { throw thrown }
            assertTrue("$thrown -> $outcome", outcome is V3StartOutcome.FailedInNative)
            assertTrue((outcome as V3StartOutcome.FailedInNative).error.contains(thrown.message!!))
            // Ownership is uncertain: Kotlin never closes it, now or on a revocation.
            assertTrue(lease.ownedByNative)
            assertEquals(0, gate.pendingLeases)
            gate.revoke()
            gate.grant()
        }
        assertEquals(emptyList<Int>(), closed)
        assertEquals(emptyList<V3FdRelease>(), gate.releases)
    }

    @Test
    fun aMissingLibraryMeansNativeWasNotEnteredSoKotlinCloses() {
        val lease = gate.adopt(gate.admit()!!, fd = 42)!!
        val outcome = gate.start(lease) { throw UnsatisfiedLinkError("no libmimox_core.so") }
        assertTrue(outcome is V3StartOutcome.Failed)
        gate.revoke()
        assertEquals(listOf(42), closed)
        assertEquals(V3ReleasePath.NOT_ENTERED, gate.releases.single().path)
    }

    @Test
    fun aFailingCloseIsRecordedNotRetried() {
        val failing = V3VpnGate { fd -> closed += fd; throw IOException("EBADF") }
        val lease = failing.adopt(failing.admit()!!, fd = 43)!!
        failing.revoke()
        failing.revoke()
        assertEquals(listOf(43), closed)
        assertTrue(lease.closed)
        assertEquals("java.io.IOException: EBADF", failing.releases.single().error)
    }

    @Test
    fun revocationWinsOverAnFdEstablishedLate() {
        val epoch = gate.admit()!!
        gate.revoke() // VpnService.onRevoke while establish() ran
        assertNull(gate.adopt(epoch, fd = 44))
        assertEquals(listOf(44), closed)
        assertEquals(V3ReleasePath.LATE, gate.releases.single().path)
        assertNull("no start is admitted until a new grant", gate.admit())
        gate.grant()
        assertNull("an epoch from before the grant stays invalid", gate.adopt(epoch, fd = 45))
        assertEquals(listOf(44, 45), closed)
    }

    @Test
    fun everyGrantAndRevocationNamesANewEpoch() {
        val start = gate.current()
        assertEquals(start, gate.admit())
        assertEquals(start + 1, gate.revoke())
        assertEquals("a revoked gate still reports its epoch", start + 1, gate.current())
        assertEquals(start + 2, gate.grant())
        assertEquals(start + 2, gate.admit())
        assertEquals(start + 3, gate.grant())
    }

    @Test
    fun revocationDuringTheNativeStartIsReportedForAnImmediateStop() {
        val lease = gate.adopt(gate.admit()!!, fd = 46)!!
        val outcome = gate.start(lease) { gate.revoke(); null }
        assertEquals(V3StartOutcome.StartedAfterRevocation, outcome)
        assertEquals("native owns it; the stop closes it", emptyList<Int>(), closed)
    }

    @Test
    fun revocationBeforeTheStartClosesTheKotlinOwnedFd() {
        val lease = gate.adopt(gate.admit()!!, fd = 47)!!
        gate.revoke()
        var called = false
        val outcome = gate.start(lease) { called = true; null }
        assertTrue(outcome is V3StartOutcome.Refused)
        assertFalse(called)
        assertEquals(listOf(47), closed)
        assertEquals(V3ReleasePath.REVOKED, gate.releases.single().path)
    }

    @Test
    fun aReusedFdNumberIsADifferentLease() {
        val old = gate.adopt(gate.admit()!!, fd = 50)!!
        gate.revoke()
        gate.grant()
        val reused = gate.adopt(gate.admit()!!, fd = 50)!!
        assertTrue(old.instance != reused.instance)
        assertTrue(old.closed)
        assertFalse("closing the old lease must not touch the new one", reused.closed)
        assertEquals(V3StartOutcome.Started, gate.start(reused) { null })
        gate.revoke()
        assertEquals("fd 50 closed once, for the old lease only", listOf(50), closed)
        assertEquals(old.instance, gate.releases.single().instance)
    }

    @Test
    fun idleOnlyWhenAllThreeResourcesAreConfirmedOff() {
        assertTrue(V3HostState.IDLE.allStopped)
        val partial = listOf(
            V3HostState.IDLE.copy(vpnInterface = V3Resource.ON),
            V3HostState.IDLE.copy(foregroundService = V3Resource.STOPPING),
            V3HostState.IDLE.copy(core = V3Resource.UNKNOWN),
        )
        partial.forEach { assertFalse(it.toString(), it.allStopped) }
    }

    @Test
    fun repliesUseTheGoWireNamesAndEscapeEveryString() {
        val state = V3HostState(V3Grant.GRANTED, "d\"1", V3Resource.ON, V3Resource.ON, V3Resource.STARTING)
        assertEquals(
            "{\"grant\":\"granted\",\"deploymentId\":\"d\\\"1\",\"vpnInterface\":\"on\"," +
                "\"foregroundService\":\"on\",\"coreResource\":\"starting\"}",
            state.toJson(),
        )
        assertEquals("\"中文 🇨🇳 \\\\ \\n \\u0001\"", V3Json.quote("中文 🇨🇳 \\ \n \u0001"))
    }

    @Test
    fun hostCallsMapRefusalsAndFailuresToStructuredErrors() {
        assertEquals("{\"state\":${V3HostState.IDLE.toJson()}}", V3HostCalls.dispatch(V3UnwiredHost, "observe", "{}"))
        assertEquals("{}", V3HostCalls.dispatch(V3UnwiredHost, "stop", "{}"))
        assertTrue(V3HostCalls.dispatch(V3UnwiredHost, "start", "{}").contains("\"code\":\"NotWired\""))
        assertTrue(V3HostCalls.dispatch(V3UnwiredHost, "reboot", "{}").contains("\"code\":\"UnknownOperation\""))
        val crashing = object : V3HostDelegate by V3UnwiredHost {
            override fun observe(): V3HostState = throw IllegalStateException("binder died")
        }
        assertTrue(V3HostCalls.dispatch(crashing, "observe", "{}").contains("\"code\":\"HostFailed\""))
    }

    @Test
    fun withoutThePackagedLibraryTheBridgeDegradesInsteadOfCrashing() {
        val files = File("files")
        assertEquals(File(File(files, "v3"), "mimoxd.sock"), V3ControlPlaneBridge.socket(files))
        val result = V3ControlPlaneBridge.start(files, V3UnwiredHost, epoch = 0)
        assertTrue(result.toString(), result is V3BridgeResult.Unavailable)
        assertTrue(V3ControlPlaneBridge.notifyVpnRevoked(epoch = 1) is V3BridgeResult.Unavailable)
        assertTrue(V3ControlPlaneBridge.notifyVpnState(V3Grant.GRANTED, epoch = 2) is V3BridgeResult.Unavailable)
        assertNull(V3ControlPlaneBridge.version())
        assertNotNull((result as V3BridgeResult.Unavailable).reason)
    }
}
