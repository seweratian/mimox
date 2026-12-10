package io.github.seweratian.mimox.core

/**
 * The one default-network callback `:core` holds. The slot is filled only
 * once the system took the callback and emptied only once it gave it back,
 * so a failed unregister keeps the callback for the next stop to retry.
 * Errors reach the caller. Plain Kotlin over [T], so JVM tests need no
 * Android types.
 */
internal class NetworkCallbackSlot<T : Any>(
    private val systemRegister: (T) -> Unit,
    private val systemUnregister: (T) -> Unit,
) {
    private val lock = Any()
    private var current: T? = null

    val registered: Boolean get() = synchronized(lock) { current != null }

    /** Registers the callback [make] builds, unless one is registered already. */
    fun register(make: () -> T) = synchronized(lock) {
        if (current != null) return
        val cb = make()
        systemRegister(cb)
        current = cb
    }

    /**
     * Unregisters the callback, if any. An IllegalArgumentException means
     * the system no longer holds it, which is what unregistering wants.
     */
    fun unregister() = synchronized(lock) {
        val cb = current ?: return
        try {
            systemUnregister(cb)
        } catch (_: IllegalArgumentException) {
        }
        current = null
    }
}
