package io.github.seweratian.mimox.core

import android.content.Context
import java.io.File

/** Shared constants between the UI process and the `:core` process. */
object CoreProtocol {
    // Intent actions (UI -> service)
    const val ACTION_STOP = "io.github.seweratian.mimox.core.STOP"
    // Notification ◀ ▶: the card's group to the previous / next node.
    const val ACTION_NODE_PREV = "io.github.seweratian.mimox.core.NODE_PREV"
    const val ACTION_NODE_NEXT = "io.github.seweratian.mimox.core.NODE_NEXT"
    // Notification "隐藏": take the connect / disconnect card away.
    const val ACTION_HIDE_CARD = "io.github.seweratian.mimox.core.HIDE_CARD"
    // UI / NodeTile -> service: rebuild notification and refresh tiles immediately.
    const val ACTION_REFRESH_NOTIFICATION = "io.github.seweratian.mimox.core.REFRESH_NOTIFICATION"
    // Bind action for the request Messenger (distinct from VpnService.SERVICE_INTERFACE)
    const val ACTION_BIND_STATE = "io.github.seweratian.mimox.core.BIND_STATE"
    // V3 control plane actions (opt-in; never triggered by default builds)
    const val ACTION_V3_START_CONTROL_PLANE = "io.github.seweratian.mimox.core.V3_START_CONTROL_PLANE"
    const val ACTION_V3_VPN_GRANTED = "io.github.seweratian.mimox.core.V3_VPN_GRANTED"
    const val ACTION_V3_STOP_CONTROL_PLANE = "io.github.seweratian.mimox.core.V3_STOP_CONTROL_PLANE"
    // Tile / card / boot -> service: connect V3 with the profile its last session ran (V3-R2).
    const val ACTION_V3_CONNECT = "io.github.seweratian.mimox.core.V3_CONNECT"

    // Messenger requests: V3 control plane lifecycle & consent (UI -> :core over ACTION_BIND_STATE): reply what+100 with {req_id, error?}
    const val MSG_V3_ENSURE_CONTROL_PLANE = 30
    const val MSG_V3_VPN_GRANTED = 31
    const val REPLY_OFFSET = 100
    const val KEY_REQ_ID = "req_id"
    const val KEY_ERROR = "error"

    enum class State { IDLE, STARTING, RUNNING }

    /** Per-app routing (SPEC §6.1). Allowed/disallowed must never be mixed. */
    enum class AppMode { ALL, DENY, ALLOW }

    // Files: the app-private files dir is only readable by our uid, which is what
    // protects the unix controller socket (mihomo ignores the secret there).
    fun runDir(ctx: Context) = File(ctx.filesDir, "run").apply { mkdirs() }

    /** Notification channel IDs (shared with MainActivity for channel settings deep-link). */
    const val CHANNEL_CARD = "card"
    const val CHANNEL_PLAIN = "status"

    /** Notification card modes: native control card | media player card | plain speed-only. */
    const val CARD_MODE_NATIVE = "native"
    const val CARD_MODE_MEDIA = "media"
    const val CARD_MODE_PLAIN = "plain"

    /** Present once the quick settings tile was added (written by the tile). */
    fun tileFlag(ctx: Context) = File(runDir(ctx), "tile-added")

    /** Present once the node-switcher quick settings tile was added. */
    fun nodeTileFlag(ctx: Context) = File(runDir(ctx), "node-tile-added")

    /** Present when the user turned the media card off (legacy flag, pre-1.0.1). */
    fun plainCardFlag(ctx: Context) = File(runDir(ctx), "plain-card")

    /** Stores the selected notification style: native | media | plain. */
    fun cardModeFile(ctx: Context) = File(runDir(ctx), "card-mode")

    fun readCardMode(ctx: Context): String {
        val f = cardModeFile(ctx)
        if (f.exists()) {
            val v = runCatching { f.readText().trim() }.getOrNull()
            if (v == CARD_MODE_NATIVE || v == CARD_MODE_MEDIA || v == CARD_MODE_PLAIN) return v
        }
        return if (plainCardFlag(ctx).exists()) CARD_MODE_PLAIN else CARD_MODE_NATIVE
    }

    fun writeCardMode(ctx: Context, mode: String) {
        val normalized = when (mode) {
            CARD_MODE_MEDIA -> CARD_MODE_MEDIA
            CARD_MODE_PLAIN -> CARD_MODE_PLAIN
            else -> CARD_MODE_NATIVE
        }
        runCatching { cardModeFile(ctx).writeText(normalized) }
        runCatching { plainCardFlag(ctx).delete() }
    }
}
