package io.github.seweratian.mimox.core

import android.content.Intent
import android.graphics.drawable.Icon
import android.os.Build
import android.service.quicksettings.Tile
import android.util.Log
import io.github.seweratian.mimox.R
import io.github.seweratian.mimox.core.CoreProtocol.State

/**
 * Quick settings tile: connect / disconnect the V3 session without opening
 * MimoX. Runs in `:core` with the VPN service, so it reads the live state
 * directly. A connect starts the profile the last V3 session ran
 * (CoreVpnService ACTION_V3_CONNECT); a disconnect is the control plane's
 * `stop` (ACTION_STOP).
 */
class CoreTileService : MimoTileService() {

    override fun addedFlag() = CoreProtocol.tileFlag(this)

    override fun onClick() {
        when {
            stoppable() -> runCatching {
                startService(Intent(this, CoreVpnService::class.java).setAction(CoreProtocol.ACTION_STOP))
            }.onFailure { Log.w(TAG, "stop from tile: $it") }
            else -> unlocked { connect() }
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

    override fun update() {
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
}
