package io.github.seweratian.mimox.host

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import java.io.File
import java.io.IOException

/** The Kotlin half of the androidhost contract, on the JVM. */
class HostContractTest {
    private val closed = mutableListOf<Int>()
    private val gate = VpnGate { fd -> closed += fd }

    @Test
    fun successHandsTheFdToNativeAndKotlinNeverClosesIt() {
        val lease = gate.adopt(gate.admit()!!, fd = 40)!!
        assertEquals(StartOutcome.Started, gate.start(lease) { fd -> assertEquals(40, fd); null })
        assertTrue(lease.ownedByNative)
        gate.revoke() // the core owns it now; stopping the core closes it
        assertEquals(emptyList<Int>(), closed)
        assertEquals(emptyList<FdRelease>(), gate.releases)
    }

    @Test
    fun aRejectedStartReturnsTheFdAndItIsClosedOnce() {
        val lease = gate.adopt(gate.admit()!!, fd = 41)!!
        val outcome = gate.start(lease) { "mihomo refused the config" }
        assertEquals(StartOutcome.Failed("mihomo refused the config"), outcome)
        gate.revoke()
        assertEquals(listOf(41), closed)
        assertEquals(ReleasePath.REJECTED, gate.releases.single().path)
    }

    @Test
    fun aNativeStartThatThrowsLeavesTheFdNativeAndForgetsTheLease() {
        for (thrown in listOf<Throwable>(IllegalStateException("go panic"), OutOfMemoryError("jni"))) {
            val lease = gate.adopt(gate.admit()!!, fd = 45)!!
            val outcome = gate.start(lease) { throw thrown }
            assertTrue("$thrown -> $outcome", outcome is StartOutcome.FailedInNative)
            assertTrue((outcome as StartOutcome.FailedInNative).error.contains(thrown.message!!))
            // Ownership is uncertain: Kotlin never closes it, now or on a revocation.
            assertTrue(lease.ownedByNative)
            assertEquals(0, gate.pendingLeases)
            gate.revoke()
            gate.grant()
        }
        assertEquals(emptyList<Int>(), closed)
        assertEquals(emptyList<FdRelease>(), gate.releases)
    }

    @Test
    fun aMissingLibraryMeansNativeWasNotEnteredSoKotlinCloses() {
        val lease = gate.adopt(gate.admit()!!, fd = 42)!!
        val outcome = gate.start(lease) { throw UnsatisfiedLinkError("no libmimox_core.so") }
        assertTrue(outcome is StartOutcome.Failed)
        gate.revoke()
        assertEquals(listOf(42), closed)
        assertEquals(ReleasePath.NOT_ENTERED, gate.releases.single().path)
    }

    @Test
    fun aFailingCloseIsRecordedNotRetried() {
        val failing = VpnGate { fd -> closed += fd; throw IOException("EBADF") }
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
        assertEquals(ReleasePath.LATE, gate.releases.single().path)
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
        assertEquals(StartOutcome.StartedAfterRevocation, outcome)
        assertEquals("native owns it; the stop closes it", emptyList<Int>(), closed)
    }

    @Test
    fun revocationBeforeTheStartClosesTheKotlinOwnedFd() {
        val lease = gate.adopt(gate.admit()!!, fd = 47)!!
        gate.revoke()
        var called = false
        val outcome = gate.start(lease) { called = true; null }
        assertTrue(outcome is StartOutcome.Refused)
        assertFalse(called)
        assertEquals(listOf(47), closed)
        assertEquals(ReleasePath.REVOKED, gate.releases.single().path)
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
        assertEquals(StartOutcome.Started, gate.start(reused) { null })
        gate.revoke()
        assertEquals("fd 50 closed once, for the old lease only", listOf(50), closed)
        assertEquals(old.instance, gate.releases.single().instance)
    }

    @Test
    fun idleOnlyWhenAllThreeResourcesAreConfirmedOff() {
        assertTrue(IDLE_HOST.allStopped)
        val partial = listOf(
            IDLE_HOST.copy(vpnInterface = ResourceState.ON),
            IDLE_HOST.copy(foregroundService = ResourceState.STOPPING),
            IDLE_HOST.copy(core = ResourceState.UNKNOWN),
        )
        partial.forEach { assertFalse(it.toString(), it.allStopped) }
    }

    @Test
    fun repliesUseTheGoWireNamesAndEscapeEveryString() {
        val state = HostState(VpnGrant.GRANTED, "d\"1", ResourceState.ON, ResourceState.ON, ResourceState.STARTING)
        assertEquals(
            "{\"grant\":\"granted\",\"deploymentId\":\"d\\\"1\",\"vpnInterface\":\"on\"," +
                "\"foregroundService\":\"on\",\"coreResource\":\"starting\"}",
            state.toJson(),
        )
        assertEquals("\"中文 🇨🇳 \\\\ \\n \\u0001\"", Json.quote("中文 🇨🇳 \\ \n \u0001"))
    }

    @Test
    fun hostCallsMapRefusalsAndFailuresToStructuredErrors() {
        assertEquals("{\"state\":${IDLE_HOST.toJson()}}", HostCalls.dispatch(RefusingHost, "observe", "{}"))
        assertEquals("{}", HostCalls.dispatch(RefusingHost, "stop", "{}"))
        assertTrue(HostCalls.dispatch(RefusingHost, "start", "{}").contains("\"code\":\"NotWired\""))
        assertTrue(HostCalls.dispatch(RefusingHost, "reboot", "{}").contains("\"code\":\"UnknownOperation\""))
        val crashing = object : HostDelegate by RefusingHost {
            override fun observe(): HostState = throw IllegalStateException("binder died")
        }
        assertTrue(HostCalls.dispatch(crashing, "observe", "{}").contains("\"code\":\"HostFailed\""))
    }

    @Test
    fun withoutThePackagedLibraryTheBridgeDegradesInsteadOfCrashing() {
        val files = File("files")
        assertEquals(File(File(files, "v3"), "mimoxd.sock"), ControlPlaneBridge.socket(files))
        val result = ControlPlaneBridge.start(files, RefusingHost, epoch = 0)
        assertTrue(result.toString(), result is BridgeResult.Unavailable)
        assertTrue(ControlPlaneBridge.notifyVpnState(VpnGrant.REVOKED, epoch = 1) is BridgeResult.Unavailable)
        assertTrue(ControlPlaneBridge.notifyVpnState(VpnGrant.GRANTED, epoch = 2) is BridgeResult.Unavailable)
        assertNotNull((result as BridgeResult.Unavailable).reason)
    }
}

internal val IDLE_HOST =
    HostState(VpnGrant.UNKNOWN, null, ResourceState.OFF, ResourceState.OFF, ResourceState.OFF)

internal val HostState.allStopped: Boolean
    get() = vpnInterface == ResourceState.OFF &&
        foregroundService == ResourceState.OFF &&
        core == ResourceState.OFF

/** A host that runs nothing. */
private object RefusingHost : HostDelegate {
    private fun refuse(): Nothing =
        throw HostException("NotWired", "nothing runs here")

    override fun probe(request: String) = refuse()
    override fun setMode(request: String) = refuse()
    override fun validate(request: String) = refuse()
    override fun start(request: String) = refuse()
    override fun stop() = Unit
    override fun observe() = IDLE_HOST
}
