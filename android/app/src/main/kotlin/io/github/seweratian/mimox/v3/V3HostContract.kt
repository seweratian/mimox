package io.github.seweratian.mimox.v3

import java.util.concurrent.atomic.AtomicReference

/**
 * The Kotlin half of the V3 host contract with the Go adapter
 * controlplane/adapter/androidhost. Plain Kotlin without Android types, so
 * the rules here run as JVM unit tests. Nothing in this package is wired
 * into CoreVpnService yet (V3-D3b).
 */

/** One host resource as Go reads it back (session.Resource* values). */
enum class V3Resource(val wire: String) {
    ON("on"),
    OFF("off"),
    STARTING("starting"),
    STOPPING("stopping"),
    UNKNOWN("unknown"),
}

/** VPN consent as the host reports it. */
enum class V3Grant(val wire: String) {
    GRANTED("granted"),
    REVOKED("revoked"),
    UNKNOWN("unknown"),
}

/**
 * Independent readback of the three resources. Go reaches Idle only when all
 * three are confirmed [V3Resource.OFF]; anything else keeps it Degraded.
 */
data class V3HostState(
    val grant: V3Grant,
    val deploymentId: String?,
    val vpnInterface: V3Resource,
    val foregroundService: V3Resource,
    val core: V3Resource,
) {
    val allStopped: Boolean
        get() = vpnInterface == V3Resource.OFF &&
            foregroundService == V3Resource.OFF &&
            core == V3Resource.OFF

    fun toJson(): String = buildString {
        append("{\"grant\":").append(V3Json.quote(grant.wire))
        if (deploymentId != null) append(",\"deploymentId\":").append(V3Json.quote(deploymentId))
        append(",\"vpnInterface\":").append(V3Json.quote(vpnInterface.wire))
        append(",\"foregroundService\":").append(V3Json.quote(foregroundService.wire))
        append(",\"coreResource\":").append(V3Json.quote(core.wire))
        append('}')
    }

    companion object {
        val IDLE = V3HostState(V3Grant.UNKNOWN, null, V3Resource.OFF, V3Resource.OFF, V3Resource.OFF)
    }
}

/** A structured refusal returned to Go, such as PermissionDenied. */
class V3HostException(val code: String, message: String) : Exception(message)

/**
 * What the platform does for Go. Each call is synchronous on a thread Go
 * chose, so implementations must not wait for a thread that is itself
 * blocked in a V3ControlPlaneBridge call. Requests are the Go JSON of
 * androidhost.StartRequest.
 */
interface V3HostDelegate {
    fun probe(request: String)
    fun setMode(request: String)
    fun validate(request: String)
    fun start(request: String)
    fun stop()
    fun observe(): V3HostState
}

/** Until V3-D3b wires the VPN service, the V3 host runs nothing. */
object V3UnwiredHost : V3HostDelegate {
    private fun refuse(): Nothing =
        throw V3HostException("NotWired", "the V3 Android host is not connected to the VPN service yet")

    override fun probe(request: String) = refuse()
    override fun setMode(request: String) = refuse()
    override fun validate(request: String) = refuse()
    override fun start(request: String) = refuse()
    override fun stop() = Unit
    override fun observe() = V3HostState.IDLE
}

/** Encodes host replies as the JSON jniHost.call decodes. */
object V3HostCalls {
    fun dispatch(delegate: V3HostDelegate, op: String, request: String): String = try {
        when (op) {
            "probe" -> delegate.probe(request).let { "{}" }
            "setMode" -> delegate.setMode(request).let { "{}" }
            "validate" -> delegate.validate(request).let { "{}" }
            "start" -> delegate.start(request).let { "{}" }
            "stop" -> delegate.stop().let { "{}" }
            "observe" -> "{\"state\":${delegate.observe().toJson()}}"
            else -> error("UnknownOperation", "unknown host operation $op")
        }
    } catch (e: V3HostException) {
        error(e.code, e.message ?: e.code)
    } catch (e: Exception) {
        // Never let an exception cross back into JNI: Go would only see silence.
        error("HostFailed", e.toString())
    }

    private fun error(code: String, message: String) =
        "{\"error\":{\"code\":${V3Json.quote(code)},\"message\":${V3Json.quote(message)}}}"
}

/** Minimal JSON string encoding; org.json is a stub in JVM unit tests. */
object V3Json {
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
enum class V3ReleasePath {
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
data class V3FdRelease(val fd: Int, val instance: Long, val epoch: Long, val path: V3ReleasePath, val error: String?)

/**
 * One established TUN descriptor. Ownership moves Kotlin → native exactly
 * once; only a Kotlin-owned lease is ever closed, and only once. Leases are
 * told apart by [instance]: the kernel reuses fd numbers.
 */
class V3TunLease internal constructor(val fd: Int, val epoch: Long, val instance: Long) {
    internal enum class Owner { KOTLIN, NATIVE, CLOSED }

    internal val owner = AtomicReference(Owner.KOTLIN)

    internal fun take(from: Owner, to: Owner) = owner.compareAndSet(from, to)

    val ownedByNative: Boolean get() = owner.get() == Owner.NATIVE
    val closed: Boolean get() = owner.get() == Owner.CLOSED
}

/** Outcome of [V3VpnGate.start]. */
sealed class V3StartOutcome {
    object Started : V3StartOutcome()
    /** The native core took the fd, but a revocation won meanwhile: stop the core. */
    object StartedAfterRevocation : V3StartOutcome()
    data class Refused(val reason: String) : V3StartOutcome()
    data class Failed(val error: String) : V3StartOutcome()
    /**
     * The native call threw after it was entered: whether the core kept the
     * fd is unknown, so Kotlin never closes it. The caller must force-stop
     * the core (which closes it if it holds it) and every other resource.
     */
    data class FailedInNative(val error: String) : V3StartOutcome()
}

/**
 * The R6 fence of the Android host: a revocation wins over every start still
 * in flight. The gate is the only source of grant epochs: every [grant] and
 * [revoke] names a new one, which the Go adapter adopts through
 * V3ControlPlaneBridge and puts in each start request. [closeFd] closes a
 * raw descriptor (ParcelFileDescriptor.adoptFd(fd).close() on a device).
 */
class V3VpnGate(private val closeFd: (Int) -> Unit) {
    private var epoch = 0L
    private var revoked = false
    private var destroyed = false
    private var nextInstance = 0L
    private val leases = mutableListOf<V3TunLease>()
    private val log = mutableListOf<V3FdRelease>()

    val releases: List<V3FdRelease> @Synchronized get() = log.toList()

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
    fun adopt(startEpoch: Long, fd: Int): V3TunLease? {
        val lease: V3TunLease
        synchronized(this) {
            lease = V3TunLease(fd, startEpoch, ++nextInstance)
            if (!revoked && startEpoch == epoch) {
                leases += lease
                return lease
            }
        }
        release(lease, V3ReleasePath.LATE)
        return null
    }

    /**
     * Hands [lease] to [nativeStart], which returns null on success or an
     * error after which the descriptor is Kotlin's again (the current ABI).
     */
    fun start(lease: V3TunLease, nativeStart: (Int) -> String?): V3StartOutcome {
        val admitted = synchronized(this) {
            !revoked && lease.epoch == epoch && lease.take(V3TunLease.Owner.KOTLIN, V3TunLease.Owner.NATIVE)
        }
        if (!admitted) {
            release(lease, V3ReleasePath.LATE)
            forget(lease)
            return V3StartOutcome.Refused("VPN permission was revoked before the start")
        }
        val error = try {
            nativeStart(lease.fd)
        } catch (e: UnsatisfiedLinkError) {
            lease.take(V3TunLease.Owner.NATIVE, V3TunLease.Owner.KOTLIN)
            release(lease, V3ReleasePath.NOT_ENTERED)
            forget(lease)
            return V3StartOutcome.Failed("native core unavailable: ${e.message}")
        } catch (e: Throwable) {
            // The call was entered: ownership of the fd is uncertain, so it
            // stays native and is never closed here (no double close).
            forget(lease)
            return V3StartOutcome.FailedInNative("native start threw: $e")
        }
        if (error != null) {
            lease.take(V3TunLease.Owner.NATIVE, V3TunLease.Owner.KOTLIN)
            release(lease, V3ReleasePath.REJECTED)
            forget(lease)
            return V3StartOutcome.Failed(error)
        }
        forget(lease)
        val late = synchronized(this) { revoked || lease.epoch != epoch }
        return if (late) V3StartOutcome.StartedAfterRevocation else V3StartOutcome.Started
    }

    /**
     * The system revoked consent: refuse later starts and close every
     * Kotlin-owned lease. Returns the new epoch to report to Go.
     */
    fun revoke(): Long = fence(V3ReleasePath.REVOKED)

    /**
     * The service is being destroyed: as [revoke], and for good, since no
     * later [grant] reopens the gate. Never blocks on a start in flight.
     */
    fun destroy(): Long = fence(V3ReleasePath.DESTROYED)

    private fun fence(path: V3ReleasePath): Long {
        val (next, owned) = synchronized(this) {
            revoked = true
            if (path == V3ReleasePath.DESTROYED) destroyed = true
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
    fun abandon(lease: V3TunLease) {
        release(lease, V3ReleasePath.NOT_ENTERED)
        forget(lease)
    }

    @Synchronized
    private fun forget(lease: V3TunLease) {
        leases.removeAll { it === lease }
    }

    /** Closes [lease] if, and only if, Kotlin still owns it. */
    private fun release(lease: V3TunLease, path: V3ReleasePath) {
        if (!lease.take(V3TunLease.Owner.KOTLIN, V3TunLease.Owner.CLOSED)) return
        val error = try {
            closeFd(lease.fd)
            null
        } catch (e: Exception) {
            e.toString()
        }
        synchronized(this) { log += V3FdRelease(lease.fd, lease.instance, lease.epoch, path, error) }
    }
}
