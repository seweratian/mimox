package io.github.seweratian.mimox.core

import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.net.VpnService
import io.github.seweratian.mimox.v3.V3AndroidFiles

/**
 * 开机自动连接 (V3): after boot, when the user switched it on and the VPN
 * consent still holds, `:core` starts the V3 control plane and submits the
 * profile the last V3 session ran ([CoreProtocol.ACTION_V3_CONNECT]).
 * Without consent nothing starts: there is no screen to ask on.
 */
class BootReceiver : BroadcastReceiver() {
    override fun onReceive(ctx: Context, intent: Intent) {
        if (intent.action != Intent.ACTION_BOOT_COMPLETED) return
        if (!V3AndroidFiles.bootConnect(ctx.filesDir) || V3AndroidFiles.lastProfile(ctx.filesDir) == null) return
        if (VpnService.prepare(ctx) != null) return
        runCatching {
            ctx.startForegroundService(Intent(ctx, CoreVpnService::class.java).setAction(CoreProtocol.ACTION_V3_CONNECT))
        }
    }
}
