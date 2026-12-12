package io.github.seweratian.mimox.core

/**
 * One short lock for a service's destroy and everything that must not
 * happen after it starts: creating the media session, entering the
 * foreground, posting the card. [ifAlive] and [destroy] never overlap, so
 * whatever [ifAlive] made before the destroy is there for its release to
 * take, and nothing is made after. Holders do short framework calls only,
 * never JNI or I/O. Plain Kotlin: JVM unit tests.
 */
class DestroyFence {
    private val lock = Any()

    @Volatile
    var destroyed = false
        private set

    /** Runs [block] unless destroyed; null when it did not run. */
    fun <T> ifAlive(block: () -> T): T? = synchronized(lock) {
        if (destroyed) null else block()
    }

    /** Marks destroyed, then [release]s, atomically with every [ifAlive]. */
    fun destroy(release: () -> Unit) = synchronized(lock) {
        destroyed = true
        release()
    }
}
