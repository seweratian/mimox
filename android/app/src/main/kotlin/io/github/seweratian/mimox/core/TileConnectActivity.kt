package io.github.seweratian.mimox.core

import android.app.Activity
import android.content.Intent
import android.net.VpnService
import android.os.Bundle
import io.github.seweratian.mimox.MainActivity
import io.github.seweratian.mimox.v3.V3AndroidFiles

/** Only our tiles and immutable notification intents may request a reconnect. */
class TileConnectActivity : Activity() {
    override fun onCreate(state: Bundle?) {
        super.onCreate(state)
        if (state != null) return
        if (V3AndroidFiles.lastProfile(filesDir) == null) return openHome()
        val consent = VpnService.prepare(this)
        if (consent == null) connect() else startActivityForResult(consent, 1)
    }

    @Deprecated("Deprecated in Java")
    override fun onActivityResult(request: Int, result: Int, data: Intent?) {
        super.onActivityResult(request, result, data)
        if (request == 1 && result == RESULT_OK) connect() else finish()
    }

    private fun connect() {
        runCatching {
            startForegroundService(Intent(this, CoreVpnService::class.java).setAction(CoreProtocol.ACTION_V3_CONNECT))
        }.onFailure { return openHome() }
        finish()
    }

    private fun openHome() {
        startActivity(Intent(this, MainActivity::class.java))
        finish()
    }
}
