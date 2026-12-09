package io.github.seweratian.mimox.v3

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import java.util.concurrent.CountDownLatch
import java.util.concurrent.TimeUnit

/** V3-D3b: JVM unit tests for [V3AndroidHost] and [V3StartRequest] (no Robolectric). */
class V3AndroidHostTest {

    private class FakeV3Platform : V3Platform {
        var legacyActive = false
        var vpnPermission = true
        var defaultXray = "/data/app/lib/arm64/libxray.so"
        var validateError: String? = null
        var nextFd = 100
        var initialDns = "1.1.1.1,8.8.8.8"
        var establishReturnsNull = false
        var onEstablish: (() -> Unit)? = null
        var onPrepareCoreStart: (() -> Unit)? = null
        var onNativeStart: ((Int) -> String?)? = null
        var foregroundError: Exception? = null
        var networkCallbackError: Exception? = null
        var stopCoreError: RuntimeException? = null
        var leaveForegroundError: RuntimeException? = null
        var validateXrayError: String? = null
        var startXrayError: String? = null
        var xrayAlive = false

        val validatedCalls = mutableListOf<Triple<String, String, String>>()
        val validatedXrayCalls = mutableListOf<Pair<String, String>>()
        val startedXrayCalls = mutableListOf<Pair<String, String>>()
        val preparedSockets = mutableListOf<Pair<String, String>>()
        val startedFds = mutableListOf<Int>()
        val closedFds = mutableListOf<Int>()
        val stateChanges = mutableListOf<Boolean>()
        var nativeStops = 0
        var xrayStops = 0
        var enterForegroundCalls = 0
        var leaveForegroundCalls = 0
        var registerNetCalls = 0
        var unregisterNetCalls = 0

        override fun isLegacyActive(): Boolean = legacyActive
        override fun hasVpnPermission(): Boolean = vpnPermission
        override fun defaultXrayBinary(): String = defaultXray

        override fun nativeValidate(homeDir: String, configPath: String, xrayBin: String): String? {
            validatedCalls += Triple(homeDir, configPath, xrayBin)
            return validateError
        }

        override fun establishTun(configPath: String): V3EstablishedTun? {
            onEstablish?.invoke()
            if (establishReturnsNull) return null
            return V3EstablishedTun(fd = nextFd++, initialDns = initialDns)
        }

        override fun prepareCoreStart(controllerSocket: String, initialDns: String) {
            preparedSockets += controllerSocket to initialDns
            onPrepareCoreStart?.invoke()
        }

        override fun nativeStart(
            homeDir: String,
            configPath: String,
            tunFd: Int,
            controllerSocket: String,
            secret: String,
            xrayBin: String,
        ): String? {
            startedFds += tunFd
            return onNativeStart?.invoke(tunFd)
        }

        override fun nativeStop() {
            nativeStops++
            stopCoreError?.let { throw it }
        }

        override fun validateXray(xrayBin: String, xrayConfigPath: String): String? {
            validatedXrayCalls += xrayBin to xrayConfigPath
            return validateXrayError
        }

        override fun startXray(xrayBin: String, xrayConfigPath: String): String? {
            startedXrayCalls += xrayBin to xrayConfigPath
            if (startXrayError != null) return startXrayError
            xrayAlive = true
            return null
        }

        override fun stopXray() {
            xrayStops++
            xrayAlive = false
        }

        override fun isXrayAlive(): Boolean = xrayAlive

        override fun closeFd(fd: Int) {
            closedFds += fd
        }

        override fun enterForeground() {
            enterForegroundCalls++
            foregroundError?.let { throw it }
        }

        override fun leaveForeground() {
            leaveForegroundCalls++
            leaveForegroundError?.let { throw it }
        }

        override fun registerNetworkCallback() {
            registerNetCalls++
            networkCallbackError?.let { throw it }
        }

        override fun unregisterNetworkCallback() {
            unregisterNetCalls++
        }

        override fun onStateChanged(running: Boolean) {
            stateChanges += running
        }
    }

    private fun startJson(
        deploymentId: String = "dep-1",
        homeDir: String = "/data/files/v3/engine",
        configPath: String = "/data/files/v3/deployments/dep-1/mihomo.yaml",
        xrayPath: String? = null,
        controllerSocket: String = "/data/files/v3/run/dep-1.sock",
        secret: String = "a".repeat(64),
        grantEpoch: String = "0",
    ): String = buildString {
        append('{')
        append("\"deploymentId\":").append(V3Json.quote(deploymentId)).append(',')
        append("\"homeDir\":").append(V3Json.quote(homeDir)).append(',')
        append("\"configPath\":").append(V3Json.quote(configPath)).append(',')
        if (xrayPath != null) {
            append("\"xrayPath\":").append(V3Json.quote(xrayPath)).append(',')
        }
        append("\"controllerSocket\":").append(V3Json.quote(controllerSocket)).append(',')
        append("\"secret\":").append(V3Json.quote(secret)).append(',')
        append("\"grantEpoch\":").append(V3Json.quote(grantEpoch))
        append('}')
    }

    private fun assertHostError(expectedCode: String, block: () -> Unit): V3HostException {
        try {
            block()
            throw AssertionError("expected V3HostException($expectedCode)")
        } catch (e: V3HostException) {
            assertEquals(expectedCode, e.code)
            return e
        }
    }

    @Test
    fun parseStartRequestHandles64BitUnsignedEpochOptionalXrayAndEscapes() {
        val maxU64 = "18446744073709551615"
        val json = """
            {
              "deploymentId": "dep \"quoted\"",
              "homeDir": "/data/v3/engine",
              "configPath": "/data/v3/deployments/1/mihomo.yaml",
              "controllerSocket": "/data/v3/run/1.sock",
              "secret": "0123456789abcdef",
              "grantEpoch": "$maxU64",
              "extraFutureField": {"nested": [1, true, null]}
            }
        """.trimIndent()
        val req = V3StartRequest.parse(json)
        assertEquals("dep \"quoted\"", req.deploymentId)
        assertEquals("/data/v3/engine", req.homeDir)
        assertNull(req.xrayPath)
        assertEquals(ULong.MAX_VALUE, req.grantEpoch)

        val withXray = V3StartRequest.parse(startJson(xrayPath = "/data/v3/deployments/1/xray.json", grantEpoch = "42"))
        assertEquals("/data/v3/deployments/1/xray.json", withXray.xrayPath)
        assertEquals(42UL, withXray.grantEpoch)
    }

    @Test
    fun parseStartRequestRejectsMalformedOrInvalidFields() {
        assertHostError("InvalidRequest") { V3StartRequest.parse("not json") }
        assertHostError("InvalidRequest") { V3StartRequest.parse("{}") }
        assertHostError("InvalidRequest") { V3StartRequest.parse(startJson(grantEpoch = "-1")) }
        assertHostError("InvalidRequest") { V3StartRequest.parse(startJson(grantEpoch = "01")) }
        assertHostError("InvalidRequest") { V3StartRequest.parse(startJson(deploymentId = "")) }
    }

    @Test
    fun validateResolvesDefaultXrayBinaryAndMapsErrors() {
        val platform = FakeV3Platform()
        val host = V3AndroidHost(platform)

        // Empty xrayPath resolves to default libxray.so.
        host.validate(startJson(xrayPath = null))
        assertEquals(
            Triple("/data/files/v3/engine", "/data/files/v3/deployments/dep-1/mihomo.yaml", platform.defaultXray),
            platform.validatedCalls.last(),
        )

        // JSON config path does not override the executable path.
        host.validate(startJson(xrayPath = "/data/files/v3/deployments/dep-1/xray.json"))
        assertEquals(platform.defaultXray, platform.validatedCalls.last().third)

        // Explicit binary path is honored.
        host.validate(startJson(xrayPath = "/custom/libxray.so"))
        assertEquals("/custom/libxray.so", platform.validatedCalls.last().third)

        // Native validation error maps to ValidateFailed.
        platform.validateError = "yaml: line 3: invalid proxy"
        val ex = assertHostError("ValidateFailed") { host.validate(startJson()) }
        assertTrue(ex.message!!.contains("invalid proxy"))
    }

    @Test
    fun startWithoutVpnPermissionThrowsPermissionDeniedAndTouchesNothing() {
        val platform = FakeV3Platform().apply { vpnPermission = false }
        val host = V3AndroidHost(platform)

        assertHostError("PermissionDenied") { host.start(startJson()) }
        assertEquals(emptyList<Int>(), platform.startedFds)
        assertEquals(0, platform.enterForegroundCalls)
        assertTrue(host.observe().allStopped)
    }

    @Test
    fun startRefusesWhenLegacyCoreIsActive() {
        val platform = FakeV3Platform().apply { legacyActive = true }
        val host = V3AndroidHost(platform)

        assertHostError("LegacyCoreActive") { host.start(startJson()) }
        assertEquals(emptyList<Int>(), platform.startedFds)
        assertTrue(host.observe().allStopped)
    }

    @Test
    fun startEstablishesTunStartsCoreAndObservesAllThreeResourcesOn() {
        val platform = FakeV3Platform()
        val host = V3AndroidHost(platform)

        host.start(startJson(deploymentId = "dep-live"))
        assertEquals(listOf(100), platform.startedFds)
        assertEquals(listOf("/data/files/v3/run/dep-1.sock" to "1.1.1.1,8.8.8.8"), platform.preparedSockets)
        assertEquals(1, platform.enterForegroundCalls)
        assertEquals(1, platform.registerNetCalls)
        assertEquals(emptyList<Int>(), platform.closedFds)

        val st = host.observe()
        assertEquals(V3Grant.GRANTED, st.grant)
        assertEquals("dep-live", st.deploymentId)
        assertEquals(V3Resource.ON, st.vpnInterface)
        assertEquals(V3Resource.ON, st.foregroundService)
        assertEquals(V3Resource.ON, st.core)
        assertTrue(host.isActive())
        assertTrue(host.isCoreRunning())
    }

    @Test
    fun nativeStartFailureClosesFdOnceViaGateAndLeavesAllOff() {
        val platform = FakeV3Platform().apply {
            onNativeStart = { "mihomo refused config" }
        }
        val host = V3AndroidHost(platform)

        val ex = assertHostError("StartFailed") { host.start(startJson()) }
        assertTrue(ex.message!!.contains("mihomo refused config"))
        assertEquals(listOf(100), platform.closedFds)
        assertEquals(V3ReleasePath.REJECTED, host.gate.releases.single().path)
        assertEquals(0, platform.enterForegroundCalls)
        assertTrue(host.observe().allStopped)
        assertNull(host.observe().deploymentId)

        // Subsequent revoke must not double-close the fd.
        host.onRevoked()
        assertEquals(listOf(100), platform.closedFds)
    }

    @Test
    fun missingNativeLibraryClosesFdViaNotEnteredPath() {
        val platform = FakeV3Platform().apply {
            onNativeStart = { throw UnsatisfiedLinkError("libmimox_core.so missing") }
        }
        val host = V3AndroidHost(platform)

        assertHostError("StartFailed") { host.start(startJson()) }
        assertEquals(listOf(100), platform.closedFds)
        assertEquals(V3ReleasePath.NOT_ENTERED, host.gate.releases.single().path)
        assertTrue(host.observe().allStopped)
    }

    @Test
    fun revokeDuringEstablishClosesFdViaLatePathWithoutStartingCore() {
        val platform = FakeV3Platform()
        val host = V3AndroidHost(platform)
        platform.onEstablish = { host.onRevoked() }

        assertHostError("Revoked") { host.start(startJson()) }
        assertEquals(listOf(100), platform.closedFds)
        assertEquals(V3ReleasePath.LATE, host.gate.releases.single().path)
        assertEquals(emptyList<Int>(), platform.startedFds)
        assertEquals(0, platform.nativeStops)
        assertTrue(host.observe().allStopped)
        assertEquals(V3Grant.REVOKED, host.observe().grant)
    }

    @Test
    fun revokeAfterAdoptBeforeNativeStartClosesFdViaRevokedPath() {
        val platform = FakeV3Platform()
        val host = V3AndroidHost(platform)
        platform.onPrepareCoreStart = { host.onRevoked() }

        assertHostError("Revoked") { host.start(startJson()) }
        assertEquals(listOf(100), platform.closedFds)
        assertEquals(V3ReleasePath.REVOKED, host.gate.releases.single().path)
        assertEquals(emptyList<Int>(), platform.startedFds)
        assertTrue(host.observe().allStopped)
    }

    @Test
    fun concurrentRevokeDuringNativeStartStopsCoreWithoutDoubleClosingFd() {
        val platform = FakeV3Platform()
        val host = V3AndroidHost(platform)
        val entered = CountDownLatch(1)
        val release = CountDownLatch(1)
        platform.onNativeStart = {
            entered.countDown()
            assertTrue(release.await(5, TimeUnit.SECONDS))
            null
        }

        var caught: Throwable? = null
        val t = Thread {
            try {
                host.start(startJson())
            } catch (e: Throwable) {
                caught = e
            }
        }
        t.start()
        assertTrue(entered.await(5, TimeUnit.SECONDS))
        host.onRevoked()
        release.countDown()
        t.join(5_000)

        assertTrue("expected V3HostException(Revoked), got $caught", caught is V3HostException && (caught as V3HostException).code == "Revoked")
        assertEquals("native owns the fd; Kotlin must never close it", emptyList<Int>(), platform.closedFds)
        assertEquals("core must be stopped immediately", 1, platform.nativeStops)
        assertTrue(host.observe().allStopped)
        assertEquals(V3Grant.REVOKED, host.observe().grant)

        // Starts stay refused until onGranted().
        assertHostError("Revoked") { host.start(startJson()) }
        val granted = host.onGranted()
        platform.onNativeStart = null
        host.start(startJson(deploymentId = "dep-2", grantEpoch = granted.toString()))
        assertEquals("dep-2", host.observe().deploymentId)
        assertEquals(V3Resource.ON, host.observe().core)
    }

    /** Go's side of the epoch contract: drop anything older than already seen. */
    private class GoEpochs {
        var epoch = Long.MIN_VALUE
        var revoked = false
        fun deliver(grant: V3Grant, at: Long) {
            if (at < epoch) return
            epoch = at
            revoked = grant == V3Grant.REVOKED
        }
    }

    @Test
    fun aGrantQueuedBeforeARevocationNeverOverridesIt() {
        for (grantFirst in listOf(true, false)) {
            val host = V3AndroidHost(FakeV3Platform())
            // The grant event takes its epoch on arrival; its delivery to Go
            // waits on the worker while the system revokes consent.
            val granted = host.onGranted()
            val revoked = host.onRevoked()
            assertTrue(revoked > granted)
            val go = GoEpochs()
            val deliveries = listOf(V3Grant.GRANTED to granted, V3Grant.REVOKED to revoked)
            (if (grantFirst) deliveries else deliveries.reversed()).forEach { (g, e) -> go.deliver(g, e) }
            assertTrue("Go must end revoked (grant first = $grantFirst)", go.revoked)
            assertEquals(V3Grant.REVOKED, host.observe().grant)
            assertNull("no start is admitted after the revocation", host.gate.admit())
        }
    }

    @Test
    fun anIdleHostStillRevokesItsGrantWithoutTouchingTheControlPlane() {
        val host = V3AndroidHost(FakeV3Platform())
        host.onGranted()
        assertFalse(host.isActive())
        var released = 0
        val inUse = routeV3Revoke(host, controlPlaneStarted = false) { released++ }
        assertFalse(inUse)
        assertEquals("no JNI call for a control plane that never started", 0, released)
        assertEquals(V3Grant.REVOKED, host.observe().grant)
        assertNull(host.gate.admit())

        var epoch = -1L
        assertTrue(routeV3Revoke(host, controlPlaneStarted = true) { epoch = it })
        assertEquals(host.gate.current(), epoch)
        assertFalse(routeV3Revoke(null, controlPlaneStarted = true) { released++ })
        assertEquals(0, released)
    }

    @Test
    fun anOlderGrantRecordedLateDoesNotUndoARevocation() {
        val host = V3AndroidHost(FakeV3Platform())
        val granted = host.gate.grant() // a grant whose thread is descheduled here
        host.onRevoked()
        host.recordGrant(V3Grant.GRANTED, granted)
        assertEquals(V3Grant.REVOKED, host.observe().grant)
        val again = host.onGranted()
        assertEquals(V3Grant.GRANTED, host.observe().grant)
        host.recordGrant(V3Grant.REVOKED, again - 1)
        assertEquals("an older revocation cannot undo a newer grant", V3Grant.GRANTED, host.observe().grant)
    }

    @Test
    fun aStartIssuedUnderAnOlderGrantIsRefusedBeforeAnyResource() {
        val platform = FakeV3Platform()
        val host = V3AndroidHost(platform)
        host.start(startJson(grantEpoch = host.gate.current().toString()))
        host.stop()

        // Revoked and granted again; Go's start request still names the old epoch.
        val old = host.gate.current()
        assertEquals(old + 1, host.onRevoked())
        val granted = host.onGranted()
        assertEquals(old + 2, granted)
        val started = platform.startedFds.size
        val sockets = platform.preparedSockets.size
        assertHostError("StaleGrantEpoch") { host.start(startJson(grantEpoch = old.toString())) }
        assertEquals("a stale start must not reach the core", started, platform.startedFds.size)
        assertEquals(sockets, platform.preparedSockets.size)
        assertTrue(host.observe().allStopped)

        host.start(startJson(deploymentId = "dep-3", grantEpoch = granted.toString()))
        assertEquals("dep-3", host.observe().deploymentId)
    }

    @Test
    fun foregroundFailureCleansUpCoreBeforeThrowing() {
        val platform = FakeV3Platform().apply {
            foregroundError = IllegalStateException("FGS start not allowed")
        }
        val host = V3AndroidHost(platform)

        assertHostError("ForegroundFailed") { host.start(startJson()) }
        assertEquals(1, platform.nativeStops)
        assertEquals(1, platform.leaveForegroundCalls)
        assertEquals(emptyList<Int>(), platform.closedFds)
        assertTrue(host.observe().allStopped)
    }

    @Test
    fun stopIsIdempotentAndResetsAllThreeResourcesOff() {
        val platform = FakeV3Platform()
        val host = V3AndroidHost(platform)

        // Stopping while already idle is a safe no-op.
        host.stop()
        assertEquals(0, platform.nativeStops)
        assertEquals(0, platform.leaveForegroundCalls)
        assertTrue(host.observe().allStopped)

        host.start(startJson())
        assertFalse(host.observe().allStopped)

        host.stop()
        assertEquals(1, platform.nativeStops)
        assertEquals(1, platform.leaveForegroundCalls)
        assertTrue(platform.unregisterNetCalls >= 1)
        assertTrue(host.observe().allStopped)
        assertNull(host.observe().deploymentId)

        // Second stop is a no-op.
        host.stop()
        assertEquals(1, platform.nativeStops)
        assertEquals(1, platform.leaveForegroundCalls)
    }

    @Test
    fun partialStopLeavesUnconfirmedResourceUnknown() {
        val platform = FakeV3Platform()
        val host = V3AndroidHost(platform)
        host.start(startJson())

        platform.leaveForegroundError = RuntimeException("foreground error")
        assertHostError("StopFailed") { host.stop() }
        val st = host.observe()
        assertEquals(V3Resource.OFF, st.core)
        assertEquals(V3Resource.OFF, st.vpnInterface)
        assertEquals(V3Resource.UNKNOWN, st.foregroundService)
        assertFalse(st.allStopped)

        // Retry succeeds once foreground error clears.
        platform.leaveForegroundError = null
        host.stop()
        assertTrue(host.observe().allStopped)
    }

    @Test
    fun pureMihomoDeploymentNeverTouchesXrayChildLifecycle() {
        val platform = FakeV3Platform()
        val host = V3AndroidHost(platform)

        host.validate(startJson(xrayPath = null))
        host.start(startJson(xrayPath = null))
        assertEquals(emptyList<Pair<String, String>>(), platform.validatedXrayCalls)
        assertEquals(emptyList<Pair<String, String>>(), platform.startedXrayCalls)
        assertEquals(0, platform.xrayStops)
        assertEquals(V3Resource.ON, host.observe().core)

        host.stop()
        assertEquals(0, platform.xrayStops)
    }

    @Test
    fun xrayDeploymentValidatesStartsObservesCrashAndCleansUp() {
        val platform = FakeV3Platform()
        val host = V3AndroidHost(platform)
        val req = startJson(xrayPath = "/data/files/v3/deployments/dep-1/xray.json")

        // Missing libxray.so throws XrayMissing on both validate and start.
        platform.defaultXray = ""
        assertHostError("XrayMissing") { host.validate(req) }
        assertHostError("XrayMissing") { host.start(req) }
        assertEquals(emptyList<Pair<String, String>>(), platform.validatedXrayCalls)

        // With libxray.so present: validate runs xray -test before nativeValidate.
        platform.defaultXray = "/data/app/lib/arm64/libxray.so"
        platform.validateXrayError = "bad outbound"
        val valErr = assertHostError("ValidateFailed") { host.validate(req) }
        assertTrue(valErr.message!!.contains("bad outbound"))
        assertEquals(0, platform.validatedCalls.size)

        platform.validateXrayError = null
        host.validate(req)
        assertEquals(listOf("/data/app/lib/arm64/libxray.so" to "/data/files/v3/deployments/dep-1/xray.json"), platform.validatedXrayCalls.takeLast(1))
        assertEquals(1, platform.validatedCalls.size)

        // Start launches Xray then TUN & nativeStart; observe reflects Xray liveness.
        host.start(req)
        assertEquals(1, platform.startedXrayCalls.size)
        assertEquals(V3Resource.ON, host.observe().core)

        // Unexpected Xray crash must not falsely report core ON.
        platform.xrayAlive = false
        assertEquals(V3Resource.UNKNOWN, host.observe().core)

        // Stop cleans up both core and Xray.
        host.stop()
        assertEquals(1, platform.nativeStops)
        assertEquals(1, platform.xrayStops)
        assertTrue(host.observe().allStopped)
    }

    @Test
    fun xrayChildIsStoppedWhenNativeStartFailsOrRevokes() {
        val platform = FakeV3Platform().apply {
            onNativeStart = { "mihomo refused config" }
        }
        val host = V3AndroidHost(platform)
        val req = startJson(xrayPath = "/data/files/v3/deployments/dep-1/xray.json")

        assertHostError("StartFailed") { host.start(req) }
        assertEquals(1, platform.startedXrayCalls.size)
        assertEquals(1, platform.xrayStops)
        assertFalse(platform.xrayAlive)
        assertTrue(host.observe().allStopped)

        // Revoke during establishTun also terminates the started Xray sidecar.
        platform.onNativeStart = null
        platform.onEstablish = { host.onRevoked() }
        assertHostError("Revoked") { host.start(req) }
        assertEquals(2, platform.startedXrayCalls.size)
        assertEquals(2, platform.xrayStops)
        assertFalse(platform.xrayAlive)
    }

    @Test
    fun v3TileActionStopUsesControlPlaneAndFallsBackOnlyOnError() {
        var fallbackCalls = 0
        routeV3ActionStop(
            requestControlPlaneStop = { V3BridgeResult.Ok },
            fallbackLocalStop = { fallbackCalls++ },
        )
        assertEquals(0, fallbackCalls)

        routeV3ActionStop(
            requestControlPlaneStop = { V3BridgeResult.Unavailable("missing .so") },
            fallbackLocalStop = { fallbackCalls++ },
        )
        assertEquals(1, fallbackCalls)

        routeV3ActionStop(
            requestControlPlaneStop = { V3BridgeResult.Failed("timeout") },
            fallbackLocalStop = { fallbackCalls++ },
        )
        assertEquals(2, fallbackCalls)

        routeV3ActionStop(
            requestControlPlaneStop = { throw IllegalStateException("bridge crashed") },
            fallbackLocalStop = { fallbackCalls++ },
        )
        assertEquals(3, fallbackCalls)
    }

    @Test
    fun nativeStartThatThrowsForceStopsCoreAndXrayWithoutClosingTheFd() {
        for (thrown in listOf<Throwable>(RuntimeException("go panic"), StackOverflowError("jni"))) {
            val platform = FakeV3Platform().apply { onNativeStart = { throw thrown } }
            val host = V3AndroidHost(platform)

            val ex = assertHostError("StartFailed") {
                host.start(startJson(xrayPath = "/data/files/v3/deployments/dep-1/xray.json"))
            }
            assertTrue(ex.message!!.contains(thrown.message!!))
            assertEquals(0, host.gate.pendingLeases)
            // The core is stopped (it owns the fd if it took it); Kotlin closes nothing.
            assertEquals(1, platform.nativeStops)
            assertEquals(emptyList<Int>(), platform.closedFds)
            assertEquals(1, platform.xrayStops)
            assertFalse(platform.xrayAlive)
            assertEquals(0, platform.enterForegroundCalls)
            val state = host.observe()
            assertTrue("$state", state.allStopped)
            assertNull(state.deploymentId)
            assertFalse(host.isActive())

            host.onRevoked()
            assertEquals(emptyList<Int>(), platform.closedFds)
        }
    }

    @Test
    fun aFailedCleanupAfterANativeThrowIsReportedNotHidden() {
        val platform = FakeV3Platform().apply {
            onNativeStart = { throw IllegalStateException("go panic") }
            stopCoreError = RuntimeException("core still running")
        }
        val host = V3AndroidHost(platform)
        val ex = assertHostError("StartFailed") { host.start(startJson()) }
        assertTrue(ex.message!!.contains("core still running"))
        assertEquals(V3Resource.UNKNOWN, host.observe().core)
    }
}
