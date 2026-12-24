package io.github.seweratian.mimox.core

import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.net.VpnService
import android.util.Log
import io.github.seweratian.mimox.host.HostFiles

/**
 * Connects the last profile once the phone has started, when the user asked
 * for it. Nothing can ask for VPN consent from the background: without it,
 * as after another VPN app took over, MimoX stays off.
 */
class BootReceiver : BroadcastReceiver() {
    override fun onReceive(context: Context, intent: Intent) {
        val files = context.filesDir
        if (intent.action != Intent.ACTION_BOOT_COMPLETED || !HostFiles.readVpnPrefs(files).startOnBoot) return
        if (HostFiles.lastProfile(files) == null || VpnService.prepare(context) != null) {
            Log.w(TAG, "not connecting at boot: no profile was run yet, or no VPN consent")
            return
        }
        runCatching {
            context.startForegroundService(
                Intent(context, CoreVpnService::class.java).setAction(CoreProtocol.ACTION_CONNECT),
            )
        }.onFailure { Log.w(TAG, "connect at boot refused: $it") }
    }

    private companion object {
        const val TAG = "MimoXBoot"
    }
}
