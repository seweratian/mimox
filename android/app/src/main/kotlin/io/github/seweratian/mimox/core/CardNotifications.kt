package io.github.seweratian.mimox.core

import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.content.Context
import android.content.Intent
import android.graphics.Bitmap
import android.graphics.Canvas
import android.graphics.drawable.Icon
import android.media.MediaMetadata
import android.media.session.MediaSession
import android.media.session.PlaybackState
import android.os.Build
import android.os.Handler
import io.github.seweratian.mimox.MainActivity
import io.github.seweratian.mimox.R

internal const val DESTROYED = "the VPN service was destroyed"

fun ensureNotificationChannels(ctx: Context) {
    val nm = ctx.getSystemService(NotificationManager::class.java)
    // Native / media card channel: default importance, completely silent.
    nm.createNotificationChannel(
        NotificationChannel(CoreProtocol.CHANNEL_CARD, ctx.getString(R.string.core_channel), NotificationManager.IMPORTANCE_DEFAULT).apply {
            setSound(null, null)
            enableVibration(false)
            enableLights(false)
            setShowBadge(false)
        },
    )
    // Plain speed-only channel: low importance (no sound, no pop-up).
    nm.createNotificationChannel(
        NotificationChannel(CoreProtocol.CHANNEL_PLAIN, ctx.getString(R.string.core_channel_plain), NotificationManager.IMPORTANCE_LOW).apply {
            setShowBadge(false)
        },
    )
}

/**
 * Builds the notification of the VPN service in the style the user chose:
 * a native control card, a media card with a [MediaSession], or a plain line.
 */
internal class CardNotifications(
    private val context: Context,
    private val main: Handler,
    private val fence: DestroyFence,
    private val controls: MediaSession.Callback,
) {
    private enum class Link { CONNECTING, CONNECTED, OFF }

    val style: String get() = CoreProtocol.readCardMode(context)

    @Volatile private var session: MediaSession? = null

    private val art: Bitmap by lazy {
        val size = 192
        Bitmap.createBitmap(size, size, Bitmap.Config.ARGB_8888).also { bitmap ->
            context.getDrawable(R.mipmap.ic_launcher)!!.apply {
                setBounds(0, 0, size, size)
                draw(Canvas(bitmap))
            }
        }
    }

    /** The media card's session; null once destroying, so none outlives the service. */
    private fun session(): MediaSession? = fence.ifAlive {
        val s = session ?: MediaSession(context, "MimoX").also {
            it.setCallback(controls, main)
            session = it
        }
        s.apply { isActive = true }
    }

    fun deactivateSession() {
        session?.isActive = false
    }

    fun releaseSession() {
        session?.release()
        session = null
    }

    fun connecting(): Notification {
        val title = context.getString(R.string.core_connecting)
        return if (style == CoreProtocol.CARD_MODE_PLAIN) plain(title) else card(Link.CONNECTING, title, title)
    }

    /** [steps]: the primary group has nodes to step through. */
    fun connected(node: String?, rates: String?, steps: Boolean): Notification {
        val style = style
        val hint = context.getString(R.string.core_native_connected_text)
        val text = if (style == CoreProtocol.CARD_MODE_NATIVE) {
            node ?: hint
        } else {
            listOfNotNull(node, rates).joinToString(" · ").ifEmpty { hint }
        }
        if (style == CoreProtocol.CARD_MODE_PLAIN) return plain(text)
        return card(Link.CONNECTED, context.getString(R.string.core_on_title), text, steps)
    }

    /**
     * After a disconnect: shows state only and never calls
     * VpnService.prepare(), which would take the consent back from another
     * active VPN app. Its Connect opens [TileConnectActivity], which asks for
     * consent if needed.
     */
    fun off(error: String?): Notification =
        card(Link.OFF, context.getString(R.string.core_off_title), error ?: context.getString(R.string.core_off_text))

    /**
     * Connected: previous node, disconnect, next node. Off: connect, and hide
     * takes the card away.
     */
    private fun card(link: Link, title: String, text: String, steps: Boolean = false): Notification {
        val media = style == CoreProtocol.CARD_MODE_MEDIA
        val b = Notification.Builder(context, CoreProtocol.CHANNEL_CARD)
            .setSmallIcon(R.drawable.ic_tile)
            .setLargeIcon(art)
            .setContentTitle(title)
            .setContentText(text)
            .setContentIntent(openApp())
            .setOngoing(true)
            .setOnlyAlertOnce(true)
            .setShowWhen(false)
            .setVisibility(Notification.VISIBILITY_PUBLIC)
        var actions = 0
        fun add(icon: Int, label: Int, intent: PendingIntent) {
            b.addAction(Notification.Action.Builder(Icon.createWithResource(context, icon), context.getString(label), intent).build())
            actions++
        }
        if (steps) {
            add(R.drawable.ic_prev, if (media) R.string.core_prev else R.string.core_prev_short, command(5, CoreProtocol.ACTION_NODE_PREV))
        }
        when (link) {
            Link.CONNECTED -> add(R.drawable.ic_pause, R.string.core_disconnect, command(1, CoreProtocol.ACTION_STOP))
            Link.OFF -> add(R.drawable.ic_play, R.string.core_connect, connect())
            Link.CONNECTING -> {}
        }
        if (steps) {
            add(R.drawable.ic_next, if (media) R.string.core_next else R.string.core_next_short, command(6, CoreProtocol.ACTION_NODE_NEXT))
        }
        val compact = IntArray(actions) { it }
        if (link == Link.OFF) add(R.drawable.ic_close, R.string.core_hide, command(4, CoreProtocol.ACTION_HIDE_CARD))
        if (media) {
            val s = session() ?: throw IllegalStateException(DESTROYED)
            describe(s, link, title, text, steps)
            b.setStyle(Notification.MediaStyle().setMediaSession(s.sessionToken).setShowActionsInCompactView(*compact))
        } else {
            deactivateSession()
            b.setWhen(System.currentTimeMillis()).setSortKey("0000_mimox")
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.S) {
                b.setForegroundServiceBehavior(Notification.FOREGROUND_SERVICE_IMMEDIATE)
            }
        }
        return b.build()
    }

    private fun describe(s: MediaSession, link: Link, title: String, text: String, steps: Boolean) {
        s.setMetadata(
            MediaMetadata.Builder()
                .putString(MediaMetadata.METADATA_KEY_TITLE, title)
                .putString(MediaMetadata.METADATA_KEY_ARTIST, text)
                .putBitmap(MediaMetadata.METADATA_KEY_ALBUM_ART, art)
                .build(),
        )
        var actions = PlaybackState.ACTION_PLAY or PlaybackState.ACTION_PAUSE or PlaybackState.ACTION_PLAY_PAUSE
        if (steps) actions = actions or PlaybackState.ACTION_SKIP_TO_NEXT or PlaybackState.ACTION_SKIP_TO_PREVIOUS
        val state = when (link) {
            Link.CONNECTING -> PlaybackState.STATE_BUFFERING
            Link.CONNECTED -> PlaybackState.STATE_PLAYING
            Link.OFF -> PlaybackState.STATE_PAUSED
        }
        s.setPlaybackState(
            PlaybackState.Builder()
                .setActions(actions)
                .setState(state, PlaybackState.PLAYBACK_POSITION_UNKNOWN, if (link == Link.CONNECTED) 1f else 0f)
                .build(),
        )
    }

    /** MimoX, the node and the speed; Disconnect when expanded. */
    private fun plain(text: String): Notification {
        deactivateSession()
        return Notification.Builder(context, CoreProtocol.CHANNEL_PLAIN)
            .setSmallIcon(R.drawable.ic_tile)
            .setContentTitle("MimoX")
            .setContentText(text)
            .setContentIntent(openApp())
            .setOngoing(true)
            .setOnlyAlertOnce(true)
            .setShowWhen(false)
            .addAction(Notification.Action.Builder(null, context.getString(R.string.core_disconnect), command(1, CoreProtocol.ACTION_STOP)).build())
            .build()
    }

    private fun openApp() = PendingIntent.getActivity(
        context, 0, Intent(context, MainActivity::class.java),
        PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT,
    )

    private fun connect() = PendingIntent.getActivity(
        context, 3,
        Intent(context, TileConnectActivity::class.java)
            .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_ACTIVITY_SINGLE_TOP),
        PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT,
    )

    private fun command(request: Int, action: String) = PendingIntent.getService(
        context, request, Intent(context, CoreVpnService::class.java).setAction(action), PendingIntent.FLAG_IMMUTABLE,
    )
}
