package io.github.seweratian.mimox.core

import android.app.PendingIntent
import android.content.Intent
import android.graphics.drawable.Icon
import android.net.VpnService
import android.os.Build
import android.service.quicksettings.Tile
import android.service.quicksettings.TileService
import android.util.Log
import io.github.seweratian.mimox.MainActivity
import io.github.seweratian.mimox.R
import io.github.seweratian.mimox.core.CoreProtocol.State
import io.github.seweratian.mimox.v3.V3AndroidFiles

/**
 * Quick settings tile: connect / disconnect the V3 session without opening
 * MimoX. Runs in `:core` with the VPN service, so it reads the live state
 * directly. A connect starts the profile the last V3 session ran
 * (CoreVpnService ACTION_V3_CONNECT); a disconnect is the control plane's
 * `stop` (ACTION_STOP).
 *
 * Vendor systems (HyperOS / MIUI, ColorOS, OriginOS, …) may refuse a
 * foreground service started from the background, or need the VPN consent
 * again: then the tile opens MimoX with [ACTION_TILE_CONNECT], and the app,
 * now in the foreground, asks for consent if needed and connects.
 */
class CoreTileService : TileService() {

    override fun onTileAdded() {
        runCatching { CoreProtocol.tileFlag(this).writeText("1") }
        update()
    }

    override fun onTileRemoved() {
        runCatching { CoreProtocol.tileFlag(this).delete() }
    }

    override fun onStartListening() {
        // Seen at least once in the panel: it is added, whatever the ROM
        // reported through onTileAdded.
        runCatching { CoreProtocol.tileFlag(this).writeText("1") }
        update()
    }

    override fun onClick() {
        when {
            stoppable() -> runCatching {
                startService(Intent(this, CoreVpnService::class.java).setAction(CoreProtocol.ACTION_STOP))
            }.onFailure { Log.w(TAG, "stop from tile: $it") }
            CoreVpnService.current == State.STOPPING -> Unit
            else -> if (isLocked) unlockAndRun { connect() } else connect()
        }
        update()
    }

    /**
     * Connected or connecting, or a V3 session a failed stop left holding
     * the VPN (a resource UNKNOWN): a tap stops, and so retries the stop.
     */
    private fun stoppable(): Boolean =
        CoreVpnService.current == State.RUNNING || CoreVpnService.current == State.STARTING ||
            CoreVpnService.ownership.v3Holds

    private fun connect() {
        // No consent: MimoX asks for it, then connects. No V3 session yet: MimoX opens.
        val known = V3AndroidFiles.lastProfile(filesDir) != null
        if (VpnService.prepare(this) != null || !known) {
            openApp(connect = known)
            return
        }
        runCatching {
            startForegroundService(Intent(this, CoreVpnService::class.java).setAction(CoreProtocol.ACTION_V3_CONNECT))
        }.onFailure {
            // ForegroundServiceStartNotAllowedException and vendor variants.
            Log.w(TAG, "start from tile refused, opening MimoX: $it")
            openApp(connect = true)
        }
    }

    private fun openApp(connect: Boolean) {
        val i = Intent(this, MainActivity::class.java).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_ACTIVITY_SINGLE_TOP)
        if (connect) i.action = CoreProtocol.ACTION_TILE_CONNECT
        runCatching {
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.UPSIDE_DOWN_CAKE) {
                startActivityAndCollapse(
                    PendingIntent.getActivity(this, 1, i, PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT),
                )
            } else {
                @Suppress("DEPRECATION")
                startActivityAndCollapse(i)
            }
        }.onFailure { Log.w(TAG, "open app from tile: $it") }
    }

    private fun update() {
        val t = qsTile ?: return
        val s = CoreVpnService.current
        t.state = if (stoppable()) Tile.STATE_ACTIVE else Tile.STATE_INACTIVE
        t.label = getString(R.string.tile_label)
        // Set every time: some vendor panels show a blank tile otherwise.
        t.icon = Icon.createWithResource(this, R.drawable.ic_tile)
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) {
            t.subtitle = when (s) {
                State.RUNNING -> CoreVpnService.activeNode ?: getString(R.string.tile_on)
                State.STARTING -> getString(R.string.core_connecting)
                else -> getString(if (stoppable()) R.string.tile_on else R.string.tile_off)
            }
        }
        runCatching { t.updateTile() }
    }

    private companion object {
        const val TAG = "MimoXTile"
    }
}
