package io.github.seweratian.mimox

import android.Manifest
import android.content.BroadcastReceiver
import android.content.IntentFilter
import android.os.PowerManager
import android.content.ComponentName
import android.content.Context
import android.content.Intent
import android.content.ServiceConnection
import android.content.pm.ApplicationInfo
import android.content.pm.PackageManager
import android.net.VpnService
import android.os.Build
import android.os.Bundle
import android.os.Handler
import android.os.IBinder
import android.os.Looper
import android.os.Message
import android.os.Messenger
import android.util.Log
import io.flutter.embedding.android.FlutterActivity
import io.flutter.embedding.engine.FlutterEngine
import io.flutter.plugin.common.EventChannel
import io.flutter.plugin.common.MethodCall
import io.flutter.plugin.common.MethodChannel
import io.github.seweratian.mimox.core.CardNodes
import io.github.seweratian.mimox.core.CoreProtocol
import io.github.seweratian.mimox.core.CoreTileService
import io.github.seweratian.mimox.core.CoreVpnService
import io.github.seweratian.mimox.core.NodeTileService
import io.github.seweratian.mimox.v3.IncomingShare
import io.github.seweratian.mimox.v3.QrScanActivity
import io.github.seweratian.mimox.v3.SafFolderReader
import io.github.seweratian.mimox.v3.V3AndroidFiles
import io.github.seweratian.mimox.v3.updateApk
import io.github.seweratian.mimox.v3.V3AndroidVpnPrefs
import io.github.seweratian.mimox.v3.updateCacheStats
import java.util.concurrent.Executors
import java.util.concurrent.atomic.AtomicBoolean

/**
 * Flutter <-> core bridge for the UI process (SPEC §6.1).
 *
 * MethodChannel "mimox/core": start / stop / controller / listApps
 * EventChannel  "mimox/core/state": {state, error, secret, link, session facts}
 *
 * Every frame says how it was got through the binding ("link"): "bound" (a
 * push of the service), "disconnected" (the `:core` process died) or
 * "unbound" (nothing pushed yet). A bound frame without the session facts
 * is a service that does not send them, not a disconnection (M4-AND-01).
 */
class MainActivity : FlutterActivity() {

    private var powerReceiver: BroadcastReceiver? = null

    private fun stopPowerEvents() {
        powerReceiver?.let { unregisterReceiver(it) }
        powerReceiver = null
    }

    private var stateSink: EventChannel.EventSink? = null
    private var lastState: Map<String, Any?> = mapOf("state" to CoreProtocol.State.IDLE.name, "link" to "unbound")

    private val main = Handler(Looper.getMainLooper())
    private val io = Executors.newSingleThreadExecutor()
    /** App icons for the per-app list: two at a time, a bounded queue. */
    private val icons = java.util.concurrent.ThreadPoolExecutor(
        2, 2, 0L, java.util.concurrent.TimeUnit.MILLISECONDS, java.util.concurrent.ArrayBlockingQueue(64),
    )

    private var nextReqId = 1
    private val pending = mutableMapOf<Int, MethodChannel.Result>()

    private val incoming = Messenger(Handler(Looper.getMainLooper()) { msg ->
        if (msg.what >= CoreProtocol.REPLY_OFFSET) {
            val id = msg.data.getInt(CoreProtocol.KEY_REQ_ID)
            pending.remove(id)?.success(msg.data.getString(CoreProtocol.KEY_ERROR))
            return@Handler true
        }
        if (msg.what == CoreProtocol.MSG_STATE) {
            val d = msg.data
            lastState = mapOf(
                "state" to d.getString(CoreProtocol.KEY_STATE),
                "error" to d.getString(CoreProtocol.KEY_ERROR),
                "secret" to d.getString(CoreProtocol.KEY_SECRET),
                "link" to "bound",
                "instance" to d.getString(CoreProtocol.KEY_INSTANCE),
                "generation" to d.getInt(CoreProtocol.KEY_GENERATION, -1).takeIf { it >= 0 },
                "auth" to d.getString(CoreProtocol.KEY_AUTH),
                "coreRun" to d.getInt(CoreProtocol.KEY_CORE_RUN, -2).takeIf { it >= -1 },
                "vpnState" to d.getString(CoreProtocol.KEY_VPN_STATE),
                "fgState" to d.getString(CoreProtocol.KEY_FG_STATE),
                "coreState" to d.getString(CoreProtocol.KEY_CORE_STATE),
            )
            sendState("push")
        }
        true
    })
    private class BindWaiter(
        val onReady: (Messenger) -> Unit,
        val onFailed: (String) -> Unit,
        val timeout: Runnable,
    )

    private var service: Messenger? = null
    private var coreBound = false
    private var inForeground = false
    private val waitingBind = mutableListOf<BindWaiter>()
    private val connection = object : ServiceConnection {
        override fun onServiceConnected(name: ComponentName?, binder: IBinder?) {
            val svc = Messenger(binder)
            service = svc
            runCatching {
                svc.send(Message.obtain(null, CoreProtocol.MSG_REGISTER).apply { replyTo = incoming })
            }
            val waiters = waitingBind.toList()
            waitingBind.clear()
            for (w in waiters) {
                main.removeCallbacks(w.timeout)
                w.onReady(svc)
            }
        }

        override fun onServiceDisconnected(name: ComponentName?) {
            // The :core process died; fail in-flight requests, release the dead
            // binding so Android does not pin a START_NOT_STICKY ServiceRecord
            // with app=null, and truthfully report disconnected.
            handleCoreBindingLost("core process exited")
        }

        override fun onBindingDied(name: ComponentName?) {
            handleCoreBindingLost("core process exited")
        }

        override fun onNullBinding(name: ComponentName?) {
            handleCoreBindingLost("core service not bound yet")
        }
    }

    private fun handleCoreBindingLost(reason: String) {
        if (service == null && !coreBound && pending.isEmpty() && waitingBind.isEmpty()) return
        service = null
        releaseBinding()
        failPending(reason)
        failWaitingBind(reason)
        lastState = mapOf(
            "state" to CoreProtocol.State.IDLE.name,
            "error" to reason,
            "link" to "disconnected",
        )
        sendState("disconnected")
    }

    /**
     * Sends [lastState] to Dart. Its session facts (never the secret) go to
     * logcat under [SESSION_TAG], so a device check can follow a UI that
     * re-attaches (M4-AND-01).
     */
    private fun sendState(why: String) {
        val f = lastState
        Log.i(
            SESSION_TAG,
            "$why link=${f["link"]} state=${f["state"]} instance=${f["instance"]} " +
                "generation=${f["generation"]} auth=${f["auth"]} coreRun=${f["coreRun"]} " +
                "vpn=${f["vpnState"]} fg=${f["fgState"]} core=${f["coreState"]}",
        )
        stateSink?.success(f)
    }

    private fun failPending(reason: String) {
        val entries = pending.values.toList()
        pending.clear()
        for (r in entries) {
            runCatching { r.success(reason) }
        }
    }

    private var pendingStart: Intent? = null
    private var appChannel: MethodChannel? = null
    private var dartLinkReady = false
    private var dartImportReady = false
    private var pendingDeepLink: String? = null
    private var pendingIncomingImport: Map<String, Any?>? = null

    override fun onFlutterUiDisplayed() {
        super.onFlutterUiDisplayed()
        if (!io.isShutdown && cleanupStarted.compareAndSet(false, true)) {
            val app = applicationContext
            io.execute {
                runCatching { app.updateCacheStats(startupMillis, clean = true) }
                    .onSuccess { Log.i(SESSION_TAG, "updateCleanup $it") }
                    .onFailure { Log.w(SESSION_TAG, "updateCleanup failed") }
            }
        }
    }

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        if (savedInstanceState == null) {
            handleIncomingIntent(intent)
        }
    }

    override fun onStart() {
        super.onStart()
        inForeground = true
    }

    override fun onResume() {
        super.onResume()
        inForeground = true
        // In front again: nothing this activity opened is over it any more.
        awaitingResult = false
    }

    override fun onStop() {
        inForeground = false
        super.onStop()
    }

    override fun onNewIntent(intent: Intent) {
        super.onNewIntent(intent)
        setIntent(intent)
        handleIncomingIntent(intent)
    }

    private fun handleIncomingIntent(i: Intent?) {
        if (handleDeepLink(i)) return
        if (i == null || !IncomingShare.isSupportedIntent(i)) return
        io.execute {
            val payload = runCatching { IncomingShare.readIntent(contentResolver, i) }.getOrNull()
                ?: return@execute
            main.post {
                if (isFinishing || isDestroyed) return@post
                if (dartImportReady && appChannel != null) {
                    appChannel?.invokeMethod("incomingImport", payload)
                } else {
                    pendingIncomingImport = payload
                }
            }
        }
    }

    private fun handleDeepLink(i: Intent?): Boolean {
        if (i?.action != Intent.ACTION_VIEW) return false
        val uri = i.data ?: return false
        val scheme = uri.scheme?.lowercase() ?: return false
        if (scheme != "clash" && scheme != "mimox") return false
        val raw = i.dataString ?: return false
        if (dartLinkReady && appChannel != null) {
            appChannel?.invokeMethod("deepLink", raw)
        } else {
            pendingDeepLink = raw
        }
        return true
    }

    private var pendingResult: MethodChannel.Result? = null
    private var pendingV3VpnResult: MethodChannel.Result? = null
    private var pendingQrResult: MethodChannel.Result? = null
    private var pendingFolderResult: MethodChannel.Result? = null

    override fun configureFlutterEngine(flutterEngine: FlutterEngine) {
        super.configureFlutterEngine(flutterEngine)
        val messenger = flutterEngine.dartExecutor.binaryMessenger
        MethodChannel(messenger, "mimox/core").setMethodCallHandler(::onMethodCall)
        MethodChannel(messenger, "mimox/v3").setMethodCallHandler(::onV3MethodCall)
        appChannel = MethodChannel(messenger, "mimox/app").apply {
            setMethodCallHandler { call, result ->
                when (call.method) {
                    "takeInitialLink" -> {
                        dartLinkReady = true
                        val link = pendingDeepLink
                        pendingDeepLink = null
                        result.success(link)
                    }
                    "takePendingImport" -> {
                        dartImportReady = true
                        val payload = pendingIncomingImport
                        pendingIncomingImport = null
                        result.success(payload)
                    }
                    else -> result.notImplemented()
                }
            }
        }
        EventChannel(messenger, "mimox/power-save").setStreamHandler(object : EventChannel.StreamHandler {
            override fun onListen(arguments: Any?, events: EventChannel.EventSink) {
                stopPowerEvents()
                val power = getSystemService(Context.POWER_SERVICE) as PowerManager
                val receiver = object : BroadcastReceiver() {
                    override fun onReceive(context: Context, intent: Intent) {
                        events.success(power.isPowerSaveMode)
                    }
                }
                registerReceiver(receiver, IntentFilter(PowerManager.ACTION_POWER_SAVE_MODE_CHANGED))
                powerReceiver = receiver
                events.success(power.isPowerSaveMode)
            }

            override fun onCancel(arguments: Any?) = stopPowerEvents()
        })
        EventChannel(messenger, "mimox/core/state").setStreamHandler(object : EventChannel.StreamHandler {
            override fun onListen(arguments: Any?, events: EventChannel.EventSink?) {
                stateSink = events
                sendState("listen")
            }

            override fun onCancel(arguments: Any?) {
                stateSink = null
            }
        })
        bindCore()
    }

    private fun bindCore(): Boolean {
        if (coreBound) return true
        val intent = Intent(this, CoreVpnService::class.java).setAction(CoreProtocol.ACTION_BIND_STATE)
        coreBound = runCatching { bindService(intent, connection, Context.BIND_AUTO_CREATE) }.getOrDefault(false)
        return coreBound
    }

    private fun releaseBinding() {
        if (coreBound) {
            coreBound = false
            runCatching { unbindService(connection) }
        }
    }

    private fun unbindCore() {
        runCatching {
            service?.send(Message.obtain(null, CoreProtocol.MSG_UNREGISTER).apply { replyTo = incoming })
        }
        service = null
        releaseBinding()
    }

    private fun failWaitingBind(reason: String) {
        val waiters = waitingBind.toList()
        waitingBind.clear()
        for (w in waiters) {
            main.removeCallbacks(w.timeout)
            w.onFailed(reason)
        }
    }

    /**
     * Delivers the bound `:core` Messenger, rebinding on demand if `:core`
     * exited earlier (reusing [bindCore] and [CoreProtocol.MSG_REGISTER]).
     */
    private fun withCoreService(onReady: (Messenger) -> Unit, onFailed: (String) -> Unit) {
        val svc = service
        if (svc != null) {
            onReady(svc)
            return
        }
        if (!bindCore()) {
            onFailed("core service not bound yet")
            return
        }
        lateinit var waiter: BindWaiter
        val timeout = Runnable {
            if (waitingBind.remove(waiter)) {
                if (waitingBind.isEmpty() && service == null) releaseBinding()
                onFailed("core service not bound yet")
            }
        }
        waiter = BindWaiter(onReady, onFailed, timeout)
        waitingBind.add(waiter)
        main.postDelayed(timeout, BIND_TIMEOUT_MS)
    }

    /**
     * Lightweight background mode: cleanly closes the Flutter UI process while
     * leaving CoreVpnService running in `:core`. Aborts safely if the user
     * returned to the foreground, VPN consent is pending, or VPN is not active.
     */
    private fun exitUiKeepCore(): Boolean {
        if (inForeground || pendingStart != null) return false
        if (lastState["state"] != CoreProtocol.State.RUNNING.name) return false
        unbindCore()
        runCatching { finishAndRemoveTask() }.onFailure { finish() }
        main.postDelayed({
            if (!inForeground) {
                android.os.Process.killProcess(android.os.Process.myPid())
            }
        }, 250)
        return true
    }

    override fun onDestroy() {
        stopPowerEvents()
        appChannel = null
        dartLinkReady = false
        dartImportReady = false
        pendingIncomingImport = null
        failPending("activity destroyed")
        failWaitingBind("activity destroyed")
        pendingResult?.let { runCatching { it.success(false) } }
        pendingResult = null
        pendingStart = null
        pendingV3VpnResult?.let { runCatching { it.success(false) } }
        pendingV3VpnResult = null
        pendingQrResult?.let { runCatching { it.success(null) } }
        pendingQrResult = null
        pendingFolderResult?.let { runCatching { it.success(null) } }
        pendingFolderResult = null
        unbindCore()
        io.shutdown()
        icons.shutdownNow()
        super.onDestroy()
    }

    private fun onMethodCall(call: MethodCall, result: MethodChannel.Result) {
        when (call.method) {
            "start" -> start(call, result)
            // M4-AND-01: the last frame of the current binding, read only.
            "inspect" -> result.success(lastState)
            "stop" -> {
                startService(Intent(this, CoreVpnService::class.java).setAction(CoreProtocol.ACTION_STOP))
                result.success(null)
            }
            "controller" -> result.success(
                mapOf(
                    "unixSocket" to CoreProtocol.controllerSocket(this).absolutePath,
                    "secret" to lastState["secret"],
                )
            )
            // Both write the YAML to run/candidate.yaml and return the core's error, or null.
            "validate" -> coreRequest(CoreProtocol.MSG_VALIDATE, call, result)
            "reload" -> coreRequest(CoreProtocol.MSG_RELOAD, call, result)
            "call" -> toolsCall(call, result)
            "abi" -> result.success(android.os.Build.SUPPORTED_ABIS.firstOrNull())
            "scanQr" -> {
                pendingQrResult?.let { runCatching { it.success(null) } }
                pendingQrResult = result
                val ok = runCatching {
                    @Suppress("DEPRECATION")
                    startActivityForResult(Intent(this, QrScanActivity::class.java), REQ_QR_SCAN)
                }.isSuccess
                if (!ok) {
                    pendingQrResult = null
                    result.error("qr_scan", "cannot open qr scanner", null)
                }
            }
            "pickFolderFiles" -> {
                pendingFolderResult?.let { runCatching { it.success(null) } }
                pendingFolderResult = result
                val intent = Intent(Intent.ACTION_OPEN_DOCUMENT_TREE).apply {
                    addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION)
                }
                val ok = runCatching {
                    @Suppress("DEPRECATION")
                    startActivityForResult(intent, REQ_PICK_FOLDER)
                }.isSuccess
                if (!ok) {
                    pendingFolderResult = null
                    result.error("folder_pick", "cannot open folder picker", null)
                }
            }
            "requestTile" -> requestTileService(
                CoreTileService::class.java,
                R.string.tile_label,
                R.drawable.ic_tile,
                CoreProtocol.tileFlag(this),
                result,
            )
            "requestNodeTile" -> requestTileService(
                NodeTileService::class.java,
                R.string.node_tile_label,
                R.drawable.ic_tile_node,
                CoreProtocol.nodeTileFlag(this),
                result,
            )
            "cardMode" -> result.success(CoreProtocol.readCardMode(this))
            "setCardMode" -> {
                val mode = call.argument<String>("mode") ?: CoreProtocol.CARD_MODE_NATIVE
                CoreProtocol.writeCardMode(this, mode)
                runCatching {
                    startService(Intent(this, CoreVpnService::class.java).setAction(CoreProtocol.ACTION_REFRESH_NOTIFICATION))
                }
                result.success(null)
            }
            "mediaCard" -> result.success(CoreProtocol.readCardMode(this) == CoreProtocol.CARD_MODE_MEDIA)
            "setMediaCard" -> {
                val on = call.argument<Boolean>("on") == true
                CoreProtocol.writeCardMode(this, if (on) CoreProtocol.CARD_MODE_MEDIA else CoreProtocol.CARD_MODE_PLAIN)
                runCatching {
                    startService(Intent(this, CoreVpnService::class.java).setAction(CoreProtocol.ACTION_REFRESH_NOTIFICATION))
                }
                result.success(null)
            }
            "openNotificationSettings" -> result.success(openNotificationSettings())
            "exitUiKeepCore" -> result.success(exitUiKeepCore())
            "clearSnapshot" -> {
                runCatching { CoreProtocol.configFile(this).delete() }
                runCatching { CardNodes.file(this).delete() }
                runCatching { CardNodes.pickFile(this).delete() }
                runCatching { CoreProtocol.lastStart(this).edit().clear().commit() }
                runCatching {
                    startService(Intent(this, CoreVpnService::class.java).setAction(CoreProtocol.ACTION_CLEAR_SNAPSHOT))
                }
                result.success(null)
            }
            "peekCardPick" -> {
                val pick = CardNodes.peekPick(this)
                result.success(
                    pick?.let {
                        mapOf(
                            "profileId" to it.profileId,
                            "version" to it.version,
                            "group" to it.group,
                            "node" to it.node,
                            "nodeId" to it.nodeId,
                            "seq" to it.seq,
                        )
                    }
                )
            }
            "ackCardPick" -> {
                val seq = call.argument<Number>("seq")?.toLong()
                CardNodes.ackPick(this, seq)
                result.success(null)
            }
            "takeCardPick" -> {
                val pick = CardNodes.peekPick(this)
                if (pick != null) CardNodes.ackPick(this, pick.seq)
                result.success(pick?.let { mapOf("group" to it.group, "node" to it.node) })
            }
            "setCard" -> {
                val profileId = call.argument<Int>("profileId") ?: -1
                val version = call.argument<Int>("version") ?: 0
                val group = call.argument<String>("group")
                val nodes = call.argument<List<String>>("nodes") ?: emptyList()
                val nodeIds = call.argument<List<Int>>("nodeIds") ?: emptyList()
                runCatching {
                    if (group == null) {
                        CardNodes.file(this).delete()
                    } else {
                        CardNodes.save(this, profileId, version, group, nodes, nodeIds)
                    }
                }
                CoreVpnService.refreshTiles(this)
                result.success(null)
            }
            "tileInfo" -> result.success(
                mapOf(
                    "added" to CoreProtocol.tileFlag(this).exists(),
                    "nodeAdded" to CoreProtocol.nodeTileFlag(this).exists(),
                    "brand" to vendor(),
                    "sdk" to Build.VERSION.SDK_INT,
                )
            )
            "openAutostart" -> result.success(openAutostart())
            "vpnSettings" -> {
                startActivity(Intent(android.provider.Settings.ACTION_VPN_SETTINGS))
                result.success(null)
            }
            "appIcon" -> {
                val pkg = call.argument<String>("package")
                io.execute {
                    val png = pkg?.let { appIcon(it) }
                    main.post { result.success(png) }
                }
            }
            "listApps" -> io.execute {
                val apps = listApps()
                main.post { result.success(apps) }
            }
            else -> result.notImplemented()
        }
    }

    private fun archivePackageName(apkPath: String): String? = runCatching {
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
            packageManager.getPackageArchiveInfo(apkPath, PackageManager.PackageInfoFlags.of(0L))?.packageName
        } else {
            @Suppress("DEPRECATION")
            packageManager.getPackageArchiveInfo(apkPath, 0)?.packageName
        }
    }.getOrNull()

    /**
     * In-app update: opens the system installer for a downloaded APK (in
     * cache/updates, shared through our FileProvider). Returns null when the
     * installer opened, "permission" when the user first has to allow this
     * app to install updates (the settings page is opened for that).
     */
    private fun installApk(path: String?): String? {
        if (path == null) return "no path"
        val updatesRoot = runCatching { java.io.File(cacheDir, "updates").canonicalFile }.getOrNull() ?: return "not an update file"
        val file = runCatching { java.io.File(path).canonicalFile }.getOrNull() ?: return "not an update file"
        if (!file.exists() || !file.isFile || file.parentFile != updatesRoot) return "not an update file"
        if (Build.VERSION.SDK_INT >= 26 && !packageManager.canRequestPackageInstalls()) {
            val opened = runCatching {
                startActivity(
                    Intent(android.provider.Settings.ACTION_MANAGE_UNKNOWN_APP_SOURCES)
                        .setData(android.net.Uri.parse("package:$packageName"))
                )
            }.isSuccess
            return if (opened) "permission" else "cannot open install permission settings"
        }
        val uri = runCatching {
            androidx.core.content.FileProvider.getUriForFile(this, "$packageName.updates", file)
        }.getOrElse { return it.message ?: "cannot share update file" }

        fun grantHandlers(intent: Intent) {
            val matches = runCatching {
                if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
                    packageManager.queryIntentActivities(intent, PackageManager.ResolveInfoFlags.of(0L))
                } else {
                    @Suppress("DEPRECATION")
                    packageManager.queryIntentActivities(intent, 0)
                }
            }.getOrDefault(emptyList())
            for (ri in matches) {
                val targetPkg = ri.activityInfo?.packageName ?: continue
                runCatching {
                    grantUriPermission(targetPkg, uri, Intent.FLAG_GRANT_READ_URI_PERMISSION)
                }
            }
        }

        // Launch from the foreground Activity WITHOUT FLAG_ACTIVITY_NEW_TASK so
        // Android's PackageInstaller (and OEM ROMs like ColorOS / HyperOS /
        // OriginOS) stays attached to our task instead of silently dismissing
        // under taskAffinity="". Attach ClipData + explicit URI grants so
        // trampoline installer activities retain read access.
        val viewIntent = Intent(Intent.ACTION_VIEW).apply {
            setDataAndType(uri, "application/vnd.android.package-archive")
            clipData = android.content.ClipData.newRawUri("MimoX Update", uri)
            addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION)
            putExtra(Intent.EXTRA_NOT_UNKNOWN_SOURCE, true)
        }
        grantHandlers(viewIntent)
        val viewAttempt = runCatching { startActivity(viewIntent) }
        if (viewAttempt.isSuccess) return null

        @Suppress("DEPRECATION")
        val installIntent = Intent(Intent.ACTION_INSTALL_PACKAGE).apply {
            data = uri
            clipData = android.content.ClipData.newRawUri("MimoX Update", uri)
            addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION)
            putExtra(Intent.EXTRA_NOT_UNKNOWN_SOURCE, true)
        }
        grantHandlers(installIntent)
        return runCatching {
            startActivity(installIntent)
            null
        }.getOrElse {
            val reason = viewAttempt.exceptionOrNull()?.message ?: it.message ?: "cannot launch package installer"
            Log.w(SESSION_TAG, "installApk failed: $reason")
            reason
        }
    }

    /**
     * Android 13+: asks the system to add a MimoX tile to quick settings
     * (the system shows its own prompt). Answers "added", "already",
     * "declined", or "manual": older Android, an error, or a vendor system
     * that never answers (HyperOS / ColorOS / OriginOS often ignore it).
     */
    private fun requestTileService(
        serviceClass: Class<*>,
        labelRes: Int,
        iconRes: Int,
        flagFile: java.io.File,
        result: MethodChannel.Result,
    ) {
        if (Build.VERSION.SDK_INT < Build.VERSION_CODES.TIRAMISU) return result.success("manual")
        val sbm = getSystemService(android.app.StatusBarManager::class.java) ?: return result.success("manual")
        var done = false
        fun answer(v: String) = main.post {
            if (done) return@post
            done = true
            if (v == "added" || v == "already") runCatching { flagFile.writeText("1") }
            result.success(v)
        }
        runCatching {
            sbm.requestAddTileService(
                ComponentName(this, serviceClass),
                getString(labelRes),
                android.graphics.drawable.Icon.createWithResource(this, iconRes),
                io,
            ) { code ->
                answer(
                    when (code) {
                        android.app.StatusBarManager.TILE_ADD_REQUEST_RESULT_TILE_ADDED -> "added"
                        android.app.StatusBarManager.TILE_ADD_REQUEST_RESULT_TILE_ALREADY_ADDED -> "already"
                        android.app.StatusBarManager.TILE_ADD_REQUEST_RESULT_TILE_NOT_ADDED -> "declined"
                        else -> "manual"
                    }
                )
            }
        }.onFailure { answer("manual") }
        // No prompt and no answer: the system ignored the request. The user
        // can still be looking at a real prompt, so wait a while first.
        main.postDelayed({ answer("manual") }, 20_000)
    }

    /**
     * Opens the system notification settings for MimoX so users on
     * HyperOS / ColorOS / OriginOS / HarmonyOS can disable unimportant
     * notification folding. On HyperOS / MIUI, the "通知过滤 / 重要通知"
     * controls live on the app-level notification page rather than inside
     * the sub-channel page.
     */
    private fun openNotificationSettings(): Boolean {
        runCatching { CoreVpnService.ensureNotificationChannels(this) }
        val openChannel = {
            runCatching {
                startActivity(
                    Intent(android.provider.Settings.ACTION_CHANNEL_NOTIFICATION_SETTINGS)
                        .putExtra(android.provider.Settings.EXTRA_APP_PACKAGE, packageName)
                        .putExtra(android.provider.Settings.EXTRA_CHANNEL_ID, CoreProtocol.CHANNEL_CARD)
                        .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
                )
            }.isSuccess
        }
        val openAppNotify = {
            runCatching {
                startActivity(
                    Intent(android.provider.Settings.ACTION_APP_NOTIFICATION_SETTINGS)
                        .putExtra(android.provider.Settings.EXTRA_APP_PACKAGE, packageName)
                        .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
                )
            }.isSuccess
        }
        val primaryOk = if (vendor() == "xiaomi") {
            openAppNotify() || openChannel()
        } else {
            openChannel() || openAppNotify()
        }
        if (primaryOk) return true
        return runCatching {
            startActivity(
                Intent(android.provider.Settings.ACTION_APPLICATION_DETAILS_SETTINGS)
                    .setData(android.net.Uri.fromParts("package", packageName, null))
                    .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
            )
        }.isSuccess
    }

    /** Vendor family, for the steps the app shows: xiaomi | oppo | vivo | huawei | samsung | other. */
    private fun vendor(): String {
        val b = (Build.MANUFACTURER + " " + Build.BRAND).lowercase()
        return when {
            listOf("xiaomi", "redmi", "poco").any { it in b } -> "xiaomi"
            listOf("oppo", "oneplus", "realme").any { it in b } -> "oppo"
            listOf("vivo", "iqoo").any { it in b } -> "vivo"
            listOf("huawei", "honor").any { it in b } -> "huawei"
            "samsung" in b -> "samsung"
            else -> "other"
        }
    }

    /**
     * The vendor's auto-start / background page, where MimoX must be allowed
     * for the tile to wake it; falls back to the app's own settings page.
     */
    private fun openAutostart(): Boolean {
        val pages = when (vendor()) {
            "xiaomi" -> listOf(
                "com.miui.securitycenter" to "com.miui.permcenter.autostart.AutoStartManagementActivity",
            )
            "oppo" -> listOf(
                "com.coloros.safecenter" to "com.coloros.safecenter.startupapp.StartupAppListActivity",
                "com.coloros.safecenter" to "com.coloros.safecenter.permission.startup.StartupAppListActivity",
                "com.oplus.safecenter" to "com.oplus.safecenter.startupapp.StartupAppListActivity",
            )
            "vivo" -> listOf(
                "com.vivo.permissionmanager" to "com.vivo.permissionmanager.activity.BgStartUpManagerActivity",
                "com.iqoo.secure" to "com.iqoo.secure.ui.phoneoptimize.BgStartUpManager",
            )
            "huawei" -> listOf(
                "com.huawei.systemmanager" to "com.huawei.systemmanager.startupmgr.ui.StartupNormalAppListActivity",
                "com.hihonor.systemmanager" to "com.hihonor.systemmanager.startupmgr.ui.StartupNormalAppListActivity",
            )
            else -> emptyList()
        }
        for ((pkg, cls) in pages) {
            val ok = runCatching {
                startActivity(Intent().setComponent(ComponentName(pkg, cls)).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK))
            }.isSuccess
            if (ok) return true
        }
        return runCatching {
            startActivity(
                Intent(android.provider.Settings.ACTION_APPLICATION_DETAILS_SETTINGS)
                    .setData(android.net.Uri.fromParts("package", packageName, null))
                    .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
            )
        }.isSuccess
    }

    /** An app's launcher icon as a small PNG, for the per-app list. */
    private fun appIcon(pkg: String): ByteArray? = runCatching {
        val d = packageManager.getApplicationIcon(pkg)
        val size = 96
        val bmp = android.graphics.Bitmap.createBitmap(size, size, android.graphics.Bitmap.Config.ARGB_8888)
        val c = android.graphics.Canvas(bmp)
        d.setBounds(0, 0, size, size)
        d.draw(c)
        val out = java.io.ByteArrayOutputStream()
        bmp.compress(android.graphics.Bitmap.CompressFormat.PNG, 100, out)
        bmp.recycle()
        out.toByteArray()
    }.getOrNull()

    private fun coreRequest(what: Int, call: MethodCall, result: MethodChannel.Result) {
        val config = call.argument<String>("config")
        if (config == null) {
            result.success("config is empty")
            return
        }
        withCoreService(
            onReady = { svc ->
                val id = nextReqId++
                val reqFile = java.io.File(CoreProtocol.runDir(this), "req-$id.yaml")
                reqFile.writeText(config)
                pending[id] = result
                val msg = Message.obtain(null, what).apply {
                    data = android.os.Bundle().apply {
                        putInt(CoreProtocol.KEY_REQ_ID, id)
                        putString(CoreProtocol.KEY_IN, reqFile.absolutePath)
                    }
                    replyTo = incoming
                }
                try {
                    svc.send(msg)
                } catch (e: android.os.RemoteException) {
                    reqFile.delete()
                    pending.remove(id)?.success("core process is not reachable")
                }
            },
            onFailed = { reason -> result.success(reason) },
        )
    }

    /**
     * Tools request (JSON string) -> response (JSON string). Payloads go
     * through files because they can exceed the binder transaction limit.
     */
    private fun toolsCall(call: MethodCall, result: MethodChannel.Result) {
        val request = call.argument<String>("request")
        if (request == null) {
            result.error("core", "request is empty", null)
            return
        }
        withCoreService(
            onReady = { svc ->
                val id = nextReqId++
                val inFile = java.io.File(CoreProtocol.runDir(this), "call-$id.in.json")
                val outFile = java.io.File(CoreProtocol.runDir(this), "call-$id.out.json")
                inFile.writeText(request)
                pending[id] = object : MethodChannel.Result {
                    override fun success(error: Any?) {
                        val text = if (error == null) runCatching { outFile.readText() }.getOrNull() else null
                        inFile.delete()
                        outFile.delete()
                        if (text != null) result.success(text) else result.error("core", (error as? String) ?: "no response", null)
                    }
                    override fun error(code: String, message: String?, details: Any?) = result.error(code, message, details)
                    override fun notImplemented() = result.notImplemented()
                }
                val msg = Message.obtain(null, CoreProtocol.MSG_CALL).apply {
                    data = android.os.Bundle().apply {
                        putInt(CoreProtocol.KEY_REQ_ID, id)
                        putString(CoreProtocol.KEY_IN, inFile.absolutePath)
                        putString(CoreProtocol.KEY_OUT, outFile.absolutePath)
                    }
                    replyTo = incoming
                }
                try {
                    svc.send(msg)
                } catch (e: android.os.RemoteException) {
                    pending.remove(id)?.success("core process is not reachable")
                }
            },
            onFailed = { reason -> result.error("core", reason, null) },
        )
    }

    /** args: config (YAML string), appMode (ALL|DENY|ALLOW), apps (List<String>) */
    private fun start(call: MethodCall, result: MethodChannel.Result) {
        val config = call.argument<String>("config")
        if (config.isNullOrBlank()) {
            result.error("bad_args", "config is empty", null)
            return
        }
        // The UI process writes the config; the :core process reads it.
        CoreProtocol.configFile(this).writeText(config)

        val intent = Intent(this, CoreVpnService::class.java)
            .setAction(CoreProtocol.ACTION_START)
            .putExtra(CoreProtocol.EXTRA_APP_MODE, call.argument<String>("appMode") ?: "ALL")
            .putStringArrayListExtra(CoreProtocol.EXTRA_APPS, ArrayList(call.argument<List<String>>("apps") ?: emptyList()))
            .putExtra(CoreProtocol.EXTRA_MTU, call.argument<Int>("mtu") ?: 1500)
            .putExtra(CoreProtocol.EXTRA_IPV6, call.argument<Boolean>("ipv6") ?: true)
            .putExtra(CoreProtocol.EXTRA_ALLOW_BYPASS, call.argument<Boolean>("allowBypass") ?: false)
            .putExtra(CoreProtocol.EXTRA_BYPASS_LAN, call.argument<Boolean>("bypassLan") ?: false)
            .putExtra(CoreProtocol.EXTRA_HTTP_PORT, call.argument<Int>("httpPort") ?: 0)

        requestNotificationPermission()
        val consent = VpnService.prepare(this)
        if (consent == null) {
            bindCore()
            val ok = runCatching { startForegroundService(intent) }.isSuccess
            result.success(ok)
        } else {
            pendingResult?.let { runCatching { it.success(false) } }
            pendingStart = intent
            pendingResult = result
            @Suppress("DEPRECATION")
            startActivityForResult(consent, REQ_VPN)
        }
    }

    /**
     * An activity this one opened for a result (a file picker, a save
     * dialog, the VPN consent) is still open: MimoX is in the background
     * only because of it, and the UI must not sleep under it.
     */
    private var awaitingResult = false

    @Deprecated("Deprecated in Java")
    override fun startActivityForResult(intent: Intent, requestCode: Int, options: Bundle?) {
        awaitingResult = true
        @Suppress("DEPRECATION")
        super.startActivityForResult(intent, requestCode, options)
    }

    @Deprecated("Deprecated in Java")
    override fun onActivityResult(requestCode: Int, resultCode: Int, data: Intent?) {
        awaitingResult = false
        @Suppress("DEPRECATION")
        super.onActivityResult(requestCode, resultCode, data)
        if (requestCode == REQ_QR_SCAN) {
            val result = pendingQrResult
            pendingQrResult = null
            val text = if (resultCode == RESULT_OK) data?.getStringExtra(QrScanActivity.EXTRA_QR_RESULT) else null
            result?.success(text)
            return
        }
        if (requestCode == REQ_PICK_FOLDER) {
            val result = pendingFolderResult
            pendingFolderResult = null
            if (result == null) return
            val treeUri = if (resultCode == RESULT_OK) data?.data else null
            if (treeUri == null) {
                result.success(null)
            } else {
                onIo(result) { SafFolderReader.readTree(contentResolver, treeUri) }
            }
            return
        }
        if (requestCode == REQ_V3_VPN) {
            val result = pendingV3VpnResult
            pendingV3VpnResult = null
            if (result == null) return
            if (resultCode == RESULT_OK) {
                notifyV3VpnGranted(result)
            } else {
                result.success(false)
            }
            return
        }
        if (requestCode != REQ_VPN) return
        val intent = pendingStart
        val result = pendingResult
        pendingStart = null
        pendingResult = null
        if (resultCode == RESULT_OK && intent != null) {
            bindCore()
            val ok = runCatching { startForegroundService(intent) }.isSuccess
            result?.success(ok)
        } else {
            result?.success(false) // user declined
        }
    }

    /**
     * Narrow V3 UI-process channel ("mimox/v3"). Never loads libmimox_controlplane.so
     * or NativeCore in the UI process: all control-plane calls are forwarded to `:core`.
     */
    private fun onV3MethodCall(call: MethodCall, result: MethodChannel.Result) {
        when (call.method) {
            "abi" -> result.success(android.os.Build.SUPPORTED_ABIS.firstOrNull())
            "scanQr" -> {
                pendingQrResult?.let { runCatching { it.success(null) } }
                pendingQrResult = result
                val ok = runCatching {
                    @Suppress("DEPRECATION")
                    startActivityForResult(Intent(this, QrScanActivity::class.java), REQ_QR_SCAN)
                }.isSuccess
                if (!ok) {
                    pendingQrResult = null
                    result.error("qr_scan", "cannot open qr scanner", null)
                }
            }
            "pickFolderFiles" -> {
                pendingFolderResult?.let { runCatching { it.success(null) } }
                pendingFolderResult = result
                val intent = Intent(Intent.ACTION_OPEN_DOCUMENT_TREE).apply {
                    addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION)
                }
                val ok = runCatching {
                    @Suppress("DEPRECATION")
                    startActivityForResult(intent, REQ_PICK_FOLDER)
                }.isSuccess
                if (!ok) {
                    pendingFolderResult = null
                    result.error("folder_pick", "cannot open folder picker", null)
                }
            }
            "updateCacheStats", "cleanUpdateCache" -> onIo(result) {
                updateCacheStats(startupMillis, clean = call.method == "cleanUpdateCache")
            }
            "installApk" -> {
                val path = call.argument<String>("path")
                io.execute {
                    val file = runCatching { updateApk(cacheDir, path) }.getOrNull()
                    val pkgOk = file != null && archivePackageName(file.path) == packageName
                    main.post {
                        when {
                            file == null -> result.success("invalid update file")
                            !pkgOk -> result.success("package name mismatch")
                            isFinishing || isDestroyed -> result.success("activity closing")
                            !inForeground -> result.success("background")
                            else -> {
                                val outcome = installApk(file.path)
                                if (outcome == null || outcome == "permission") awaitingResult = true
                                result.success(outcome)
                            }
                        }
                    }
                }
            }
            "ensureControlPlane" -> ensureV3ControlPlane(result)
            "prepareVpn" -> prepareV3Vpn(result)
            // V3-R2: the Android settings. Files under <filesDir>/v3/ that :core reads.
            "getVpnPrefs" -> onIo(result) { V3AndroidFiles.readVpnPrefs(filesDir).toMap() }
            "setVpnPrefs" -> {
                val prefs = try {
                    V3AndroidVpnPrefs.fromChannel(call.arguments as? Map<*, *> ?: emptyMap<String, Any>())
                } catch (e: IllegalArgumentException) {
                    return result.error("invalid_vpn_prefs", e.message, null)
                }
                onIo(result) { V3AndroidFiles.writeVpnPrefs(filesDir, prefs).let { null } }
            }
            "rememberProfile" -> {
                val id = call.argument<String>("profileId")?.takeIf(V3AndroidFiles::isProfileId)
                    ?: return result.error("bad_args", "invalid profile id", null)
                val epoch = call.argument<String>("catalogEpoch")?.takeIf(V3AndroidFiles::isProfileId)
                    ?: return result.error("bad_args", "invalid catalog epoch", null)
                onIo(result) { V3AndroidFiles.setLastProfile(filesDir, id, epoch).let { null } }
            }
            // The channel says "card" for the native control card.
            "getCardMode" -> result.success(
                when (val mode = CoreProtocol.readCardMode(this)) {
                    CoreProtocol.CARD_MODE_NATIVE -> "card"
                    else -> mode
                },
            )
            "setCardMode" -> {
                val mode = when (call.argument<String>("mode")) {
                    "card" -> CoreProtocol.CARD_MODE_NATIVE
                    "media" -> CoreProtocol.CARD_MODE_MEDIA
                    "plain" -> CoreProtocol.CARD_MODE_PLAIN
                    else -> return result.error("bad_args", "mode must be plain, card or media", null)
                }
                CoreProtocol.writeCardMode(this, mode)
                // The live card takes the new style now (the native card's anti-fold rules included).
                runCatching {
                    startService(Intent(this, CoreVpnService::class.java).setAction(CoreProtocol.ACTION_REFRESH_NOTIFICATION))
                }
                result.success(null)
            }
            "listApps" -> onIo(result) { listApps() }
            "appIcon" -> {
                val pkg = call.argument<String>("package")?.takeIf(V3AndroidVpnPrefs::isPackageName)
                    ?: return result.success(null)
                try {
                    icons.execute {
                        val png = appIcon(pkg)
                        main.post { result.success(png) }
                    }
                } catch (e: java.util.concurrent.RejectedExecutionException) {
                    // Too many at once (a fast scroll): the list asks again when the row is shown.
                    result.success(null)
                }
            }
            "tileInfo" -> result.success(
                mapOf(
                    "added" to CoreProtocol.tileFlag(this).exists(),
                    "nodeAdded" to CoreProtocol.nodeTileFlag(this).exists(),
                    "brand" to vendor(),
                    "sdk" to Build.VERSION.SDK_INT,
                )
            )
            "requestTile" -> requestTileService(
                CoreTileService::class.java,
                R.string.tile_label,
                R.drawable.ic_tile,
                CoreProtocol.tileFlag(this),
                result,
            )
            "requestNodeTile" -> requestTileService(
                NodeTileService::class.java,
                R.string.node_tile_label,
                R.drawable.ic_tile_node,
                CoreProtocol.nodeTileFlag(this),
                result,
            )
            "openNotificationSettings" -> result.success(openNotificationSettings())
            "openAutostart" -> result.success(openAutostart())
            "vpnSettings" -> result.success(
                runCatching { startActivity(Intent(android.provider.Settings.ACTION_VPN_SETTINGS)) }.isSuccess,
            )
            "exitUiKeepCore" -> result.success(exitV3UiKeepCore())
            "systemAccent" -> result.success(systemAccent())
            else -> result.notImplemented()
        }
    }

    /** Runs [work] on [io] and answers with its value, or its failure. */
    private fun onIo(result: MethodChannel.Result, work: () -> Any?) {
        io.execute {
            val r = runCatching(work)
            main.post {
                r.fold(
                    onSuccess = { result.success(it) },
                    onFailure = { result.error("io", it.message ?: it.toString(), null) },
                )
            }
        }
    }

    /**
     * Background UI sleep for V3: closes the Flutter UI process and leaves
     * `:core` serving the VPN, the card and the tiles. Refused while MimoX is
     * in front again or something it opened for a result (a file picker, the
     * VPN consent) is; the UI asks only while its session is serving.
     */
    private fun exitV3UiKeepCore(): Boolean {
        if (inForeground || awaitingResult) return false
        unbindCore()
        runCatching { finishAndRemoveTask() }.onFailure { finish() }
        main.postDelayed({
            if (!inForeground) {
                android.os.Process.killProcess(android.os.Process.myPid())
            }
        }, 250)
        return true
    }

    /** Material You accent colours (Android 12+), for light and dark; null before. */
    private fun systemAccent(): Map<String, Int>? {
        if (Build.VERSION.SDK_INT < Build.VERSION_CODES.S) return null
        return runCatching {
            mapOf(
                "light" to getColor(android.R.color.system_accent1_600),
                "dark" to getColor(android.R.color.system_accent1_200),
            )
        }.getOrNull()
    }

    private fun ensureV3ControlPlane(result: MethodChannel.Result) {
        withCoreService(
            onReady = { svc ->
                val id = nextReqId++
                pending[id] = object : MethodChannel.Result {
                    override fun success(error: Any?) {
                        val err = error as? String
                        if (err == null) {
                            runCatching {
                                startService(
                                    Intent(this@MainActivity, CoreVpnService::class.java)
                                        .setAction(CoreProtocol.ACTION_V3_START_CONTROL_PLANE),
                                )
                            }
                            result.success(null)
                        } else {
                            result.error("v3_control_plane", err, null)
                        }
                    }

                    override fun error(code: String, message: String?, details: Any?) =
                        result.error(code, message, details)

                    override fun notImplemented() = result.notImplemented()
                }
                val msg = Message.obtain(null, CoreProtocol.MSG_V3_ENSURE_CONTROL_PLANE).apply {
                    data = Bundle().apply {
                        putInt(CoreProtocol.KEY_REQ_ID, id)
                    }
                    replyTo = incoming
                }
                try {
                    svc.send(msg)
                } catch (e: android.os.RemoteException) {
                    pending.remove(id)?.error("v3_control_plane", "core process is not reachable", null)
                }
            },
            onFailed = { reason -> result.error("v3_control_plane", reason, null) },
        )
    }

    private fun prepareV3Vpn(result: MethodChannel.Result) {
        requestNotificationPermission()
        val consent = VpnService.prepare(this)
        if (consent == null) {
            notifyV3VpnGranted(result)
        } else {
            pendingV3VpnResult?.let { runCatching { it.success(false) } }
            pendingV3VpnResult = result
            @Suppress("DEPRECATION")
            startActivityForResult(consent, REQ_V3_VPN)
        }
    }

    private fun notifyV3VpnGranted(result: MethodChannel.Result) {
        withCoreService(
            onReady = { svc ->
                val id = nextReqId++
                pending[id] = object : MethodChannel.Result {
                    override fun success(error: Any?) {
                        val err = error as? String
                        if (err == null) {
                            result.success(true)
                        } else {
                            result.error("v3_vpn_grant", err, null)
                        }
                    }

                    override fun error(code: String, message: String?, details: Any?) =
                        result.error(code, message, details)

                    override fun notImplemented() = result.notImplemented()
                }
                val msg = Message.obtain(null, CoreProtocol.MSG_V3_VPN_GRANTED).apply {
                    data = Bundle().apply {
                        putInt(CoreProtocol.KEY_REQ_ID, id)
                    }
                    replyTo = incoming
                }
                try {
                    svc.send(msg)
                } catch (e: android.os.RemoteException) {
                    pending.remove(id)?.error("v3_vpn_grant", "core process is not reachable", null)
                }
            },
            onFailed = { reason -> result.error("v3_vpn_grant", reason, null) },
        )
    }

    private fun requestNotificationPermission() {
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU &&
            checkSelfPermission(Manifest.permission.POST_NOTIFICATIONS) != PackageManager.PERMISSION_GRANTED
        ) {
            requestPermissions(arrayOf(Manifest.permission.POST_NOTIFICATIONS), REQ_NOTIFY)
        }
    }

    private fun listApps(): List<Map<String, Any>> {
        val pm = packageManager
        return pm.getInstalledApplications(0)
            .asSequence()
            .filter { it.packageName != packageName }
            .take(MAX_APPS)
            .map {
                mapOf(
                    "package" to it.packageName,
                    "label" to pm.getApplicationLabel(it).toString().take(128),
                    "system" to ((it.flags and ApplicationInfo.FLAG_SYSTEM) != 0),
                )
            }
            .sortedBy { (it["label"] as String).lowercase() }
            .toList()
    }

    companion object {
        private val startupMillis = System.currentTimeMillis()
        private val cleanupStarted = AtomicBoolean()
        private const val SESSION_TAG = "MimoXSession"
        private const val BIND_TIMEOUT_MS = 5_000L
        private const val REQ_VPN = 1001
        private const val REQ_NOTIFY = 1002
        private const val REQ_V3_VPN = 1003
        private const val REQ_QR_SCAN = 1004
        private const val REQ_PICK_FOLDER = 1005
        /** At most this many apps are listed for the per-app page. */
        private const val MAX_APPS = 5000
    }
}
