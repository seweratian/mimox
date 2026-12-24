package io.github.seweratian.mimox.host

import java.util.concurrent.atomic.AtomicReference

/**
 * The Kotlin half of the V3 host contract with the Go adapter
 * controlplane/adapter/androidhost. Plain Kotlin without Android types, so
 * the rules here run as JVM unit tests. Nothing in this package is wired
 * into CoreVpnService yet (V3-D3b).
 */

/** One host resource as Go reads it back (session.Resource* values). */
enum class ResourceState(val wire: String) {
    ON("on"),
    OFF("off"),
    STARTING("starting"),
    STOPPING("stopping"),
    UNKNOWN("unknown"),
}

/** VPN consent as the host reports it. */
enum class VpnGrant(val wire: String) {
    GRANTED("granted"),
    REVOKED("revoked"),
    UNKNOWN("unknown"),
}

/**
 * Independent readback of the three resources. Go reaches Idle only when all
 * three are confirmed [ResourceState.OFF]; anything else keeps it Degraded.
 */
data class HostState(
    val grant: VpnGrant,
    val deploymentId: String?,
    val vpnInterface: ResourceState,
    val foregroundService: ResourceState,
    val core: ResourceState,
) {
    val allStopped: Boolean
        get() = vpnInterface == ResourceState.OFF &&
            foregroundService == ResourceState.OFF &&
            core == ResourceState.OFF

    fun toJson(): String = buildString {
        append("{\"grant\":").append(Json.quote(grant.wire))
        if (deploymentId != null) append(",\"deploymentId\":").append(Json.quote(deploymentId))
        append(",\"vpnInterface\":").append(Json.quote(vpnInterface.wire))
        append(",\"foregroundService\":").append(Json.quote(foregroundService.wire))
        append(",\"coreResource\":").append(Json.quote(core.wire))
        append('}')
    }

    companion object {
        val IDLE = HostState(VpnGrant.UNKNOWN, null, ResourceState.OFF, ResourceState.OFF, ResourceState.OFF)
    }
}

/** A structured refusal returned to Go, such as PermissionDenied. */
class HostException(val code: String, message: String) : Exception(message)

/**
 * What the platform does for Go. Each call is synchronous on a thread Go
 * chose, so implementations must not wait for a thread that is itself
 * blocked in a ControlPlaneBridge call. Requests are the Go JSON of
 * androidhost.StartRequest.
 */
interface HostDelegate {
    fun probe(request: String)
    fun setMode(request: String)
    fun validate(request: String)
    fun start(request: String)
    fun stop()
    fun observe(): HostState
}

/** Until V3-D3b wires the VPN service, the V3 host runs nothing. */
object UnwiredHost : HostDelegate {
    private fun refuse(): Nothing =
        throw HostException("NotWired", "the V3 Android host is not connected to the VPN service yet")

    override fun probe(request: String) = refuse()
    override fun setMode(request: String) = refuse()
    override fun validate(request: String) = refuse()
    override fun start(request: String) = refuse()
    override fun stop() = Unit
    override fun observe() = HostState.IDLE
}

/** Encodes host replies as the JSON jniHost.call decodes. */
object HostCalls {
    fun dispatch(delegate: HostDelegate, op: String, request: String): String = try {
        when (op) {
            "probe" -> delegate.probe(request).let { "{}" }
            "setMode" -> delegate.setMode(request).let { "{}" }
            "validate" -> delegate.validate(request).let { "{}" }
            "start" -> delegate.start(request).let { "{}" }
            "stop" -> delegate.stop().let { "{}" }
            "observe" -> "{\"state\":${delegate.observe().toJson()}}"
            else -> error("UnknownOperation", "unknown host operation $op")
        }
    } catch (e: HostException) {
        error(e.code, e.message ?: e.code)
    } catch (e: Exception) {
        // Never let an exception cross back into JNI: Go would only see silence.
        error("HostFailed", e.toString())
    }

    private fun error(code: String, message: String) =
        "{\"error\":{\"code\":${Json.quote(code)},\"message\":${Json.quote(message)}}}"
}

/** Minimal JSON string encoding; org.json is a stub in JVM unit tests. */
object Json {
    fun quote(value: String): String = buildString(value.length + 2) {
        append('"')
        for (c in value) {
            when {
                c == '"' -> append("\\\"")
                c == '\\' -> append("\\\\")
                c == '\n' -> append("\\n")
                c == '\r' -> append("\\r")
                c == '\t' -> append("\\t")
                c < ' ' -> append("\\u%04x".format(c.code))
                else -> append(c)
            }
        }
        append('"')
    }
}

/** Why a TUN descriptor was closed, and by whom. */
enum class ReleasePath {
    /** Established after a revocation or a newer grant: closed at once. */
    LATE,
    /** Still Kotlin's when the revocation arrived. */
    REVOKED,
    /** The native start refused it and returned ownership (current ABI). */
    REJECTED,
    /** The native call was never entered (library missing, or the start was abandoned before it). */
    NOT_ENTERED,
    /** Still Kotlin's when the service was destroyed. */
    DESTROYED,
}

/** One recorded release; [error] is set when close itself failed. */
data class FdRelease(val fd: Int, val instance: Long, val epoch: Long, val path: ReleasePath, val error: String?)

/**
 * One established TUN descriptor. Ownership moves Kotlin → native exactly
 * once; only a Kotlin-owned lease is ever closed, and only once. Leases are
 * told apart by [instance]: the kernel reuses fd numbers.
 */
class TunLease internal constructor(val fd: Int, val epoch: Long, val instance: Long) {
    internal enum class Owner { KOTLIN, NATIVE, CLOSED }

    internal val owner = AtomicReference(Owner.KOTLIN)

    internal fun take(from: Owner, to: Owner) = owner.compareAndSet(from, to)

    val ownedByNative: Boolean get() = owner.get() == Owner.NATIVE
    val closed: Boolean get() = owner.get() == Owner.CLOSED
}

/** Outcome of [VpnGate.start]. */
sealed class StartOutcome {
    object Started : StartOutcome()
    /** The native core took the fd, but a revocation won meanwhile: stop the core. */
    object StartedAfterRevocation : StartOutcome()
    data class Refused(val reason: String) : StartOutcome()
    data class Failed(val error: String) : StartOutcome()
    /**
     * The native call threw after it was entered: whether the core kept the
     * fd is unknown, so Kotlin never closes it. The caller must force-stop
     * the core (which closes it if it holds it) and every other resource.
     */
    data class FailedInNative(val error: String) : StartOutcome()
}

/**
 * The R6 fence of the Android host: a revocation wins over every start still
 * in flight. The gate is the only source of grant epochs: every [grant] and
 * [revoke] names a new one, which the Go adapter adopts through
 * ControlPlaneBridge and puts in each start request. [closeFd] closes a
 * raw descriptor (ParcelFileDescriptor.adoptFd(fd).close() on a device).
 */
class VpnGate(private val closeFd: (Int) -> Unit) {
    private var epoch = 0L
    private var revoked = false
    private var destroyed = false
    private var nextInstance = 0L
    private val leases = mutableListOf<TunLease>()
    private val log = mutableListOf<FdRelease>()

    val releases: List<FdRelease> @Synchronized get() = log.toList()

    /** Leases still tracked by the gate; none once every start has returned. */
    internal val pendingLeases: Int @Synchronized get() = leases.size

    /** Whether [destroy] ran; it is never undone. */
    val isDestroyed: Boolean @Synchronized get() = destroyed

    /** The current epoch, whether or not consent is revoked. */
    @Synchronized
    fun current(): Long = epoch

    /** The epoch a new start runs under, or null while revoked. */
    @Synchronized
    fun admit(): Long? = if (revoked) null else epoch

    /** Records a descriptor established under [startEpoch]; a late one is closed at once. */
    fun adopt(startEpoch: Long, fd: Int): TunLease? {
        val lease: TunLease
        synchronized(this) {
            lease = TunLease(fd, startEpoch, ++nextInstance)
            if (!revoked && startEpoch == epoch) {
                leases += lease
                return lease
            }
        }
        release(lease, ReleasePath.LATE)
        return null
    }

    /**
     * Hands [lease] to [nativeStart], which returns null on success or an
     * error after which the descriptor is Kotlin's again (the current ABI).
     */
    fun start(lease: TunLease, nativeStart: (Int) -> String?): StartOutcome {
        val admitted = synchronized(this) {
            !revoked && lease.epoch == epoch && lease.take(TunLease.Owner.KOTLIN, TunLease.Owner.NATIVE)
        }
        if (!admitted) {
            release(lease, ReleasePath.LATE)
            forget(lease)
            return StartOutcome.Refused("VPN permission was revoked before the start")
        }
        val error = try {
            nativeStart(lease.fd)
        } catch (e: UnsatisfiedLinkError) {
            lease.take(TunLease.Owner.NATIVE, TunLease.Owner.KOTLIN)
            release(lease, ReleasePath.NOT_ENTERED)
            forget(lease)
            return StartOutcome.Failed("native core unavailable: ${e.message}")
        } catch (e: Throwable) {
            // The call was entered: ownership of the fd is uncertain, so it
            // stays native and is never closed here (no double close).
            forget(lease)
            return StartOutcome.FailedInNative("native start threw: $e")
        }
        if (error != null) {
            lease.take(TunLease.Owner.NATIVE, TunLease.Owner.KOTLIN)
            release(lease, ReleasePath.REJECTED)
            forget(lease)
            return StartOutcome.Failed(error)
        }
        forget(lease)
        val late = synchronized(this) { revoked || lease.epoch != epoch }
        return if (late) StartOutcome.StartedAfterRevocation else StartOutcome.Started
    }

    /**
     * The system revoked consent: refuse later starts and close every
     * Kotlin-owned lease. Returns the new epoch to report to Go.
     */
    fun revoke(): Long = fence(ReleasePath.REVOKED)

    /**
     * The service is being destroyed: as [revoke], and for good, since no
     * later [grant] reopens the gate. Never blocks on a start in flight.
     */
    fun destroy(): Long = fence(ReleasePath.DESTROYED)

    private fun fence(path: ReleasePath): Long {
        val (next, owned) = synchronized(this) {
            revoked = true
            if (path == ReleasePath.DESTROYED) destroyed = true
            ++epoch to leases.toList().also { leases.clear() }
        }
        owned.forEach { release(it, path) }
        return next
    }

    /** New consent; starts admitted before it stay invalid. Returns the new epoch. */
    @Synchronized
    fun grant(): Long {
        if (!destroyed) revoked = false
        return ++epoch
    }

    /** Closes a Kotlin-owned [lease] whose start was given up before the native call. */
    fun abandon(lease: TunLease) {
        release(lease, ReleasePath.NOT_ENTERED)
        forget(lease)
    }

    @Synchronized
    private fun forget(lease: TunLease) {
        leases.removeAll { it === lease }
    }

    /** Closes [lease] if, and only if, Kotlin still owns it. */
    private fun release(lease: TunLease, path: ReleasePath) {
        if (!lease.take(TunLease.Owner.KOTLIN, TunLease.Owner.CLOSED)) return
        val error = try {
            closeFd(lease.fd)
            null
        } catch (e: Exception) {
            e.toString()
        }
        synchronized(this) { log += FdRelease(lease.fd, lease.instance, lease.epoch, path, error) }
    }
}
