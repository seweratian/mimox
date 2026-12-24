package io.github.seweratian.mimox.core

import android.appwidget.AppWidgetManager
import android.appwidget.AppWidgetProvider
import android.content.ComponentName
import android.content.Context
import android.widget.RemoteViews
import io.github.seweratian.mimox.R
import io.github.seweratian.mimox.core.CoreProtocol.State

/**
 * Home screen widget: the state, the node and one button to connect or
 * disconnect. Runs in `:core` like the tiles and reads the live state. The
 * system asks for an update every half hour, which also corrects a widget
 * whose `:core` process died without a word.
 */
class MimoWidget : AppWidgetProvider() {

    override fun onUpdate(context: Context, manager: AppWidgetManager, ids: IntArray) =
        manager.updateAppWidget(ids, views(context))

    companion object {
        fun refresh(context: Context) {
            // Null on a device without widgets.
            val manager = context.getSystemService(AppWidgetManager::class.java) ?: return
            val widget = ComponentName(context, MimoWidget::class.java)
            if (manager.getAppWidgetIds(widget).isNotEmpty()) manager.updateAppWidget(widget, views(context))
        }

        private fun views(context: Context) = RemoteViews(context.packageName, R.layout.widget).apply {
            val stoppable = CoreVpnService.stoppable
            val state = when {
                CoreVpnService.current == State.STARTING -> R.string.core_connecting
                stoppable -> R.string.tile_on
                else -> R.string.tile_off
            }
            setTextViewText(R.id.widget_state, context.getString(state))
            setTextViewText(R.id.widget_node, CoreVpnService.activeNode ?: context.getString(R.string.tile_label))
            setTextViewText(
                R.id.widget_button,
                context.getString(if (stoppable) R.string.core_disconnect else R.string.core_connect),
            )
            setOnClickPendingIntent(
                R.id.widget_button,
                if (stoppable) ControlIntents.stop(context) else ControlIntents.connect(context),
            )
            setOnClickPendingIntent(R.id.widget, ControlIntents.openApp(context))
        }
    }
}
