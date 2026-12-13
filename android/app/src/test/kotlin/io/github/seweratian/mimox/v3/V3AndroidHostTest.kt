package io.github.seweratian.mimox.v3

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import io.github.seweratian.mimox.core.ResourceStopState
import io.github.seweratian.mimox.core.VpnLifecycleGuard
import io.github.seweratian.mimox.core.VpnOwner
import io.github.seweratian.mimox.core.VpnOwnership
import org.junit.Test
import java.util.concurrent.CountDownLatch
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicInteger

/** V3-D3b: JVM unit tests for [V3AndroidHost] and [V3StartRequest] (no Robolectric). */
class V3AndroidHostTest {

    private class FakeV3Platform : V3Platform {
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
        var stopXrayError: RuntimeException? = null
        var unregisterNetworkError: RuntimeException? = null
        @Volatile var xrayAlive = false

        /** Resource calls running right now, and the most ever at once. */
        val inFlight = AtomicInteger()
        val maxInFlight = AtomicInteger()

        private fun <T> track(block: () -> T): T {
            maxInFlight.accumulateAndGet(inFlight.incrementAndGet(), ::maxOf)
            try {
                return block()
            } finally {
                inFlight.decrementAndGet()
            }
        }

        val validatedCalls = mutableListOf<Triple<String, String, String>>()
        val validatedXrayCalls = mutableListOf<Pair<String, String>>()
        val startedXrayCalls = mutableListOf<Pair<String, String>>()
        val preparedSockets = mutableListOf<Pair<String, String>>()
        val startedFds = mutableListOf<Int>()
        val closedFds = mutableListOf<Int>()
        val stateChanges: MutableList<Boolean> = java.util.Collections.synchronizedList(mutableListOf())
        @Volatile var nativeStops = 0
        @Volatile var xrayStops = 0
        @Volatile var enterForegroundCalls = 0
        @Volatile var leaveForegroundCalls = 0
        @Volatile var registerNetCalls = 0
        @Volatile var unregisterNetCalls = 0

        override fun hasVpnPermission(): Boolean = vpnPermission
        override fun defaultXrayBinary(): String = defaultXray

        var appliedMode: String? = null
        override fun nativeSetMode(mode: String): String? {
            appliedMode = mode
            return null
        }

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
            return track { onNativeStart?.invoke(tunFd) }
        }

        override fun nativeStop(): Unit = track {
            nativeStops++
            stopCoreError?.let { throw it }
        }

        override fun validateXray(xrayBin: String, xrayConfigPath: String): String? {
            validatedXrayCalls += xrayBin to xrayConfigPath
            return validateXrayError
        }

        override fun startXray(xrayBin: String, xrayConfigPath: String): String? = track {
            startedXrayCalls += xrayBin to xrayConfigPath
            if (startXrayError != null) return@track startXrayError
            xrayAlive = true
            null
        }

        override fun stopXray(): Unit = track {
            xrayStops++
            stopXrayError?.let { throw it }
            xrayAlive = false
        }

        override fun isXrayAlive(): Boolean = xrayAlive

        override fun closeFd(fd: Int) {
            closedFds += fd
        }

        override fun enterForeground(): Unit = track {
            enterForegroundCalls++
            foregroundError?.let { throw it }
        }

        override fun leaveForeground(): Unit = track {
            leaveForegroundCalls++
            leaveForegroundError?.let { throw it }
        }

        override fun registerNetworkCallback(): Unit = track {
            registerNetCalls++
            networkCallbackError?.let { throw it }
        }

        override fun unregisterNetworkCallback(): Unit = track {
            unregisterNetCalls++
            unregisterNetworkError?.let { throw it }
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
        val platform = FakeV3Platform()
        val ownership = VpnOwnership().apply { assertTrue(claimLegacy()) }
        var established = 0
        platform.onEstablish = { established++ }
        val host = V3AndroidHost(platform, ownership)

        assertHostError("LegacyCoreActive") { host.start(startJson()) }
        assertEquals(0, established)
        assertEquals(emptyList<Int>(), platform.startedFds)
        assertTrue(host.observe().allStopped)
        // The refusal leaves the legacy claim alone.
        assertEquals(VpnOwner.LEGACY_STARTING, ownership.owner)
    }

    @Test
    fun startEstablishesTunStartsCoreAndObservesAllThreeResourcesOn() {
        val platform = FakeV3Platform()
        val host = V3AndroidHost(platform)

        host.start(startJson(deploymentId = "dep-live"))
        val stale = V3HostCalls.dispatch(host, "setMode", """{"deploymentId":"old","mode":"direct"}""")
        assertTrue(stale.contains("RuntimeChanged"))
        assertEquals(null, platform.appliedMode)
        assertEquals("{}", V3HostCalls.dispatch(host, "setMode", """{"deploymentId":"dep-live","mode":"global"}"""))
        assertEquals("global", platform.appliedMode)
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

    // --- V3-F4b: one lifecycle operation at a time, and a destroyed host stays down ---

    /** A start blocked in nativeStart until [release]; [entered] once it is there. */
    private class BlockedStart(val host: V3AndroidHost, platform: FakeV3Platform, request: String) {
        val entered = CountDownLatch(1)
        val release = CountDownLatch(1)
        @Volatile var error: Throwable? = null
        val thread: Thread

        init {
            platform.onNativeStart = {
                entered.countDown()
                assertTrue(release.await(5, TimeUnit.SECONDS))
                null
            }
            thread = Thread {
                try {
                    host.start(request)
                } catch (e: Throwable) {
                    error = e
                }
            }
            thread.start()
            assertTrue(entered.await(5, TimeUnit.SECONDS))
        }

        fun finish(): Throwable? {
            release.countDown()
            thread.join(5_000)
            assertFalse("start never returned", thread.isAlive)
            return error
        }
    }

    private fun background(block: () -> Unit): Thread = Thread {
        runCatching(block)
    }.also { it.start() }

    /** [t] is still waiting after a short while: it did not run past the start. */
    private fun assertWaiting(t: Thread) {
        t.join(150)
        assertTrue("$t ran while nativeStart was in flight", t.isAlive)
    }

    @Test
    fun aStopDuringABlockedNativeStartWaitsAndNeverOverlapsIt() {
        val platform = FakeV3Platform()
        val host = V3AndroidHost(platform)
        val start = BlockedStart(host, platform, startJson())
        val stop = background { host.stop() }
        assertWaiting(stop)
        assertEquals("nativeStop ran beside nativeStart", 0, platform.nativeStops)

        assertNull(start.finish())
        stop.join(5_000)
        assertEquals(1, platform.maxInFlight.get())
        assertEquals(1, platform.nativeStops)
        assertTrue(host.observe().allStopped)
        assertEquals(1, platform.unregisterNetCalls)
    }

    @Test
    fun aDestroyDuringABlockedNativeStartKeepsTheServiceDown() {
        val platform = FakeV3Platform()
        val host = V3AndroidHost(platform)
        val start = BlockedStart(host, platform, startJson())

        // onDestroy on the main thread: the fence returns at once.
        val fenced = Thread { host.markDestroyed() }.also { it.start() }
        fenced.join(1_000)
        assertFalse("markDestroyed blocked on the start", fenced.isAlive)
        val destroy = background { host.destroy() }
        assertWaiting(destroy)

        val error = start.finish()
        destroy.join(5_000)
        assertTrue("expected HostDestroyed, got $error", (error as? V3HostException)?.code == "HostDestroyed")
        assertEquals("a late start entered the foreground", 0, platform.enterForegroundCalls)
        assertEquals("a late start registered the network callback", 0, platform.registerNetCalls)
        assertEquals("the core is stopped once, by the start that saw the fence", 1, platform.nativeStops)
        assertEquals("native owns the fd; Kotlin never closes it", emptyList<Int>(), platform.closedFds)
        assertTrue(host.observe().allStopped)
        assertEquals(1, platform.maxInFlight.get())
    }

    @Test
    fun aRevocationDuringABlockedNativeStartReleasesOnceWithoutClosingTheFd() {
        val platform = FakeV3Platform()
        val host = V3AndroidHost(platform)
        val start = BlockedStart(host, platform, startJson())
        // onRevoke: the Binder thread fences, the worker releases.
        host.onRevoked()
        val release = background { host.stop() }
        assertWaiting(release)

        val error = start.finish()
        release.join(5_000)
        assertEquals("Revoked", (error as? V3HostException)?.code)
        assertEquals(emptyList<Int>(), platform.closedFds)
        assertEquals(1, platform.nativeStops)
        assertTrue(host.observe().allStopped)
        assertEquals(1, platform.maxInFlight.get())
    }

    @Test
    fun stopDestroyAndRevokeArrivingTogetherNeverOverlapNativeCalls() {
        val platform = FakeV3Platform()
        val host = V3AndroidHost(platform)
        val start = BlockedStart(host, platform, startJson())
        val ops = listOf(
            background { host.stop() },
            background { host.onRevoked(); host.stop() },
            background { host.markDestroyed(); host.destroy() },
            background { host.stop() },
        )
        ops.forEach(::assertWaiting)

        val error = start.finish()
        ops.forEach { it.join(5_000) }
        assertTrue((error as? V3HostException)?.code in setOf("Revoked", "HostDestroyed"))
        assertEquals("resource calls overlapped", 1, platform.maxInFlight.get())
        assertEquals("the core was stopped more than once", 1, platform.nativeStops)
        assertEquals(0, platform.enterForegroundCalls)
        assertTrue(host.observe().allStopped)
    }

    @Test
    fun aDestroyedHostRefusesEveryLaterStart() {
        val platform = FakeV3Platform()
        val host = V3AndroidHost(platform)
        host.destroy()
        val xray = startJson(xrayPath = "/data/files/v3/deployments/dep-1/xray.json")
        assertHostError("HostDestroyed") { host.start(xray) }
        // A grant after onDestroy does not reopen the gate.
        val epoch = host.onGranted()
        assertHostError("HostDestroyed") { host.start(startJson(grantEpoch = epoch.toString())) }
        assertEquals("no TUN was established", 100, platform.nextFd)
        assertEquals(emptyList<Pair<String, String>>(), platform.startedXrayCalls)
        assertEquals(emptyList<Int>(), platform.startedFds)
        assertTrue(host.observe().allStopped)
    }

    @Test
    fun aNetworkCallbackThatCannotBeUnregisteredIsReported() {
        val platform = FakeV3Platform()
        val host = V3AndroidHost(platform)
        host.start(startJson())
        platform.unregisterNetworkError = RuntimeException("callback busy")
        val ex = assertHostError("StopFailed") { host.stop() }
        assertTrue(ex.message!!.contains("unregister network callback: callback busy"))
        // Everything else stopped; the callback is still registered, so the
        // next stop tries again and settles everything.
        assertTrue(host.observe().allStopped)
        platform.unregisterNetworkError = null
        host.stop()
        assertEquals(2, platform.unregisterNetCalls)
        assertTrue(host.observe().allStopped)
        host.stop()
        assertEquals("unregistered only while registered", 2, platform.unregisterNetCalls)
    }

    @Test
    fun aNetworkCallbackTheSystemRefusesUndoesTheStart() {
        val platform = FakeV3Platform().apply {
            networkCallbackError = IllegalStateException("too many callbacks")
        }
        val host = V3AndroidHost(platform)
        val ex = assertHostError("NetworkCallbackFailed") {
            host.start(startJson(xrayPath = "/data/files/v3/deployments/dep-1/xray.json"))
        }
        assertTrue(ex.message!!.contains("too many callbacks"))
        assertEquals(1, platform.nativeStops)
        assertEquals(1, platform.xrayStops)
        assertEquals(1, platform.leaveForegroundCalls)
        assertEquals("a callback the system never took is not unregistered", 0, platform.unregisterNetCalls)
        assertTrue(host.observe().allStopped)
        // Nothing is left to retry: a later stop touches nothing.
        host.stop()
        assertEquals(1, platform.nativeStops)
        assertEquals(0, platform.unregisterNetCalls)
    }

    @Test
    fun anXrayThatCannotBeStoppedAfterAFailedStartReadsUnknown() {
        val platform = FakeV3Platform().apply {
            establishReturnsNull = true
            stopXrayError = RuntimeException("xray will not exit")
        }
        val host = V3AndroidHost(platform)
        val ex = assertHostError("VpnEstablishFailed") {
            host.start(startJson(xrayPath = "/data/files/v3/deployments/dep-1/xray.json"))
        }
        assertTrue(ex.message!!.contains("stop xray: xray will not exit"))
        assertEquals(V3Resource.UNKNOWN, host.observe().core)
        assertFalse(host.observe().allStopped)
        // Once Xray exits, a stop settles everything.
        platform.stopXrayError = null
        host.stop()
        assertTrue(host.observe().allStopped)
    }

    @Test
    fun aFailedPrepareStopsBeforeTheNativeStartAndClosesTheTun() {
        val platform = FakeV3Platform().apply {
            onPrepareCoreStart = { throw IllegalStateException("controller socket in use") }
        }
        val host = V3AndroidHost(platform)
        val ex = assertHostError("PrepareFailed") { host.start(startJson()) }
        assertTrue(ex.message!!.contains("controller socket in use"))
        assertEquals("the core never started", emptyList<Int>(), platform.startedFds)
        assertEquals("the TUN went back to Kotlin and was closed", listOf(100), platform.closedFds)
        assertEquals(V3ReleasePath.NOT_ENTERED, host.gate.releases.single().path)
        assertTrue(host.observe().allStopped)
    }

    // --- V3-R2 audit: one VPN owner for legacy and V3 (P1-01) ---

    @Test
    fun legacyAndV3RacingForTheVpnNeverBothReachEstablish() {
        var legacyWins = 0
        var v3Wins = 0
        repeat(400) {
            val ownership = VpnOwnership()
            val platform = FakeV3Platform()
            val establishes = AtomicInteger()
            platform.onEstablish = { establishes.incrementAndGet() }
            val host = V3AndroidHost(platform, ownership)
            val ready = CountDownLatch(2)
            val go = CountDownLatch(1)
            var legacyWon = false
            var v3Error: V3HostException? = null // read after join()
            val legacy = Thread {
                ready.countDown()
                go.await()
                // The legacy path's claim, right before its establish().
                if (ownership.claimLegacy()) {
                    establishes.incrementAndGet()
                    legacyWon = true
                }
            }
            val v3 = Thread {
                ready.countDown()
                go.await()
                try {
                    host.start(startJson())
                } catch (e: V3HostException) {
                    v3Error = e
                }
            }
            legacy.start()
            v3.start()
            assertTrue(ready.await(5, TimeUnit.SECONDS))
            go.countDown()
            legacy.join(5_000)
            v3.join(5_000)

            assertEquals(1, establishes.get())
            if (legacyWon) {
                legacyWins++
                assertEquals("LegacyCoreActive", v3Error?.code)
                assertEquals(VpnOwner.LEGACY_STARTING, ownership.owner)
                assertTrue(platform.startedFds.isEmpty())
                assertTrue(host.observe().allStopped)
            } else {
                v3Wins++
                assertNull(v3Error)
                assertEquals(VpnOwner.V3_RUNNING, ownership.owner)
                assertTrue(host.isActive())
            }
        }
        assertEquals(400, legacyWins + v3Wins)
    }

    @Test
    fun aFailedOrStoppedOwnerHandsTheVpnToTheOtherPath() {
        val ownership = VpnOwnership()
        val platform = FakeV3Platform()
        val host = V3AndroidHost(platform, ownership)

        // V3 fails late: everything is undone and the slot is free again.
        platform.foregroundError = RuntimeException("no foreground")
        assertHostError("ForegroundFailed") { host.start(startJson()) }
        assertFalse(host.isActive())
        assertEquals(VpnOwner.NONE, ownership.owner)

        // Legacy takes it; V3 is refused; legacy's release frees it.
        assertTrue(ownership.claimLegacy())
        assertTrue(ownership.legacyRunning())
        platform.foregroundError = null
        assertHostError("LegacyCoreActive") { host.start(startJson()) }
        assertFalse(ownership.releaseV3())
        assertEquals(VpnOwner.LEGACY_RUNNING, ownership.owner)
        assertTrue(ownership.releaseLegacy())

        // V3 runs; legacy cannot claim nor release it; stop frees it.
        host.start(startJson())
        assertEquals(VpnOwner.V3_RUNNING, ownership.owner)
        assertFalse(ownership.claimLegacy())
        assertFalse(ownership.releaseLegacy())
        host.stop()
        assertEquals(VpnOwner.NONE, ownership.owner)
        assertTrue(ownership.claimLegacy())
    }

    @Test
    fun destroyGivesTheVpnBackEvenWhenAResourceIsLeft() {
        val ownership = VpnOwnership()
        val platform = FakeV3Platform()
        val host = V3AndroidHost(platform, ownership)
        host.start(startJson())
        platform.stopCoreError = RuntimeException("core stuck")
        assertHostError("StopFailed") { host.destroy() }
        assertEquals(VpnOwner.NONE, ownership.owner)
    }

    // --- V3-R2 audit: a failed stop is not reported as stopped (P2-04) ---

    private fun assertFailedStopStaysStoppable(
        xray: Boolean,
        inject: FakeV3Platform.() -> Unit,
        clear: FakeV3Platform.() -> Unit,
    ) {
        val ownership = VpnOwnership()
        val platform = FakeV3Platform()
        val host = V3AndroidHost(platform, ownership)
        host.start(startJson(xrayPath = if (xray) "/data/files/v3/deployments/dep-1/xray.json" else null))
        assertEquals(listOf(true), platform.stateChanges.toList())

        platform.inject()
        assertHostError("StopFailed") { host.stop() }
        assertTrue(host.isActive())
        assertFalse(platform.stateChanges.contains(false))
        assertEquals(VpnOwner.V3_RUNNING, ownership.owner)

        // Still failing: a second stop retries and keeps it stoppable.
        assertHostError("StopFailed") { host.stop() }
        assertTrue(host.isActive())
        assertFalse(platform.stateChanges.contains(false))

        platform.clear()
        host.stop()
        assertFalse(host.isActive())
        assertTrue(host.observe().allStopped)
        assertEquals(false, platform.stateChanges.last())
        assertEquals(VpnOwner.NONE, ownership.owner)
    }

    @Test
    fun aFailedCoreStopStaysStoppableUntilARetrySucceeds() = assertFailedStopStaysStoppable(
        xray = false,
        inject = { stopCoreError = RuntimeException("core still running") },
        clear = { stopCoreError = null },
    )

    @Test
    fun aFailedXrayStopStaysStoppableUntilARetrySucceeds() = assertFailedStopStaysStoppable(
        xray = true,
        inject = { stopXrayError = RuntimeException("xray will not exit") },
        clear = { stopXrayError = null },
    )

    @Test
    fun aFailedForegroundExitStaysStoppableUntilARetrySucceeds() = assertFailedStopStaysStoppable(
        xray = false,
        inject = { leaveForegroundError = RuntimeException("foreground stuck") },
        clear = { leaveForegroundError = null },
    )

    // --- V3-R2 audit: bounded JSON (P2-02) ---

    @Test
    fun deeplyNestedJsonIsRefusedNotAStackOverflow() {
        val arrays = "{\"a\":" + "[".repeat(100) + "]".repeat(100) + "}"
        val objects = "{\"a\":".repeat(100) + "1" + "}".repeat(100)
        assertHostError("InvalidRequest") { V3JsonObject.parse(arrays) }
        assertHostError("InvalidRequest") { V3JsonObject.parse(objects) }
        // Within the limit still parses.
        val ok = "{\"a\":".repeat(V3JsonObject.MAX_DEPTH) + "1" + "}".repeat(V3JsonObject.MAX_DEPTH)
        V3JsonObject.parse(ok)
    }

    @Test
    fun aLegacyStopLeftUnknownRefusesV3UntilItReallyStops() {
        val ownership = VpnOwnership()
        assertTrue(ownership.claimLegacy())
        assertTrue(ownership.legacyRunning())
        val platform = FakeV3Platform()
        var established = 0
        platform.onEstablish = { established++ }
        val host = V3AndroidHost(platform, ownership)

        // nativeStop failed, then the service was destroyed: the claim stays.
        val unknown = ResourceStopState.UNKNOWN
        assertFalse(VpnLifecycleGuard.releaseLegacyIfStopped(ownership, unknown, unknown))
        assertHostError("LegacyCoreActive") { host.start(startJson()) }
        assertEquals(0, established)

        val stopped = ResourceStopState.STOPPED
        assertTrue(VpnLifecycleGuard.releaseLegacyIfStopped(ownership, stopped, stopped))
        host.start(startJson())
        assertEquals(1, established)
        assertEquals(VpnOwner.V3_RUNNING, ownership.owner)
    }
}
