package io.github.seweratian.mimox.v3

import androidx.annotation.Keep
import java.io.File

/** Result of a call into libmimox_controlplane.so. */
sealed class V3BridgeResult {
    object Ok : V3BridgeResult()
    /** The control plane refused or failed; [error] is its message. */
    data class Failed(val error: String) : V3BridgeResult()
    /** The library is not packaged or could not load; nothing was called. */
    data class Unavailable(val reason: String) : V3BridgeResult()
}

/**
 * JNI entry to the V3 Go control plane (controlplane/cmd/mimox-android),
 * which runs in this process and serves /v1/ on a private Unix socket:
 * `<filesDir>/v3/mimoxd.sock`, announced in `<filesDir>/v3/daemon.json`.
 *
 * Off by default: nothing calls this until V3-D3b, and the library is not
 * packaged into the APK yet. Without it every call reports [V3BridgeResult.Unavailable].
 *
 * Threads: every call blocks until Go returns. Call from a worker thread,
 * never from the main thread, and never from inside a [V3HostDelegate] call.
 */
object V3ControlPlaneBridge {
    const val LIBRARY = "mimox_controlplane"

    fun dataDir(filesDir: File): File = File(filesDir, "v3")

    fun socket(filesDir: File): File = File(dataDir(filesDir), "mimoxd.sock")

    /** Null once loaded; otherwise why it could not be. */
    private val loadFailure: String? by lazy {
        try {
            System.loadLibrary(LIBRARY)
            null
        } catch (e: UnsatisfiedLinkError) {
            "lib$LIBRARY.so is not available: ${e.message}"
        } catch (e: SecurityException) {
            "lib$LIBRARY.so may not be loaded: ${e.message}"
        }
    }

    /** [epoch] is the gate's current epoch (V3VpnGate.current), which Go issues starts under. */
    fun start(filesDir: File, delegate: V3HostDelegate, epoch: Long): V3BridgeResult =
        call { nativeStart(dataDir(filesDir).absolutePath, Host(delegate), epoch) }

    fun stop(): V3BridgeResult = call { nativeStop() }

    /**
     * The system revoked VPN consent (VpnService.onRevoke). Goes ahead of any
     * command. [epoch] is what V3VpnGate.revoke returned; Go refuses an older one.
     */
    fun notifyVpnRevoked(epoch: Long): V3BridgeResult = call { nativeNotifyVpnRevoked(epoch) }

    /**
     * Consent changed: [V3Grant.GRANTED] after VpnService.prepare succeeded, or
     * REVOKED, under the [epoch] V3VpnGate.grant or revoke returned.
     */
    fun notifyVpnState(grant: V3Grant, epoch: Long): V3BridgeResult = call { nativeNotifyVpnState(grant.wire, epoch) }

    /** Submits a clean session stop through the Go coordinator (e.g. Quick Settings tile tap). */
    fun requestStop(): V3BridgeResult = call { nativeRequestStop() }

    fun version(): String? = if (loadFailure == null) runCatching { nativeVersion() }.getOrNull() else null

    private inline fun call(native: () -> String?): V3BridgeResult {
        loadFailure?.let { return V3BridgeResult.Unavailable(it) }
        return try {
            native()?.let { V3BridgeResult.Failed(it) } ?: V3BridgeResult.Ok
        } catch (e: UnsatisfiedLinkError) {
            V3BridgeResult.Unavailable("lib$LIBRARY.so lacks an entry point: ${e.message}")
        }
    }

    /** The object Go calls back through JNI (jni_bridge.c looks up hostCall). */
    @Keep
    class Host(private val delegate: V3HostDelegate) {
        @Keep
        fun hostCall(op: String, request: String): String = V3HostCalls.dispatch(delegate, op, request)
    }

    private external fun nativeStart(dataDir: String, host: Host, epoch: Long): String?
    private external fun nativeStop(): String?
    private external fun nativeNotifyVpnRevoked(epoch: Long): String?
    private external fun nativeNotifyVpnState(state: String, epoch: Long): String?
    private external fun nativeRequestStop(): String?
    private external fun nativeVersion(): String?
}
