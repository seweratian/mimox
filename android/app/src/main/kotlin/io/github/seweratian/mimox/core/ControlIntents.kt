package io.github.seweratian.mimox.core

import android.app.PendingIntent
import android.content.Context
import android.content.Intent
import io.github.seweratian.mimox.MainActivity

/** What a tap on the notification or the home screen widget does. */
internal object ControlIntents {
    fun openApp(context: Context): PendingIntent = PendingIntent.getActivity(
        context, 0, Intent(context, MainActivity::class.java),
        PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT,
    )

    /** Asks for the VPN consent if needed, so it opens an activity. */
    fun connect(context: Context): PendingIntent = PendingIntent.getActivity(
        context, 3,
        Intent(context, TileConnectActivity::class.java)
            .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_ACTIVITY_SINGLE_TOP),
        PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT,
    )

    fun stop(context: Context) = command(context, 1, CoreProtocol.ACTION_STOP)

    fun command(context: Context, request: Int, action: String): PendingIntent = PendingIntent.getService(
        context, request, Intent(context, CoreVpnService::class.java).setAction(action), PendingIntent.FLAG_IMMUTABLE,
    )
}
