package io.github.seweratian.mimox

import android.Manifest
import android.appwidget.AppWidgetManager
import android.content.BroadcastReceiver
import android.content.IntentFilter
import android.os.PowerManager
import android.content.ComponentName
import android.content.Context
import android.content.Intent
import android.content.ServiceConnection
import android.content.pm.ApplicationInfo
import android.content.pm.PackageManager
import android.net.Uri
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
import io.github.seweratian.mimox.core.CoreProtocol
import io.github.seweratian.mimox.core.CoreTileService
import io.github.seweratian.mimox.core.CoreVpnService
import io.github.seweratian.mimox.core.ensureNotificationChannels
import io.github.seweratian.mimox.core.MimoWidget
import io.github.seweratian.mimox.core.NodeTileService
import io.github.seweratian.mimox.host.IncomingShare
import io.github.seweratian.mimox.host.QrScanActivity
import io.github.seweratian.mimox.host.SafFolderReader
import io.github.seweratian.mimox.host.HostFiles
import io.github.seweratian.mimox.host.updateApk
import io.github.seweratian.mimox.host.AndroidVpnPrefs
import io.github.seweratian.mimox.host.updateCacheStats
import java.util.concurrent.Executors
import java.util.concurrent.atomic.AtomicBoolean

/** Flutter <-> `:core` bridge for the UI process. */
class MainActivity : FlutterActivity() {

    private var powerReceiver: BroadcastReceiver? = null

    private fun stopPowerEvents() {
        powerReceiver?.let { unregisterReceiver(it) }
        powerReceiver = null
    }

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
            // with app=null.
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
    }

    private fun failPending(reason: String) {
        val entries = pending.values.toList()
        pending.clear()
        for (r in entries) {
            runCatching { r.success(reason) }
        }
    }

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

    private var pendingVpnResult: MethodChannel.Result? = null
    private var pendingQrResult: MethodChannel.Result? = null
    private var pendingFolderResult: MethodChannel.Result? = null

    override fun configureFlutterEngine(flutterEngine: FlutterEngine) {
        super.configureFlutterEngine(flutterEngine)
        val messenger = flutterEngine.dartExecutor.binaryMessenger
        appChannel = MethodChannel(messenger, "mimox/app").apply { setMethodCallHandler(::onMethodCall) }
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
     * exited earlier (reusing [bindCore]).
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

    override fun onDestroy() {
        stopPowerEvents()
        appChannel = null
        dartLinkReady = false
        dartImportReady = false
        pendingIncomingImport = null
        failPending("activity destroyed")
        failWaitingBind("activity destroyed")
        pendingVpnResult?.let { runCatching { it.success(false) } }
        pendingVpnResult = null
        pendingQrResult?.let { runCatching { it.success(null) } }
        pendingQrResult = null
        pendingFolderResult?.let { runCatching { it.success(null) } }
        pendingFolderResult = null
        unbindCore()
        io.shutdown()
        icons.shutdownNow()
        super.onDestroy()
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
        runCatching { ensureNotificationChannels(this) }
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
        return openAppDetails()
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

    private fun openAppDetails(): Boolean = runCatching {
        startActivity(
            Intent(android.provider.Settings.ACTION_APPLICATION_DETAILS_SETTINGS)
                .setData(android.net.Uri.fromParts("package", packageName, null))
                .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
        )
    }.isSuccess

    /** Where the user allows home screen shortcuts: Xiaomi's permission list, else the app's settings. */
    private fun openShortcutPermission(): Boolean = vendor() == "xiaomi" && runCatching {
        startActivity(
            Intent("miui.intent.action.APP_PERM_EDITOR")
                .setPackage("com.miui.securitycenter")
                .putExtra("extra_pkgname", packageName)
                .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
        )
    }.isSuccess || openAppDetails()

    /**
     * Has the launcher ask where to put the widget; false when it cannot.
     * True says only that the launcher took the request: those of Chinese
     * phone makers then show nothing without the shortcut permission.
     */
    private fun requestWidget(): Boolean = runCatching {
        getSystemService(AppWidgetManager::class.java)
            ?.requestPinAppWidget(ComponentName(this, MimoWidget::class.java), null, null) == true
    }.getOrDefault(false)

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
        return openAppDetails()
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
        if (requestCode == REQ_VPN) {
            val result = pendingVpnResult
            pendingVpnResult = null
            if (result == null) return
            if (resultCode == RESULT_OK) {
                notifyVpnGranted(result)
            } else {
                result.success(false)
            }
        }
    }

    /**
     * Narrow UI-process channel ("mimox/app"). Never loads libmimox_controlplane.so
     * or NativeCore in the UI process: all control-plane calls are forwarded to `:core`.
     */
    private fun onMethodCall(call: MethodCall, result: MethodChannel.Result) {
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
            "ensureControlPlane" -> ensureControlPlane(result)
            "prepareVpn" -> prepareVpn(result)
            // The Android settings. Files under <filesDir>/v3/ that :core reads.
            "getVpnPrefs" -> onIo(result) { HostFiles.readVpnPrefs(filesDir).toMap() }
            "setVpnPrefs" -> {
                val prefs = try {
                    AndroidVpnPrefs.fromChannel(call.arguments as? Map<*, *> ?: emptyMap<String, Any>())
                } catch (e: IllegalArgumentException) {
                    return result.error("invalid_vpn_prefs", e.message, null)
                }
                onIo(result) { HostFiles.writeVpnPrefs(filesDir, prefs).let { null } }
            }
            "rememberProfile" -> {
                val id = call.argument<String>("profileId")?.takeIf(HostFiles::isProfileId)
                    ?: return result.error("bad_args", "invalid profile id", null)
                val epoch = call.argument<String>("catalogEpoch")?.takeIf(HostFiles::isProfileId)
                    ?: return result.error("bad_args", "invalid catalog epoch", null)
                onIo(result) { HostFiles.setLastProfile(filesDir, id, epoch).let { null } }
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
                val pkg = call.argument<String>("package")?.takeIf(AndroidVpnPrefs::isPackageName)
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
            "requestWidget" -> result.success(requestWidget())
            "openShortcutPermission" -> result.success(openShortcutPermission())
            "openLink" -> result.success(
                runCatching { startActivity(Intent(Intent.ACTION_VIEW, Uri.parse(call.arguments as String))) }.isSuccess,
            )
            "exitUiKeepCore" -> result.success(exitUiKeepCore())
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
     * Background UI sleep: closes the Flutter UI process and leaves
     * `:core` serving the VPN, the card and the tiles. Refused while MimoX is
     * in front again or something it opened for a result (a file picker, the
     * VPN consent) is; the UI asks only while its session is serving.
     */
    private fun exitUiKeepCore(): Boolean {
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

    private fun ensureControlPlane(result: MethodChannel.Result) {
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
                                        .setAction(CoreProtocol.ACTION_START_CONTROL_PLANE),
                                )
                            }
                            result.success(null)
                        } else {
                            result.error("control_plane", err, null)
                        }
                    }

                    override fun error(code: String, message: String?, details: Any?) =
                        result.error(code, message, details)

                    override fun notImplemented() = result.notImplemented()
                }
                val msg = Message.obtain(null, CoreProtocol.MSG_ENSURE_CONTROL_PLANE).apply {
                    data = Bundle().apply {
                        putInt(CoreProtocol.KEY_REQ_ID, id)
                    }
                    replyTo = incoming
                }
                try {
                    svc.send(msg)
                } catch (e: android.os.RemoteException) {
                    pending.remove(id)?.error("control_plane", "core process is not reachable", null)
                }
            },
            onFailed = { reason -> result.error("control_plane", reason, null) },
        )
    }

    private fun prepareVpn(result: MethodChannel.Result) {
        requestNotificationPermission()
        val consent = VpnService.prepare(this)
        if (consent == null) {
            notifyVpnGranted(result)
        } else {
            pendingVpnResult?.let { runCatching { it.success(false) } }
            pendingVpnResult = result
            @Suppress("DEPRECATION")
            startActivityForResult(consent, REQ_VPN)
        }
    }

    private fun notifyVpnGranted(result: MethodChannel.Result) {
        withCoreService(
            onReady = { svc ->
                val id = nextReqId++
                pending[id] = object : MethodChannel.Result {
                    override fun success(error: Any?) {
                        val err = error as? String
                        if (err == null) {
                            result.success(true)
                        } else {
                            result.error("vpn_grant", err, null)
                        }
                    }

                    override fun error(code: String, message: String?, details: Any?) =
                        result.error(code, message, details)

                    override fun notImplemented() = result.notImplemented()
                }
                val msg = Message.obtain(null, CoreProtocol.MSG_VPN_GRANTED).apply {
                    data = Bundle().apply {
                        putInt(CoreProtocol.KEY_REQ_ID, id)
                    }
                    replyTo = incoming
                }
                try {
                    svc.send(msg)
                } catch (e: android.os.RemoteException) {
                    pending.remove(id)?.error("vpn_grant", "core process is not reachable", null)
                }
            },
            onFailed = { reason -> result.error("vpn_grant", reason, null) },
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
        private const val REQ_NOTIFY = 1002
        private const val REQ_VPN = 1003
        private const val REQ_QR_SCAN = 1004
        private const val REQ_PICK_FOLDER = 1005
        /** At most this many apps are listed for the per-app page. */
        private const val MAX_APPS = 5000
    }
}
