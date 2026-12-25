package io.github.seweratian.mimox.core

import android.app.Notification
import android.app.NotificationManager
import android.app.Service
import android.content.pm.ServiceInfo
import android.media.session.MediaSession
import android.os.Build
import android.os.Handler
import io.github.seweratian.mimox.v3.V3CardPoller
import io.github.seweratian.mimox.v3.V3ControlPlaneBridge
import io.github.seweratian.mimox.v3.V3LocalSocketTransport
import io.github.seweratian.mimox.v3.V3NodeGroup
import java.util.concurrent.Executors

/**
 * The service's place in the foreground and its notification: entered with a
 * session, kept current while the core runs, and left behind with a Connect
 * button unless the style is plain. On the main thread, except
 * [enterForeground] and [leaveForeground], which Go threads call too.
 */
internal class SessionCard(
    private val service: Service,
    private val main: Handler,
    private val fence: DestroyFence,
    /** The core runs. */
    private val running: () -> Boolean,
    /** Nothing is held or under way: the service may hide its card and go. */
    private val idle: () -> Boolean,
    connect: () -> Unit,
    disconnect: () -> Unit,
    step: (Int) -> Unit,
) {
    private val notifications = CardNotifications(
        service, main, fence,
        object : MediaSession.Callback() {
            override fun onPlay() = connect()
            override fun onPause() = disconnect()
            override fun onStop() = disconnect()
            override fun onSkipToNext() = step(1)
            override fun onSkipToPrevious() = step(-1)
        },
    )
    private val manager get() = service.getSystemService(NotificationManager::class.java)

    /** The control plane's periodic reads: one round at a time, cut on destroy. */
    private val poller by lazy {
        val transport = V3LocalSocketTransport(V3ControlPlaneBridge.socket(service.filesDir).absolutePath)
        V3CardPoller(Executors.newSingleThreadExecutor(), { main.post(it) }, transport, transport::close)
    }

    @Volatile private var foreground = false
    private var showing = false

    /** The last rates line, kept between ticks. */
    @Volatile private var rates: String? = null

    /** The primary group has nodes to step through. */
    @Volatile private var steps = false
    private var ticks = 0

    /** [busy] while a connect from a tile, the card or boot is under way. Throws when refused. */
    fun enterForeground(busy: Boolean = false) {
        check(!fence.destroyed) { DESTROYED }
        ensureNotificationChannels(service)
        val n = if (busy) notifications.connecting() else notifications.connected(CoreVpnService.activeNode, null, steps)
        // Atomic with onDestroy: entered before it (and left by it), or refused.
        fence.ifAlive {
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.UPSIDE_DOWN_CAKE) {
                service.startForeground(NOTIFICATION_ID, n, ServiceInfo.FOREGROUND_SERVICE_TYPE_SPECIAL_USE)
            } else {
                service.startForeground(NOTIFICATION_ID, n)
            }
            foreground = true
        } ?: throw IllegalStateException(DESTROYED)
        if (!busy) main.post(::follow)
    }

    /** The end of a session; the card styles stay with a Connect button. Throws when refused. */
    fun leaveForeground() {
        main.removeCallbacks(tick)
        service.stopForeground(Service.STOP_FOREGROUND_REMOVE)
        runCatching { manager.cancel(NOTIFICATION_ID) }
        foreground = false
        main.post { showIdle(null) }
    }

    fun dropForeground() {
        if (foreground && runCatching { service.stopForeground(Service.STOP_FOREGROUND_REMOVE) }.isSuccess) foreground = false
    }

    /** Takes the notification away. */
    fun clear() {
        dropForeground()
        manager.cancel(NOTIFICATION_ID)
        showing = false
    }

    /** The user hid the card; true when nothing keeps the service. */
    fun hide(): Boolean {
        showing = false
        manager.cancel(NOTIFICATION_ID)
        if (!idle()) return false
        notifications.deactivateSession()
        dropForeground()
        return true
    }

    /** Rebuilds for another style or node; false when nothing is left to show. */
    fun refresh(): Boolean {
        val style = notifications.style
        if (style != CoreProtocol.CARD_MODE_MEDIA) notifications.deactivateSession()
        if (running()) {
            follow()
            CoreVpnService.refreshTiles(service)
            return true
        }
        if (!idle()) return true
        if (style == CoreProtocol.CARD_MODE_PLAIN) return !hide()
        return showing && showIdle(null)
    }

    /** The card of an ended session, with why it could not start; false when nothing is shown. */
    fun showIdle(error: String?): Boolean {
        if (fence.destroyed || !idle()) return false
        if (notifications.style == CoreProtocol.CARD_MODE_PLAIN) {
            showing = false
            return false
        }
        showing = true
        ensureNotificationChannels(service)
        return runCatching { notify(notifications.off(error)) }.isSuccess
    }

    /** Shows the node and rates known now. */
    fun update() {
        fence.ifAlive {
            if (!running()) return@ifAlive
            showing = true
            runCatching { notify(notifications.connected(CoreVpnService.activeNode, rates, steps)) }
        }
    }

    fun releaseSession() = notifications.releaseSession()

    fun close() {
        poller.close()
        showing = false
    }

    private fun notify(n: Notification) = manager.notify(NOTIFICATION_ID, n)

    /** Shows the session now and keeps it current. */
    private fun follow() {
        ticks = 0
        update()
        main.removeCallbacks(tick)
        main.post(tick)
    }

    /**
     * Every [TICK_MS]: the node every third tick and, for the media and plain
     * styles, the rates. The native card changes only when the node does, so
     * HyperOS / ColorOS / OriginOS do not rate-limit or fold it.
     */
    private val tick = object : Runnable {
        override fun run() {
            if (!running()) return
            val readNode = ticks++ % 3 == 0
            val readRates = notifications.style != CoreProtocol.CARD_MODE_NATIVE
            if (readNode || readRates) {
                poller.poll(
                    read = { api ->
                        // A failed read keeps what the card shows.
                        Read(
                            group = if (readNode) runCatching { api.primaryGroup() } else null,
                            traffic = if (readRates) runCatching { api.traffic() }.getOrNull() else null,
                        )
                    },
                    deliver = ::show,
                )
            }
            main.postDelayed(this, TICK_MS)
        }
    }

    private class Read(val group: Result<V3NodeGroup?>?, val traffic: Pair<Long, Long>?)

    private fun show(read: Read) {
        if (!running()) return
        var changed = false
        read.group?.onSuccess { g ->
            val node = g?.current?.takeIf { it.isNotEmpty() }
            val several = g != null && g.options.size > 1
            changed = node != CoreVpnService.activeNode || several != steps
            CoreVpnService.activeNode = node
            steps = several
        }
        val line = read.traffic?.let { (up, down) -> "↑ ${formatRate(up)}   ↓ ${formatRate(down)}" }
        if (line != null) rates = line
        if (changed || line != null) update()
        if (changed) CoreVpnService.refreshTiles(service)
    }

    private companion object {
        const val NOTIFICATION_ID = 1
        const val TICK_MS = 2000L

        fun formatRate(bytesPerSec: Long): String = when {
            bytesPerSec >= 1 shl 20 -> "%.1f MB/s".format(bytesPerSec / 1048576.0)
            bytesPerSec >= 1 shl 10 -> "%.1f KB/s".format(bytesPerSec / 1024.0)
            else -> "$bytesPerSec B/s"
        }
    }
}
