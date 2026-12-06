package io.github.seweratian.mimox.core

/**
 * The session facts of one state frame (M4-AND-01), read only. Every field
 * comes from one read of the service's values: [auth] is derived from the
 * same [coreRun] the frame carries, so a frame never says granted with no
 * core, nor the reverse. Plain Kotlin, no Android types: JVM unit tests.
 *
 * auth is never asked of the system: for an app the user consented to
 * before, VpnService.prepare makes it the prepared VPN again, taking the VPN
 * from another app; these facts are read only.
 */
data class SessionFrame(
    val instance: String,
    val generation: Int,
    val coreRun: Int,
    /** "revoked" (since the last start), "granted" (its core runs), null (unknown). */
    val auth: String?,
) {
    companion object {
        /**
         * [coreRun] is the one read of the worker's value for this frame.
         * A revoke since the last start wins over a core that still runs
         * (the stop it starts has not reached the worker yet).
         */
        fun of(instance: String, generation: Int, coreRun: Int, revoked: Boolean) = SessionFrame(
            instance = instance,
            generation = generation,
            coreRun = coreRun,
            auth = when {
                revoked -> "revoked"
                coreRun >= 0 -> "granted"
                else -> null
            },
        )
    }
}
