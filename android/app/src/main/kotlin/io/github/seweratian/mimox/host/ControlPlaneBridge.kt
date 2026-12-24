package io.github.seweratian.mimox.host

import androidx.annotation.Keep
import java.io.File

/** Result of a call into libmimox_controlplane.so. */
sealed class BridgeResult {
    object Ok : BridgeResult()
    /** The control plane refused or failed; [error] is its message. */
    data class Failed(val error: String) : BridgeResult()
    /** The library is not packaged or could not load; nothing was called. */
    data class Unavailable(val reason: String) : BridgeResult()
}

/**
 * JNI entry to the V3 Go control plane (controlplane/cmd/mimox-android),
 * which runs in this process and serves /v1/ on a private Unix socket:
 * `<filesDir>/v3/mimoxd.sock`, announced in `<filesDir>/v3/daemon.json`.
 *
 * Off by default: nothing calls this until V3-D3b, and the library is not
 * packaged into the APK yet. Without it every call reports [BridgeResult.Unavailable].
 *
 * Threads: every call blocks until Go returns. Call from a worker thread,
 * never from the main thread, and never from inside a [HostDelegate] call.
 */
object ControlPlaneBridge {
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

    /** [epoch] is the gate's current epoch (VpnGate.current), which Go issues starts under. */
    fun start(filesDir: File, delegate: HostDelegate, epoch: Long): BridgeResult =
        call { nativeStart(dataDir(filesDir).absolutePath, Host(delegate), epoch) }

    fun stop(): BridgeResult = call { nativeStop() }

    /**
     * The system revoked VPN consent (VpnService.onRevoke). Goes ahead of any
     * command. [epoch] is what VpnGate.revoke returned; Go refuses an older one.
     */
    fun notifyVpnRevoked(epoch: Long): BridgeResult = call { nativeNotifyVpnRevoked(epoch) }

    /**
     * Consent changed: [VpnGrant.GRANTED] after VpnService.prepare succeeded, or
     * REVOKED, under the [epoch] VpnGate.grant or revoke returned.
     */
    fun notifyVpnState(grant: VpnGrant, epoch: Long): BridgeResult = call { nativeNotifyVpnState(grant.wire, epoch) }

    /** Submits a clean session stop through the Go coordinator (e.g. Quick Settings tile tap). */
    fun requestStop(): BridgeResult = call { nativeRequestStop() }

    fun version(): String? = if (loadFailure == null) runCatching { nativeVersion() }.getOrNull() else null

    private inline fun call(native: () -> String?): BridgeResult {
        loadFailure?.let { return BridgeResult.Unavailable(it) }
        return try {
            native()?.let { BridgeResult.Failed(it) } ?: BridgeResult.Ok
        } catch (e: UnsatisfiedLinkError) {
            BridgeResult.Unavailable("lib$LIBRARY.so lacks an entry point: ${e.message}")
        }
    }

    /** The object Go calls back through JNI (jni_bridge.c looks up hostCall). */
    @Keep
    class Host(private val delegate: HostDelegate) {
        @Keep
        fun hostCall(op: String, request: String): String = HostCalls.dispatch(delegate, op, request)
    }

    private external fun nativeStart(dataDir: String, host: Host, epoch: Long): String?
    private external fun nativeStop(): String?
    private external fun nativeNotifyVpnRevoked(epoch: Long): String?
    private external fun nativeNotifyVpnState(state: String, epoch: Long): String?
    private external fun nativeRequestStop(): String?
    private external fun nativeVersion(): String?
}
