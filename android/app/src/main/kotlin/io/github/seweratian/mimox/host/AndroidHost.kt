package io.github.seweratian.mimox.host

import io.github.seweratian.mimox.core.VpnOwnership

/**
 * Decoded Go `androidhost.StartRequest` payload sent over JNI.
 *
 * `grantEpoch` is an unsigned 64-bit integer serialized as a decimal string
 * (`json:"grantEpoch,string"`). `xrayPath` is omitted when the deployment has
 * no Xray config.
 */
data class StartRequest(
    val deploymentId: String,
    val homeDir: String,
    val configPath: String,
    val xrayPath: String?,
    val controllerSocket: String,
    val secret: String,
    val grantEpoch: ULong,
) {
    companion object {
        fun parse(json: String): StartRequest {
            val obj = JsonObject.parse(json)
            fun required(name: String): String {
                val value = obj.string(name)
                if (value.isNullOrBlank()) {
                    throw HostException("InvalidRequest", "missing required field '$name'")
                }
                return value
            }
            val rawEpoch = obj.string("grantEpoch")
                ?: throw HostException("InvalidRequest", "missing required field 'grantEpoch'")
            val grantEpoch = parseUnsignedDecimal(rawEpoch)
                ?: throw HostException("InvalidRequest", "invalid grantEpoch '$rawEpoch'")
            val xrayPath = obj.string("xrayPath")?.takeIf { it.isNotBlank() }
            return StartRequest(
                deploymentId = required("deploymentId"),
                homeDir = required("homeDir"),
                configPath = required("configPath"),
                xrayPath = xrayPath,
                controllerSocket = required("controllerSocket"),
                secret = required("secret"),
                grantEpoch = grantEpoch,
            )
        }

        private fun parseUnsignedDecimal(raw: String): ULong? {
            if (raw.isEmpty()) return null
            if (raw.length > 1 && raw[0] == '0') return null
            if (raw.any { it !in '0'..'9' }) return null
            return raw.toULongOrNull()
        }
    }
}

/** Established TUN descriptor and initial underlying DNS snapshot. */
data class EstablishedTun(
    val fd: Int,
    val initialDns: String,
)

/**
 * Narrow platform boundary implemented by `CoreVpnService` in the `:core`
 * process and faked in JVM unit tests without Android framework classes.
 */
interface HostPlatform {
    fun hasVpnPermission(): Boolean
    fun defaultXrayBinary(): String
    /** [user] and [password] are the account of the test's own Xray on [port]. */
    fun probe(input: String, output: String, xray: String, port: Int, user: String, password: String) {
        throw HostException("NotWired", "probe unavailable")
    }
    fun nativeSetMode(mode: String): String?
    fun nativeValidate(homeDir: String, configPath: String): String?
    fun establishTun(configPath: String): EstablishedTun?
    fun prepareCoreStart(controllerSocket: String, initialDns: String)
    fun nativeStart(
        homeDir: String,
        configPath: String,
        tunFd: Int,
        controllerSocket: String,
        secret: String,
    ): String?

    fun nativeStop()
    fun validateXray(xrayBin: String, xrayConfigPath: String): String? = null
    fun startXray(xrayBin: String, xrayConfigPath: String): String? = null
    fun stopXray() {}
    fun isXrayAlive(): Boolean = false
    fun closeFd(fd: Int)
    fun enterForeground()
    fun leaveForeground()
    fun registerNetworkCallback()
    fun unregisterNetworkCallback()
    fun onStateChanged(running: Boolean) {}
}

/**
 * Android `:core` host implementation of [HostDelegate].
 *
 * Enforces that a revocation wins via [VpnGate], tells the rest of `:core`
 * it holds the VPN through [VpnOwnership] (claimed before anything starts,
 * given back only once nothing is left), full resource cleanup on partial
 * startup failures, and independent three-resource readback ([observe]).
 *
 * Threading: Go calls [validate], [start], [stop] and [observe] synchronously
 * from Go threads; [onRevoked] may arrive concurrently on an Android Binder
 * thread and [markDestroyed] on the main thread. Nothing here calls back into
 * [ControlPlaneBridge].
 *
 * Two locks. [lifecycleLock] is held by [start], [stop] and [destroy] for the
 * whole operation, so only one of them ever touches the native core, Xray,
 * the foreground service or the network callback: a stop that arrives while
 * nativeStart blocks waits for it, then finds what the start left. [stateLock]
 * only guards the fields [observe] reads and is never held across a platform
 * call. [onRevoked] and [markDestroyed] take neither lock for long: they fence
 * the gate, which every start checks after each step.
 */
class AndroidHost(
    private val platform: HostPlatform,
    /** Read by the tiles and the card in `:core`. */
    private val ownership: VpnOwnership = VpnOwnership(),
) : HostDelegate {

    val gate = VpnGate { fd -> platform.closeFd(fd) }

    private val lifecycleLock = Any()
    private val stateLock = Any()
    private var grant: VpnGrant = VpnGrant.UNKNOWN
    /** The gate epoch [grant] was recorded under; an older event never overwrites it. */
    private var grantEpoch = Long.MIN_VALUE
    private var deploymentId: String? = null
    private var vpnInterface: ResourceState = ResourceState.OFF
    private var foregroundService: ResourceState = ResourceState.OFF
    private var core: ResourceState = ResourceState.OFF
    private var xrayRequired: Boolean = false
    private var xrayStarted: Boolean = false
    private var networkCallbackRegistered: Boolean = false

    fun isActive(): Boolean = synchronized(stateLock) {
        vpnInterface != ResourceState.OFF ||
            foregroundService != ResourceState.OFF ||
            core != ResourceState.OFF
    }

    fun isCoreRunning(): Boolean = synchronized(stateLock) {
        core == ResourceState.ON
    }

    /**
     * System VPN revocation (`VpnService.onRevoke`). Non-blocking: immediately
     * fences [gate] so any in-flight [start] cannot establish or survive.
     */
    fun onRevoked(): Long {
        val epoch = gate.revoke()
        recordGrant(VpnGrant.REVOKED, epoch)
        return epoch
    }

    /**
     * First half of `Service.onDestroy`, safe on the main thread: fences the
     * gate for good without waiting for anything. A start in flight, wherever
     * it is, then stops before turning the core, the foreground service or
     * the network callback on, and every later start is refused.
     */
    fun markDestroyed() {
        val epoch = gate.destroy()
        recordGrant(VpnGrant.REVOKED, epoch)
    }

    /**
     * Second half of `Service.onDestroy`, on a worker thread: waits for any
     * lifecycle operation in flight, then releases what is still held.
     */
    fun destroy() {
        markDestroyed()
        synchronized(lifecycleLock) {
            try {
                stopResources(forceStopCore = false)?.let { throw HostException("StopFailed", it) }
            } finally {
                // The service goes: whatever is left goes with the process.
                ownership.release()
            }
        }
    }

    /** User granted VPN consent (`VpnService.prepare` succeeded). Returns the new epoch. */
    fun onGranted(): Long {
        val epoch = gate.grant()
        recordGrant(VpnGrant.GRANTED, epoch)
        return epoch
    }

    /**
     * Records [state] unless a later epoch already set it: a grant whose
     * thread was scheduled after a newer revocation must not undo it.
     */
    internal fun recordGrant(state: VpnGrant, epoch: Long) = synchronized(stateLock) {
        if (epoch >= grantEpoch) {
            grant = state
            grantEpoch = epoch
        }
    }

    override fun probe(request: String) {
        val obj = JsonObject.parse(request)
        platform.probe(
            requireNotNull(obj.string("input")),
            requireNotNull(obj.string("output")),
            obj.string("xray").orEmpty(),
            obj.string("port")?.toIntOrNull() ?: 0,
            obj.string("user").orEmpty(),
            obj.string("password").orEmpty(),
        )
    }

    override fun setMode(request: String) {
        val obj = JsonObject.parse(request)
        val mode = obj.string("mode") ?: throw HostException("InvalidRequest", "missing mode")
        val id = obj.string("deploymentId") ?: throw HostException("InvalidRequest", "missing deployment")
        synchronized(lifecycleLock) {
            if (!synchronized(stateLock) { deploymentId == id && core == ResourceState.ON }) {
                throw HostException("RuntimeChanged", "deployment changed")
            }
            platform.nativeSetMode(mode)?.let { throw HostException("ModeApplyFailed", it) }
        }
    }

    override fun validate(request: String) {
        val req = StartRequest.parse(request)
        if (!req.xrayPath.isNullOrBlank()) {
            val xrayBin = platform.defaultXrayBinary()
            if (xrayBin.isBlank()) {
                throw HostException("XrayMissing", "libxray.so is not available or not executable")
            }
            val xrayErr = platform.validateXray(xrayBin, req.xrayPath)
            if (xrayErr != null) {
                throw HostException("ValidateFailed", "xray: $xrayErr")
            }
        }
        val err = try {
            platform.nativeValidate(req.homeDir, req.configPath)
        } catch (e: UnsatisfiedLinkError) {
            throw HostException("ValidateFailed", "native core unavailable: ${e.message}")
        }
        if (err != null) {
            throw HostException("ValidateFailed", err)
        }
    }

    /** The refusal for a start the gate fenced off: destroyed, or revoked. */
    private fun fenced(revoked: String, cleanup: String? = null): HostException =
        if (gate.isDestroyed) {
            withCleanup("HostDestroyed", "the VPN service was destroyed", cleanup)
        } else {
            withCleanup("Revoked", revoked, cleanup)
        }

    /** [message] with what the cleanup after it could not release. */
    private fun withCleanup(code: String, message: String, cleanup: String?) =
        HostException(code, if (cleanup == null) message else "$message; cleanup: $cleanup")

    override fun start(request: String) {
        val req = StartRequest.parse(request)
        if (gate.isDestroyed) throw fenced("")
        synchronized(lifecycleLock) {
            try {
                startLocked(req)
            } catch (e: Throwable) {
                releaseOwnershipIfIdle()
                throw e
            }
            ownership.coreRunning()
        }
    }

    /** Gives the VPN back only once nothing of the session is left. Must hold [lifecycleLock]. */
    private fun releaseOwnershipIfIdle() {
        if (!isActive()) ownership.release()
    }

    private fun startLocked(req: StartRequest) {
        ownership.claim()
        if (!platform.hasVpnPermission()) {
            throw HostException("PermissionDenied", "VPN permission is not granted")
        }
        val needsXray = !req.xrayPath.isNullOrBlank()
        val xrayBin = platform.defaultXrayBinary()
        if (needsXray && xrayBin.isBlank()) {
            throw HostException("XrayMissing", "libxray.so is not available or not executable")
        }
        val epoch = gate.admit()
            ?: throw fenced("VPN permission was revoked")
        if (req.grantEpoch != epoch.toULong()) {
            throw HostException(
                "StaleGrantEpoch",
                "start was issued under grant epoch ${req.grantEpoch}, the current one is $epoch",
            )
        }
        recordGrant(VpnGrant.GRANTED, epoch)

        // Clean up any leftover resources before establishing a fresh TUN.
        if (isActive()) {
            val stopErr = stopResources(forceStopCore = false)
            if (stopErr != null) {
                throw HostException("CleanupFailed", stopErr)
            }
            if (gate.admit() != epoch) {
                throw fenced("VPN permission was revoked")
            }
        }

        synchronized(stateLock) {
            deploymentId = req.deploymentId
            vpnInterface = ResourceState.STARTING
            core = ResourceState.STARTING
            xrayRequired = needsXray
            xrayStarted = false
        }

        if (needsXray) {
            val xrayErr = try {
                platform.startXray(xrayBin, req.xrayPath)
            } catch (e: Exception) {
                e.message ?: e.toString()
            }
            if (xrayErr != null) {
                throw withCleanup("XrayStartFailed", xrayErr, clearFailedPreNativeStart())
            }
            synchronized(stateLock) {
                xrayStarted = true
            }
            if (gate.admit() != epoch) {
                val cleanup = clearFailedPreNativeStart()
                throw fenced("VPN permission was revoked while starting Xray", cleanup)
            }
        }

        val established = try {
            platform.establishTun(req.configPath)
        } catch (e: Exception) {
            throw withCleanup("VpnEstablishFailed", e.message ?: e.toString(), clearFailedPreNativeStart())
        }
        if (established == null) {
            val cleanup = clearFailedPreNativeStart()
            if (gate.admit() != epoch) {
                throw fenced("VPN permission was revoked while establishing VPN", cleanup)
            }
            throw withCleanup(
                "VpnEstablishFailed",
                "VPN permission was revoked or another VPN is always-on",
                cleanup,
            )
        }

        val lease = gate.adopt(epoch, established.fd)
        if (lease == null) {
            throw fenced("VPN permission was revoked before TUN adoption", clearFailedPreNativeStart())
        }
        synchronized(stateLock) {
            vpnInterface = ResourceState.ON
        }

        // The controller socket and the first DNS servers the core starts
        // with: a core started without them would serve the wrong ones.
        try {
            platform.prepareCoreStart(req.controllerSocket, established.initialDns)
        } catch (e: Exception) {
            gate.abandon(lease)
            throw withCleanup("PrepareFailed", e.message ?: e.toString(), clearFailedPreNativeStart())
        }

        val outcome = gate.start(lease) { fd ->
            platform.nativeStart(
                req.homeDir,
                req.configPath,
                fd,
                req.controllerSocket,
                req.secret,
            )
        }
        when (outcome) {
            StartOutcome.Started -> {
                synchronized(stateLock) {
                    core = ResourceState.ON
                }
            }
            StartOutcome.StartedAfterRevocation -> {
                val cleanup = stopResources(forceStopCore = true)
                throw fenced("VPN permission was revoked while starting core", cleanup)
            }
            is StartOutcome.Refused -> {
                throw fenced(outcome.reason, clearFailedPreNativeStart())
            }
            is StartOutcome.Failed -> {
                throw withCleanup("StartFailed", outcome.error, clearFailedPreNativeStart())
            }
            is StartOutcome.FailedInNative -> {
                // The core may hold the fd or be half started: stopping it is
                // the only owner-safe release, and it also ends Xray.
                throw withCleanup("StartFailed", outcome.error, stopResources(forceStopCore = true))
            }
        }

        synchronized(stateLock) {
            foregroundService = ResourceState.STARTING
        }
        try {
            platform.enterForeground()
        } catch (e: Exception) {
            throw withCleanup("ForegroundFailed", e.message ?: e.toString(), stopResources(forceStopCore = true))
        }
        synchronized(stateLock) {
            foregroundService = ResourceState.ON
        }
        if (gate.admit() != epoch) {
            val cleanup = stopResources(forceStopCore = true)
            throw fenced("VPN permission was revoked while entering foreground", cleanup)
        }

        try {
            platform.registerNetworkCallback()
        } catch (e: Exception) {
            throw withCleanup("NetworkCallbackFailed", e.message ?: e.toString(), stopResources(forceStopCore = true))
        }
        synchronized(stateLock) {
            networkCallbackRegistered = true
        }
        if (gate.admit() != epoch) {
            val cleanup = stopResources(forceStopCore = true)
            throw fenced("VPN permission was revoked during startup", cleanup)
        }

        notifyState(running = true)
    }

    override fun stop() {
        val err = synchronized(lifecycleLock) {
            stopResources(forceStopCore = false).also { releaseOwnershipIfIdle() }
        }
        if (err != null) {
            throw HostException("StopFailed", err)
        }
    }

    override fun observe(): HostState {
        val (state, needsXray) = synchronized(stateLock) {
            HostState(
                grant = grant,
                deploymentId = deploymentId,
                vpnInterface = vpnInterface,
                foregroundService = foregroundService,
                core = core,
            ) to xrayRequired
        }
        if (state.core == ResourceState.ON && needsXray && !platform.isXrayAlive()) {
            return state.copy(core = ResourceState.UNKNOWN)
        }
        return state
    }

    /**
     * Best-effort UI notification. It reports state and holds no resource, so
     * a failure here changes nothing [observe] reads.
     */
    private fun notifyState(running: Boolean) {
        runCatching { platform.onStateChanged(running) }
    }

    /**
     * Reports the stop only when nothing is left. A resource still ON or
     * UNKNOWN keeps the service, the tile and the card stoppable, so the
     * user can stop again and the next stop retries.
     */
    private fun notifyIdleIfStopped() {
        if (!isActive()) notifyState(running = false)
    }

    /**
     * Undoes a start that failed before the native core took the TUN. The
     * descriptor is already closed by the gate; Xray is the one process left.
     * Returns why it could not be stopped, in which case the core reads back
     * [ResourceState.UNKNOWN] and a later stop tries again.
     */
    private fun clearFailedPreNativeStart(): String? {
        val stopXray = synchronized(stateLock) {
            vpnInterface = ResourceState.OFF
            xrayStarted || xrayRequired
        }
        val error = if (!stopXray) {
            null
        } else {
            try {
                platform.stopXray()
                null
            } catch (e: Exception) {
                "stop xray: ${e.message ?: e}"
            }
        }
        synchronized(stateLock) {
            if (error == null) {
                core = ResourceState.OFF
                deploymentId = null
                xrayRequired = false
                xrayStarted = false
            } else {
                core = ResourceState.UNKNOWN
            }
        }
        notifyIdleIfStopped()
        return error
    }

    /** Must hold [lifecycleLock]. */
    private fun stopResources(forceStopCore: Boolean): String? {
        val errors = mutableListOf<String>()
        if (synchronized(stateLock) { networkCallbackRegistered }) {
            try {
                platform.unregisterNetworkCallback()
                synchronized(stateLock) { networkCallbackRegistered = false }
            } catch (e: Exception) {
                errors += "unregister network callback: ${e.message ?: e}"
            }
        }

        val needCoreStop: Boolean
        val needXrayStop: Boolean
        val needForegroundStop: Boolean
        synchronized(stateLock) {
            needCoreStop = forceStopCore || core != ResourceState.OFF
            needXrayStop = forceStopCore || xrayStarted || xrayRequired
            needForegroundStop = foregroundService != ResourceState.OFF
            if (needCoreStop) {
                core = ResourceState.STOPPING
                if (vpnInterface != ResourceState.OFF) {
                    vpnInterface = ResourceState.STOPPING
                }
            }
            if (needForegroundStop) {
                foregroundService = ResourceState.STOPPING
            }
        }

        if (needCoreStop) {
            try {
                platform.nativeStop()
                synchronized(stateLock) {
                    core = ResourceState.OFF
                    vpnInterface = ResourceState.OFF
                    deploymentId = null
                }
            } catch (e: Throwable) {
                synchronized(stateLock) {
                    core = ResourceState.UNKNOWN
                    vpnInterface = ResourceState.UNKNOWN
                }
                errors += "stop core: ${e.message ?: e}"
            }
        } else {
            synchronized(stateLock) {
                if (vpnInterface == ResourceState.OFF) {
                    deploymentId = null
                }
            }
        }

        if (needXrayStop) {
            try {
                platform.stopXray()
                synchronized(stateLock) {
                    xrayRequired = false
                    xrayStarted = false
                }
            } catch (e: Throwable) {
                synchronized(stateLock) {
                    core = ResourceState.UNKNOWN
                }
                errors += "stop xray: ${e.message ?: e}"
            }
        }

        if (needForegroundStop) {
            try {
                platform.leaveForeground()
                synchronized(stateLock) {
                    foregroundService = ResourceState.OFF
                }
            } catch (e: Throwable) {
                synchronized(stateLock) {
                    foregroundService = ResourceState.UNKNOWN
                }
                errors += "leave foreground: ${e.message ?: e}"
            }
        }

        notifyIdleIfStopped()
        return if (errors.isEmpty()) null else errors.joinToString("; ")
    }
}

/**
 * Routes `CoreProtocol.ACTION_STOP` when the host is active:
 * asks the Go control plane to submit a clean `"stop"` (settling to `Idle`),
 * and falls back to local [fallbackLocalStop] if the bridge fails or is absent.
 */
internal fun routeActionStop(
    requestControlPlaneStop: () -> BridgeResult,
    fallbackLocalStop: () -> Unit,
) {
    val res = runCatching { requestControlPlaneStop() }.getOrElse {
        BridgeResult.Failed(it.message ?: it.toString())
    }
    if (res !is BridgeResult.Ok) {
        runCatching { fallbackLocalStop() }
    }
}

/**
 * Routes a system VPN revocation. An existing [host] takes the new
 * epoch at once, on the calling thread, even while idle, so a grant it
 * recorded earlier cannot admit a later start. Only when the host is in use
 * (control plane started or host active) does [release] run with that
 * epoch to stop resources and tell Go. Returns whether the host was in use.
 */
internal fun routeRevoke(
    host: AndroidHost?,
    controlPlaneStarted: Boolean,
    release: (epoch: Long) -> Unit,
): Boolean {
    if (host == null) return false
    val inUse = controlPlaneStarted || host.isActive()
    val epoch = host.onRevoked()
    if (inUse) release(epoch)
    return inUse
}
