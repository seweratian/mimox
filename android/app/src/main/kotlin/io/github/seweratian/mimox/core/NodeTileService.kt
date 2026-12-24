package io.github.seweratian.mimox.core

import android.app.AlertDialog
import android.content.Intent
import android.graphics.drawable.Icon
import android.os.Build
import android.os.Handler
import android.os.Looper
import android.service.quicksettings.Tile
import android.service.quicksettings.TileService
import android.util.Log
import android.widget.Toast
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
class NodeTileService : MimoTileService() {

    override fun addedFlag() = CoreProtocol.nodeTileFlag(this)

    private val main = Handler(Looper.getMainLooper())
    private val worker = Executors.newSingleThreadExecutor()

    private fun api() = V3SessionApi(V3LocalSocketTransport(V3ControlPlaneBridge.socket(filesDir).absolutePath))

    override fun onDestroy() {
        worker.shutdownNow()
        super.onDestroy()
    }

    override fun onClick() {
        unlocked { openPicker() }
    }

    private fun openPicker() {
        if (CoreVpnService.current != State.RUNNING) {
            show(connect = V3AndroidFiles.lastProfile(filesDir) != null) {
                setTitle(R.string.node_tile_label)
                setMessage(R.string.node_tile_not_connected)
                setPositiveButton(R.string.core_connect) { _, _ -> connect() }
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

    private fun showEmpty() = show {
        setTitle(R.string.node_tile_label)
        setMessage(R.string.node_tile_empty)
        setPositiveButton(R.string.node_tile_open_app) { _, _ -> openApp(connect = false) }
    }

    private fun showNodeDialog(group: V3NodeGroup) = show {
        setTitle(group.name)
        setSingleChoiceItems(group.options.toTypedArray(), group.options.indexOf(group.current)) { dialog, which ->
            val target = group.options.getOrNull(which) ?: return@setSingleChoiceItems
            dialog.dismiss()
            if (target != group.current) selectNode(group.name, target)
        }
        setNeutralButton(R.string.node_tile_open_app) { _, _ -> openApp(connect = false) }
    }

    /** A dialog over the panel; MimoX opens instead (to [connect]) where the system refuses it. */
    private fun show(connect: Boolean = false, content: AlertDialog.Builder.() -> Unit) {
        val dialog = AlertDialog.Builder(this, android.R.style.Theme_DeviceDefault_Dialog_Alert)
            .setNegativeButton(android.R.string.cancel, null)
            .apply(content)
            .create()
        runCatching { showDialog(dialog) }.onFailure {
            Log.w(TAG, "show dialog: $it")
            openApp(connect)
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

    override fun update() {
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
}
