package io.github.seweratian.mimox.v3

import io.github.seweratian.mimox.core.VpnOwnership

/**
 * Decoded Go `androidhost.StartRequest` payload sent over JNI.
 *
 * `grantEpoch` is an unsigned 64-bit integer serialized as a decimal string
 * (`json:"grantEpoch,string"`). `xrayPath` is omitted when the deployment has
 * no Xray config.
 */
data class V3StartRequest(
    val deploymentId: String,
    val homeDir: String,
    val configPath: String,
    val xrayPath: String?,
    val controllerSocket: String,
    val secret: String,
    val grantEpoch: ULong,
) {
    companion object {
        fun parse(json: String): V3StartRequest {
            val obj = V3JsonObject.parse(json)
            fun required(name: String): String {
                val value = obj.string(name)
                if (value.isNullOrBlank()) {
                    throw V3HostException("InvalidRequest", "missing required field '$name'")
                }
                return value
            }
            val rawEpoch = obj.string("grantEpoch")
                ?: throw V3HostException("InvalidRequest", "missing required field 'grantEpoch'")
            val grantEpoch = parseUnsignedDecimal(rawEpoch)
                ?: throw V3HostException("InvalidRequest", "invalid grantEpoch '$rawEpoch'")
            val xrayPath = obj.string("xrayPath")?.takeIf { it.isNotBlank() }
            return V3StartRequest(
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
data class V3EstablishedTun(
    val fd: Int,
    val initialDns: String,
)

/**
 * Narrow platform boundary implemented by `CoreVpnService` in the `:core`
 * process and faked in JVM unit tests without Android framework classes.
 */
interface V3Platform {
    fun hasVpnPermission(): Boolean
    fun defaultXrayBinary(): String
    /** [user] and [password] are the account of the test's own Xray on [port]. */
    fun probe(input: String, output: String, xray: String, port: Int, user: String, password: String) {
        throw V3HostException("NotWired", "probe unavailable")
    }
    fun nativeSetMode(mode: String): String?
    fun nativeValidate(homeDir: String, configPath: String, xrayBin: String): String?
    fun establishTun(configPath: String): V3EstablishedTun?
    fun prepareCoreStart(controllerSocket: String, initialDns: String)
    fun nativeStart(
        homeDir: String,
        configPath: String,
        tunFd: Int,
        controllerSocket: String,
        secret: String,
        xrayBin: String,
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
 * Android `:core` host implementation of [V3HostDelegate].
 *
 * Enforces R6 revocation precedence via [V3VpnGate], mutual exclusion with the
 * legacy core path through [VpnOwnership] (claimed before anything starts,
 * given back only once nothing is left), full resource cleanup on partial startup failures, and
 * independent three-resource readback ([observe]).
 *
 * Threading: Go calls [validate], [start], [stop] and [observe] synchronously
 * from Go threads; [onRevoked] may arrive concurrently on an Android Binder
 * thread and [markDestroyed] on the main thread. Nothing here calls back into
 * [V3ControlPlaneBridge].
 *
 * Two locks. [lifecycleLock] is held by [start], [stop] and [destroy] for the
 * whole operation, so only one of them ever touches the native core, Xray,
 * the foreground service or the network callback: a stop that arrives while
 * nativeStart blocks waits for it, then finds what the start left. [stateLock]
 * only guards the fields [observe] reads and is never held across a platform
 * call. [onRevoked] and [markDestroyed] take neither lock for long: they fence
 * the gate, which every start checks after each step.
 */
class V3AndroidHost(
    private val platform: V3Platform,
    /** Shared with the legacy core in `:core`: only one path builds a VPN. */
    private val ownership: VpnOwnership = VpnOwnership(),
) : V3HostDelegate {

    val gate = V3VpnGate { fd -> platform.closeFd(fd) }

    private val lifecycleLock = Any()
    private val stateLock = Any()
    private var grant: V3Grant = V3Grant.UNKNOWN
    /** The gate epoch [grant] was recorded under; an older event never overwrites it. */
    private var grantEpoch = Long.MIN_VALUE
    private var deploymentId: String? = null
    private var vpnInterface: V3Resource = V3Resource.OFF
    private var foregroundService: V3Resource = V3Resource.OFF
    private var core: V3Resource = V3Resource.OFF
    private var xrayRequired: Boolean = false
    private var xrayStarted: Boolean = false
    private var networkCallbackRegistered: Boolean = false

    fun isActive(): Boolean = synchronized(stateLock) {
        vpnInterface != V3Resource.OFF ||
            foregroundService != V3Resource.OFF ||
            core != V3Resource.OFF
    }

    fun isCoreRunning(): Boolean = synchronized(stateLock) {
        core == V3Resource.ON
    }

    /**
     * System VPN revocation (`VpnService.onRevoke`). Non-blocking: immediately
     * fences [gate] so any in-flight [start] cannot establish or survive.
     */
    fun onRevoked(): Long {
        val epoch = gate.revoke()
        recordGrant(V3Grant.REVOKED, epoch)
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
        recordGrant(V3Grant.REVOKED, epoch)
    }

    /**
     * Second half of `Service.onDestroy`, on a worker thread: waits for any
     * lifecycle operation in flight, then releases what is still held.
     */
    fun destroy() {
        markDestroyed()
        synchronized(lifecycleLock) {
            try {
                stopResources(forceStopCore = false)?.let { throw V3HostException("StopFailed", it) }
            } finally {
                // The service goes: whatever is left goes with the process.
                ownership.releaseV3()
            }
        }
    }

    /** User granted VPN consent (`VpnService.prepare` succeeded). Returns the new epoch. */
    fun onGranted(): Long {
        val epoch = gate.grant()
        recordGrant(V3Grant.GRANTED, epoch)
        return epoch
    }

    /**
     * Records [state] unless a later epoch already set it: a grant whose
     * thread was scheduled after a newer revocation must not undo it.
     */
    internal fun recordGrant(state: V3Grant, epoch: Long) = synchronized(stateLock) {
        if (epoch >= grantEpoch) {
            grant = state
            grantEpoch = epoch
        }
    }

    override fun probe(request: String) {
        val obj = V3JsonObject.parse(request)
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
        val obj = V3JsonObject.parse(request)
        val mode = obj.string("mode") ?: throw V3HostException("InvalidRequest", "missing mode")
        val id = obj.string("deploymentId") ?: throw V3HostException("InvalidRequest", "missing deployment")
        synchronized(lifecycleLock) {
            if (!synchronized(stateLock) { deploymentId == id && core == V3Resource.ON }) {
                throw V3HostException("RuntimeChanged", "deployment changed")
            }
            platform.nativeSetMode(mode)?.let { throw V3HostException("ModeApplyFailed", it) }
        }
    }

    override fun validate(request: String) {
        val req = V3StartRequest.parse(request)
        val xrayBin = resolveXrayBin(req.xrayPath)
        if (!req.xrayPath.isNullOrBlank()) {
            if (xrayBin.isBlank()) {
                throw V3HostException("XrayMissing", "libxray.so is not available or not executable")
            }
            val xrayErr = platform.validateXray(xrayBin, req.xrayPath)
            if (xrayErr != null) {
                throw V3HostException("ValidateFailed", "xray: $xrayErr")
            }
        }
        val err = try {
            platform.nativeValidate(req.homeDir, req.configPath, xrayBin)
        } catch (e: UnsatisfiedLinkError) {
            throw V3HostException("ValidateFailed", "native core unavailable: ${e.message}")
        }
        if (err != null) {
            throw V3HostException("ValidateFailed", err)
        }
    }

    /** The refusal for a start the gate fenced off: destroyed, or revoked. */
    private fun fenced(revoked: String, cleanup: String? = null): V3HostException =
        if (gate.isDestroyed) {
            withCleanup("HostDestroyed", "the VPN service was destroyed", cleanup)
        } else {
            withCleanup("Revoked", revoked, cleanup)
        }

    /** [message] with what the cleanup after it could not release. */
    private fun withCleanup(code: String, message: String, cleanup: String?) =
        V3HostException(code, if (cleanup == null) message else "$message; cleanup: $cleanup")

    override fun start(request: String) {
        val req = V3StartRequest.parse(request)
        if (gate.isDestroyed) throw fenced("")
        synchronized(lifecycleLock) {
            try {
                startLocked(req)
            } catch (e: Throwable) {
                releaseOwnershipIfIdle()
                throw e
            }
            ownership.v3Running()
        }
    }

    /** Gives the VPN back to the legacy path only once nothing of V3 is left. Must hold [lifecycleLock]. */
    private fun releaseOwnershipIfIdle() {
        if (!isActive()) ownership.releaseV3()
    }

    private fun startLocked(req: V3StartRequest) {
        // Atomic with the legacy path's claim: the loser never reaches establish().
        if (!ownership.claimV3()) {
            throw V3HostException(
                "LegacyCoreActive",
                "legacy VPN session is active; stop it before starting V3",
            )
        }
        if (!platform.hasVpnPermission()) {
            throw V3HostException("PermissionDenied", "VPN permission is not granted")
        }
        val needsXray = !req.xrayPath.isNullOrBlank()
        val xrayBin = resolveXrayBin(req.xrayPath)
        if (needsXray && xrayBin.isBlank()) {
            throw V3HostException("XrayMissing", "libxray.so is not available or not executable")
        }
        val epoch = gate.admit()
            ?: throw fenced("VPN permission was revoked")
        if (req.grantEpoch != epoch.toULong()) {
            throw V3HostException(
                "StaleGrantEpoch",
                "start was issued under grant epoch ${req.grantEpoch}, the current one is $epoch",
            )
        }
        recordGrant(V3Grant.GRANTED, epoch)

        // Clean up any leftover V3 resources before establishing a fresh TUN.
        if (isActive()) {
            val stopErr = stopResources(forceStopCore = false)
            if (stopErr != null) {
                throw V3HostException("CleanupFailed", stopErr)
            }
            if (gate.admit() != epoch) {
                throw fenced("VPN permission was revoked")
            }
        }

        synchronized(stateLock) {
            deploymentId = req.deploymentId
            vpnInterface = V3Resource.STARTING
            core = V3Resource.STARTING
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
            vpnInterface = V3Resource.ON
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
                xrayBin,
            )
        }
        when (outcome) {
            V3StartOutcome.Started -> {
                synchronized(stateLock) {
                    core = V3Resource.ON
                }
            }
            V3StartOutcome.StartedAfterRevocation -> {
                val cleanup = stopResources(forceStopCore = true)
                throw fenced("VPN permission was revoked while starting core", cleanup)
            }
            is V3StartOutcome.Refused -> {
                throw fenced(outcome.reason, clearFailedPreNativeStart())
            }
            is V3StartOutcome.Failed -> {
                throw withCleanup("StartFailed", outcome.error, clearFailedPreNativeStart())
            }
            is V3StartOutcome.FailedInNative -> {
                // The core may hold the fd or be half started: stopping it is
                // the only owner-safe release, and it also ends Xray.
                throw withCleanup("StartFailed", outcome.error, stopResources(forceStopCore = true))
            }
        }

        synchronized(stateLock) {
            foregroundService = V3Resource.STARTING
        }
        try {
            platform.enterForeground()
        } catch (e: Exception) {
            throw withCleanup("ForegroundFailed", e.message ?: e.toString(), stopResources(forceStopCore = true))
        }
        synchronized(stateLock) {
            foregroundService = V3Resource.ON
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
            throw V3HostException("StopFailed", err)
        }
    }

    override fun observe(): V3HostState {
        val snap = synchronized(stateLock) {
            Quad(
                V3HostState(
                    grant = grant,
                    deploymentId = deploymentId,
                    vpnInterface = vpnInterface,
                    foregroundService = foregroundService,
                    core = core,
                ),
                xrayRequired,
            )
        }
        val st = snap.first
        if (st.core == V3Resource.ON && snap.second && !platform.isXrayAlive()) {
            return st.copy(core = V3Resource.UNKNOWN)
        }
        return st
    }

    private data class Quad(val first: V3HostState, val second: Boolean)

    private fun resolveXrayBin(xrayPath: String?): String {
        if (!xrayPath.isNullOrBlank() && !xrayPath.endsWith(".json", ignoreCase = true)) {
            return xrayPath
        }
        return platform.defaultXrayBinary()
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
     * [V3Resource.UNKNOWN] and a later stop tries again.
     */
    private fun clearFailedPreNativeStart(): String? {
        val stopXray = synchronized(stateLock) {
            vpnInterface = V3Resource.OFF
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
                core = V3Resource.OFF
                deploymentId = null
                xrayRequired = false
                xrayStarted = false
            } else {
                core = V3Resource.UNKNOWN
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
            needCoreStop = forceStopCore || core != V3Resource.OFF
            needXrayStop = forceStopCore || xrayStarted || xrayRequired
            needForegroundStop = foregroundService != V3Resource.OFF
            if (needCoreStop) {
                core = V3Resource.STOPPING
                if (vpnInterface != V3Resource.OFF) {
                    vpnInterface = V3Resource.STOPPING
                }
            }
            if (needForegroundStop) {
                foregroundService = V3Resource.STOPPING
            }
        }

        if (needCoreStop) {
            try {
                platform.nativeStop()
                synchronized(stateLock) {
                    core = V3Resource.OFF
                    vpnInterface = V3Resource.OFF
                    deploymentId = null
                }
            } catch (e: Throwable) {
                synchronized(stateLock) {
                    core = V3Resource.UNKNOWN
                    vpnInterface = V3Resource.UNKNOWN
                }
                errors += "stop core: ${e.message ?: e}"
            }
        } else {
            synchronized(stateLock) {
                if (vpnInterface == V3Resource.OFF) {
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
                    core = V3Resource.UNKNOWN
                }
                errors += "stop xray: ${e.message ?: e}"
            }
        }

        if (needForegroundStop) {
            try {
                platform.leaveForeground()
                synchronized(stateLock) {
                    foregroundService = V3Resource.OFF
                }
            } catch (e: Throwable) {
                synchronized(stateLock) {
                    foregroundService = V3Resource.UNKNOWN
                }
                errors += "leave foreground: ${e.message ?: e}"
            }
        }

        notifyIdleIfStopped()
        return if (errors.isEmpty()) null else errors.joinToString("; ")
    }
}

/**
 * Routes `CoreProtocol.ACTION_STOP` when legacy core is idle and V3 is active:
 * asks the Go control plane to submit a clean `"stop"` (settling to `Idle`),
 * and falls back to local [fallbackLocalStop] if the bridge fails or is absent.
 */
internal fun routeV3ActionStop(
    requestControlPlaneStop: () -> V3BridgeResult,
    fallbackLocalStop: () -> Unit,
) {
    val res = runCatching { requestControlPlaneStop() }.getOrElse {
        V3BridgeResult.Failed(it.message ?: it.toString())
    }
    if (res !is V3BridgeResult.Ok) {
        runCatching { fallbackLocalStop() }
    }
}

/**
 * Routes a system VPN revocation for V3. An existing [host] takes the new
 * epoch at once, on the calling thread, even while idle, so a grant it
 * recorded earlier cannot admit a later start. Only when V3 is in use
 * (control plane started or host active) does [release] run with that
 * epoch to stop resources and tell Go. Returns whether V3 was in use.
 */
internal fun routeV3Revoke(
    host: V3AndroidHost?,
    controlPlaneStarted: Boolean,
    release: (epoch: Long) -> Unit,
): Boolean {
    if (host == null) return false
    val inUse = controlPlaneStarted || host.isActive()
    val epoch = host.onRevoked()
    if (inUse) release(epoch)
    return inUse
}

/**
 * Minimal RFC 8259 JSON object parser for plain JVM unit tests (Android's
 * `org.json` is an unimplemented stub under local JVM tests).
 */
internal class V3JsonObject private constructor(private val fields: Map<String, Any?>) {
    /** A string, or a number's literal text. */
    fun string(key: String): String? = fields[key] as? String

    fun bool(key: String): Boolean? = fields[key] as? Boolean

    @Suppress("UNCHECKED_CAST")
    fun obj(key: String): V3JsonObject? = (fields[key] as? Map<String, Any?>)?.let(::V3JsonObject)

    /** Array elements: strings, booleans, objects as [V3JsonObject], or null. */
    @Suppress("UNCHECKED_CAST")
    fun list(key: String): List<Any?>? = (fields[key] as? List<Any?>)?.map { v ->
        if (v is Map<*, *>) V3JsonObject(v as Map<String, Any?>) else v
    }

    companion object {
        const val MAX_DEPTH = 32

        fun parse(input: String): V3JsonObject {
            val parser = Parser(input)
            val value = parser.parseObject()
            parser.skipWhitespace()
            if (!parser.eof()) {
                throw V3HostException("InvalidRequest", "unexpected trailing JSON content")
            }
            return V3JsonObject(value)
        }
    }

    private class Parser(private val s: String) {
        private var pos = 0
        private var depth = 0

        /** Objects and arrays nest at most [MAX_DEPTH] deep: a refusal, not a StackOverflowError. */
        private inline fun <T> nested(block: () -> T): T {
            if (++depth > MAX_DEPTH) fail("JSON nests deeper than $MAX_DEPTH")
            try {
                return block()
            } finally {
                depth--
            }
        }

        fun eof(): Boolean = pos >= s.length

        fun skipWhitespace() {
            while (pos < s.length && s[pos] in charArrayOf(' ', '\t', '\r', '\n')) {
                pos++
            }
        }

        fun parseObject(): Map<String, Any?> = nested { parseObjectBody() }

        private fun parseObjectBody(): Map<String, Any?> {
            skipWhitespace()
            expect('{')
            val out = LinkedHashMap<String, Any?>()
            skipWhitespace()
            if (peek() == '}') {
                pos++
                return out
            }
            while (true) {
                skipWhitespace()
                val key = parseString()
                skipWhitespace()
                expect(':')
                val value = parseValue()
                out[key] = value
                skipWhitespace()
                when (peek()) {
                    ',' -> pos++
                    '}' -> {
                        pos++
                        return out
                    }
                    else -> fail("expected ',' or '}' in JSON object")
                }
            }
        }

        private fun parseValue(): Any? {
            skipWhitespace()
            return when (val c = peek()) {
                '"' -> parseString()
                '{' -> parseObject()
                '[' -> parseArray()
                't' -> parseLiteral("true", true)
                'f' -> parseLiteral("false", false)
                'n' -> parseLiteral("null", null)
                '-', in '0'..'9' -> parseNumber()
                else -> fail("unexpected token '${c ?: "EOF"}'")
            }
        }

        private fun parseArray(): List<Any?> = nested { parseArrayBody() }

        private fun parseArrayBody(): List<Any?> {
            expect('[')
            val out = mutableListOf<Any?>()
            skipWhitespace()
            if (peek() == ']') {
                pos++
                return out
            }
            while (true) {
                out += parseValue()
                skipWhitespace()
                when (peek()) {
                    ',' -> pos++
                    ']' -> {
                        pos++
                        return out
                    }
                    else -> fail("expected ',' or ']' in JSON array")
                }
            }
        }

        private fun parseString(): String {
            expect('"')
            val sb = StringBuilder()
            while (pos < s.length) {
                val c = s[pos++]
                when {
                    c == '"' -> return sb.toString()
                    c == '\\' -> {
                        if (pos >= s.length) fail("unterminated escape sequence")
                        when (val esc = s[pos++]) {
                            '"' -> sb.append('"')
                            '\\' -> sb.append('\\')
                            '/' -> sb.append('/')
                            'b' -> sb.append('\b')
                            'f' -> sb.append('\u000C')
                            'n' -> sb.append('\n')
                            'r' -> sb.append('\r')
                            't' -> sb.append('\t')
                            'u' -> {
                                if (pos + 4 > s.length) fail("incomplete unicode escape")
                                val hex = s.substring(pos, pos + 4)
                                pos += 4
                                val code = hex.toIntOrNull(16)
                                    ?: fail("invalid unicode escape \\u$hex")
                                sb.append(code.toChar())
                            }
                            else -> fail("invalid escape sequence \\$esc")
                        }
                    }
                    c < ' ' -> fail("unescaped control character in JSON string")
                    else -> sb.append(c)
                }
            }
            fail("unterminated JSON string")
        }

        private fun parseLiteral(literal: String, value: Any?): Any? {
            if (!s.startsWith(literal, pos)) fail("invalid literal")
            pos += literal.length
            return value
        }

        private fun parseNumber(): String {
            val start = pos
            if (peek() == '-') pos++
            if (peek() == '0') {
                pos++
            } else if (peek() in '1'..'9') {
                while (peek() in '0'..'9') pos++
            } else {
                fail("invalid JSON number")
            }
            if (peek() == '.') {
                pos++
                if (peek() !in '0'..'9') fail("invalid JSON number fraction")
                while (peek() in '0'..'9') pos++
            }
            if (peek() == 'e' || peek() == 'E') {
                pos++
                if (peek() == '+' || peek() == '-') pos++
                if (peek() !in '0'..'9') fail("invalid JSON number exponent")
                while (peek() in '0'..'9') pos++
            }
            return s.substring(start, pos)
        }

        private fun peek(): Char? = if (pos < s.length) s[pos] else null

        private fun expect(ch: Char) {
            if (peek() != ch) fail("expected '$ch'")
            pos++
        }

        private fun fail(msg: String): Nothing = throw V3HostException("InvalidRequest", msg)
    }
}
