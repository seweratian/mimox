package io.github.seweratian.mimox.core

import android.app.AlertDialog
import android.app.PendingIntent
import android.content.Intent
import android.graphics.drawable.Icon
import android.net.VpnService
import android.os.Build
import android.os.Handler
import android.os.Looper
import android.service.quicksettings.Tile
import android.service.quicksettings.TileService
import android.util.Log
import android.widget.Toast
import io.github.seweratian.mimox.MainActivity
import io.github.seweratian.mimox.R
import io.github.seweratian.mimox.core.CoreProtocol.State
import io.github.seweratian.mimox.v3.V3AndroidFiles
import io.github.seweratian.mimox.v3.V3ControlPlaneBridge
import io.github.seweratian.mimox.v3.V3LocalSocketTransport
import io.github.seweratian.mimox.v3.V3NodeGroup
import io.github.seweratian.mimox.v3.V3SessionApi
import java.util.concurrent.Executors

/**
 * Second Quick Settings tile ("切换节点"): shows the current node in its
 * subtitle and opens a lightweight native Android AlertDialog right over
 * the Control Center (via [TileService.showDialog]) listing the nodes of
 * the V3 session's primary policy group (the first selector, as the home
 * page shows it). A pick is the control plane's `select` command.
 */
class NodeTileService : TileService() {

    private val main = Handler(Looper.getMainLooper())
    private val worker = Executors.newSingleThreadExecutor()

    private fun api() = V3SessionApi(V3LocalSocketTransport(V3ControlPlaneBridge.socket(filesDir).absolutePath))

    override fun onTileAdded() {
        runCatching { CoreProtocol.nodeTileFlag(this).writeText("1") }
        update()
    }

    override fun onTileRemoved() {
        runCatching { CoreProtocol.nodeTileFlag(this).delete() }
    }

    override fun onStartListening() {
        runCatching { CoreProtocol.nodeTileFlag(this).writeText("1") }
        update()
    }

    override fun onDestroy() {
        worker.shutdownNow()
        super.onDestroy()
    }

    override fun onClick() {
        if (isLocked) unlockAndRun { openPicker() } else openPicker()
    }

    private fun openPicker() {
        if (CoreVpnService.current != State.RUNNING) {
            val dlg = AlertDialog.Builder(this, android.R.style.Theme_DeviceDefault_Dialog_Alert)
                .setTitle(R.string.node_tile_label)
                .setMessage(R.string.node_tile_not_connected)
                .setPositiveButton(R.string.core_connect) { _, _ -> connect() }
                .setNegativeButton(android.R.string.cancel, null)
                .create()
            runCatching { showDialog(dlg) }.onFailure {
                Log.w(TAG, "showDialog (idle) failed: $it")
                openApp(connect = V3AndroidFiles.lastProfile(filesDir) != null)
            }
            return
        }
        runCatching {
            worker.execute {
                val group = runCatching { api().primaryGroup() }
                    .onFailure { Log.w(TAG, "read nodes: $it") }.getOrNull()
                main.post {
                    if (CoreVpnService.current != State.RUNNING) return@post
                    if (group == null) showEmpty() else showNodeDialog(group)
                }
            }
        }
    }

    private fun showEmpty() {
        val dlg = AlertDialog.Builder(this, android.R.style.Theme_DeviceDefault_Dialog_Alert)
            .setTitle(R.string.node_tile_label)
            .setMessage(R.string.node_tile_empty)
            .setPositiveButton(R.string.node_tile_open_app) { _, _ -> openApp(connect = false) }
            .setNegativeButton(android.R.string.cancel, null)
            .create()
        runCatching { showDialog(dlg) }.onFailure {
            Log.w(TAG, "showDialog (empty) failed: $it")
            openApp(connect = false)
        }
    }

    private fun showNodeDialog(group: V3NodeGroup) {
        val checked = group.options.indexOf(group.current)
        val dlg = AlertDialog.Builder(this, android.R.style.Theme_DeviceDefault_Dialog_Alert)
            .setTitle(group.name)
            .setSingleChoiceItems(group.options.toTypedArray(), checked) { dialog, which ->
                val target = group.options.getOrNull(which) ?: return@setSingleChoiceItems
                dialog.dismiss()
                if (target != group.current) selectNode(group.name, target)
            }
            .setNeutralButton(R.string.node_tile_open_app) { _, _ -> openApp(connect = false) }
            .setNegativeButton(android.R.string.cancel, null)
            .create()
        runCatching { showDialog(dlg) }.onFailure {
            Log.w(TAG, "showDialog (nodes) failed: $it")
            openApp(connect = false)
        }
    }

    private fun selectNode(group: String, target: String) {
        runCatching {
            worker.execute {
                val ok = runCatching { api().select(group, target) }
                    .onFailure { Log.w(TAG, "select node: $it") }.isSuccess
                main.post {
                    if (ok) {
                        CoreVpnService.activeNode = target
                        runCatching {
                            startService(Intent(this, CoreVpnService::class.java).setAction(CoreProtocol.ACTION_REFRESH_NOTIFICATION))
                        }
                        CoreVpnService.refreshTiles(this)
                        update()
                    }
                    runCatching {
                        val text = if (ok) getString(R.string.node_tile_switched, target) else getString(R.string.node_tile_switch_failed)
                        Toast.makeText(this, text, Toast.LENGTH_SHORT).show()
                    }
                }
            }
        }
    }

    /** As the toggle tile: no consent or no V3 session yet opens MimoX. */
    private fun connect() {
        val known = V3AndroidFiles.lastProfile(filesDir) != null
        if (VpnService.prepare(this) != null || !known) {
            openApp(connect = known)
            return
        }
        runCatching {
            startForegroundService(Intent(this, CoreVpnService::class.java).setAction(CoreProtocol.ACTION_V3_CONNECT))
        }.onFailure {
            Log.w(TAG, "start from node tile refused, opening MimoX: $it")
            openApp(connect = true)
        }
    }

    private fun openApp(connect: Boolean) {
        val i = Intent(this, MainActivity::class.java).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_ACTIVITY_SINGLE_TOP)
        if (connect) i.action = CoreProtocol.ACTION_TILE_CONNECT
        runCatching {
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.UPSIDE_DOWN_CAKE) {
                startActivityAndCollapse(
                    PendingIntent.getActivity(this, 11, i, PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT),
                )
            } else {
                @Suppress("DEPRECATION")
                startActivityAndCollapse(i)
            }
        }.onFailure { Log.w(TAG, "open app from node tile: $it") }
    }

    private fun update() {
        val t = qsTile ?: return
        val s = CoreVpnService.current
        t.state = if (s == State.RUNNING) Tile.STATE_ACTIVE else Tile.STATE_INACTIVE
        t.label = getString(R.string.node_tile_label)
        t.icon = Icon.createWithResource(this, R.drawable.ic_tile_node)
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) {
            t.subtitle = when (s) {
                State.RUNNING -> CoreVpnService.activeNode ?: getString(R.string.tile_on)
                State.STARTING -> getString(R.string.core_connecting)
                else -> getString(R.string.tile_off)
            }
        }
        runCatching { t.updateTile() }
    }

    private companion object {
        const val TAG = "MimoXNodeTile"
    }
}
