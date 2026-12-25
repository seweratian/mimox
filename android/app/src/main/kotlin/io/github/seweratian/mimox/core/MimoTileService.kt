package io.github.seweratian.mimox.core

import android.app.PendingIntent
import android.content.Intent
import android.net.VpnService
import android.os.Build
import android.service.quicksettings.TileService
import android.util.Log
import io.github.seweratian.mimox.MainActivity
import io.github.seweratian.mimox.v3.V3AndroidFiles
import java.io.File

/**
 * What both Quick Settings tiles do: record that they were added, and
 * connect the last profile. Vendor systems (HyperOS / MIUI, ColorOS,
 * OriginOS, …) may refuse a foreground service started from the background,
 * or need the VPN consent again: then the tile opens MimoX with
 * [TileConnectActivity], and the app, now in the foreground, asks for
 * consent if needed and connects.
 */
abstract class MimoTileService : TileService() {

    /** Exists while the tile is in the panel. */
    protected abstract fun addedFlag(): File

    protected abstract fun update()

    override fun onTileAdded() = seen()

    override fun onTileRemoved() {
        runCatching { addedFlag().delete() }
    }

    // Seen at least once in the panel: it is added, whatever the ROM
    // reported through onTileAdded.
    override fun onStartListening() = seen()

    private fun seen() {
        runCatching { addedFlag().writeText("1") }
        update()
    }

    /** Runs [action] once the device is unlocked. */
    protected fun unlocked(action: () -> Unit) = if (isLocked) unlockAndRun(action) else action()

    protected fun connect() {
        // No consent: MimoX asks for it, then connects. No session yet: MimoX opens.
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

    protected fun openApp(connect: Boolean) {
        val i = Intent(this, if (connect) TileConnectActivity::class.java else MainActivity::class.java)
            .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_ACTIVITY_SINGLE_TOP)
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

    protected companion object {
        const val TAG = "MimoXTile"
    }
}
