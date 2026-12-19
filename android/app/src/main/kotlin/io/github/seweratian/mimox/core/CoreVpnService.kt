package io.github.seweratian.mimox.core

import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.content.Intent
import android.content.pm.PackageManager
import android.content.pm.ServiceInfo
import android.media.MediaMetadata
import android.media.session.MediaSession
import android.media.session.PlaybackState
import android.net.ConnectivityManager
import android.net.LinkProperties
import android.net.Network
import android.net.NetworkCapabilities
import android.net.ProxyInfo
import android.net.VpnService
import android.service.quicksettings.TileService
import android.content.ComponentName
import android.os.Build
import android.os.Bundle
import android.os.Handler
import android.os.IBinder
import android.os.Looper
import android.os.Message
import android.os.Messenger
import android.os.ParcelFileDescriptor
import android.os.RemoteException
import android.util.Log
import io.github.seweratian.mimox.MainActivity
import io.github.seweratian.mimox.R
import io.github.seweratian.mimox.core.CoreProtocol.AppMode
import io.github.seweratian.mimox.core.CoreProtocol.State
import io.github.seweratian.mimox.v3.V3AndroidFiles
import io.github.seweratian.mimox.v3.V3AndroidHost
import io.github.seweratian.mimox.v3.V3BridgeResult
import io.github.seweratian.mimox.v3.V3ControlPlaneBridge
import io.github.seweratian.mimox.v3.V3EstablishedTun
import io.github.seweratian.mimox.v3.V3Grant
import io.github.seweratian.mimox.v3.V3CardPoller
import io.github.seweratian.mimox.v3.V3LocalSocketTransport
import io.github.seweratian.mimox.v3.V3NodeGroup
import io.github.seweratian.mimox.v3.V3Platform
import io.github.seweratian.mimox.v3.V3RenderedConfig
import io.github.seweratian.mimox.v3.V3SessionApi
import io.github.seweratian.mimox.v3.routeV3ActionStop
import io.github.seweratian.mimox.v3.routeV3Revoke
import java.io.File
import java.io.IOException
import java.security.SecureRandom
import java.util.concurrent.Executors
import java.util.concurrent.Future
import java.util.concurrent.TimeUnit

/**
 * Runs mihomo behind a VpnService, in the separate `:core` process so the
 * tunnel survives the UI process being killed (SPEC §6.1).
 */
class CoreVpnService : VpnService() {

    private val clients = mutableListOf<Messenger>()
    // Single main-thread Handler owning generation (runSeq), session state, and clients.
    private val main: Handler = Handler(Looper.getMainLooper()) { msg ->
        when (msg.what) {
            CoreProtocol.MSG_REGISTER -> msg.replyTo?.let {
                if (it !in clients) clients += it
                pushState(it, stateFrame())
            }
            CoreProtocol.MSG_UNREGISTER -> msg.replyTo?.let { clients -= it }
            CoreProtocol.MSG_VALIDATE, CoreProtocol.MSG_RELOAD, CoreProtocol.MSG_CALL -> handleRequest(msg)
            CoreProtocol.MSG_V3_ENSURE_CONTROL_PLANE, CoreProtocol.MSG_V3_VPN_GRANTED -> handleV3Message(msg)
        }
        true
    }
    private val messenger = Messenger(main)
    // All native calls are serialised on one thread; they can block.
    private val worker = Executors.newSingleThreadExecutor()
    // Dedicated worker for V3 control-plane bridge calls (never blocks main or legacy worker).
    private val v3Worker = Executors.newSingleThreadExecutor()
    // The V3 release of the instance destroyed before this one was made. The
    // Go control plane is one per process, so it must stop before ours starts.
    private val previousV3Release = v3Release
    @Volatile private var v3ControlPlaneStarted = false
    @Volatile private var v3HostInstance: V3AndroidHost? = null
    private val v3XrayLock = Any()
    private var v3XrayProcess: Process? = null

    private fun getOrCreateV3Host(): V3AndroidHost {
        v3HostInstance?.let { return it }
        return synchronized(this) {
            v3HostInstance ?: V3AndroidHost(v3Platform, ownership).also { v3HostInstance = it }
        }
    }

    private val v3Platform = object : V3Platform {
        override fun hasVpnPermission(): Boolean =
            VpnService.prepare(this@CoreVpnService) == null

        override fun defaultXrayBinary(): String = xrayBinary()

        override fun probe(
            input: String, output: String, xray: String, port: Int, user: String, password: String,
        ) = OfflineProbe.run(xrayBinary(), xray, port, user, password) {
            check(NativeCore.nativeCall(input, output) == null)
        }

        override fun nativeSetMode(mode: String): String? = NativeCore.nativeSetMode(mode)

        override fun nativeValidate(homeDir: String, configPath: String, xrayBin: String): String? =
            NativeCore.nativeValidate(homeDir, configPath, xrayBin)

        override fun establishTun(configPath: String): V3EstablishedTun? {
            val cm = getSystemService(ConnectivityManager::class.java)
            val underlying = findUnderlyingNetwork(cm)
            val initialDns = collectSystemDns(cm, underlying)
            val nat64Prefix = collectNat64Prefix(cm, underlying)
            // The user's V3 VPN options, read afresh for every TUN; the
            // rendered config decides IPv6 and the local port to append.
            val prefs = V3AndroidFiles.readVpnPrefs(filesDir)
            val config = runCatching { java.io.File(configPath).useLines { V3RenderedConfig.read(it) } }
                .getOrDefault(V3RenderedConfig(ipv6 = false, mixedPort = null))
            val opts = Options(
                mode = prefs.perAppMode.appMode,
                apps = prefs.packages,
                mtu = MTU,
                ipv6 = prefs.tunIpv6(config.ipv6),
                allowBypass = prefs.allowBypass,
                bypassLan = prefs.bypassLan,
                httpPort = prefs.httpProxyPort(config.mixedPort),
            )
            val builder = Builder()
            // The host reports the reason (VpnEstablishFailed) and cleans up.
            configureVpnBuilder(builder, opts, nat64Prefix)?.let { throw IllegalStateException(it) }
            val pfd = builder.establish() ?: return null
            return V3EstablishedTun(fd = pfd.detachFd(), initialDns = initialDns)
        }

        override fun prepareCoreStart(controllerSocket: String, initialDns: String) {
            runCatching { java.io.File(controllerSocket).delete() }
            pushSystemDns(initialDns, force = true)
        }

        override fun nativeStart(
            homeDir: String,
            configPath: String,
            tunFd: Int,
            controllerSocket: String,
            secret: String,
            xrayBin: String,
        ): String? = NativeCore.nativeStart(homeDir, configPath, tunFd, controllerSocket, secret, xrayBin)

        override fun nativeStop() = NativeCore.nativeStop()

        override fun validateXray(xrayBin: String, xrayConfigPath: String): String? =
            validateV3XrayProcess(xrayBin, xrayConfigPath)

        override fun startXray(xrayBin: String, xrayConfigPath: String): String? =
            startV3XrayProcess(xrayBin, xrayConfigPath)

        override fun stopXray() = stopV3XrayProcess()

        override fun isXrayAlive(): Boolean = synchronized(v3XrayLock) {
            v3XrayProcess?.isAlive == true
        }

        override fun closeFd(fd: Int) {
            ParcelFileDescriptor.adoptFd(fd).close()
        }

        override fun enterForeground() {
            // Keep the service started so swiping away the UI process does not tear down :core.
            runCatching {
                startService(
                    Intent(this@CoreVpnService, CoreVpnService::class.java)
                        .setAction(CoreProtocol.ACTION_V3_START_CONTROL_PLANE),
                )
            }
            enterV3Foreground()
        }

        override fun leaveForeground() {
            main.removeCallbacks(v3CardTick)
            stopForeground(STOP_FOREGROUND_REMOVE)
            runCatching { getSystemService(NotificationManager::class.java).cancel(NOTIFICATION_ID) }
            foregroundServiceState = ResourceStopState.STOPPED
            // Card styles stay with a Connect button, as after a legacy stop.
            main.post { showV3IdleCard(null) }
        }

        override fun registerNetworkCallback() = this@CoreVpnService.registerNetworkCallback()

        override fun unregisterNetworkCallback() = this@CoreVpnService.unregisterNetworkCallback()

        override fun onStateChanged(running: Boolean) {
            if (!isAnyLegacyActive()) {
                if (!running) activeNode = null
                current = if (running) State.RUNNING else State.IDLE
                refreshTiles(this@CoreVpnService)
            }
        }
    }

    private fun handleV3Message(msg: Message) {
        val what = msg.what
        val reqId = msg.data.getInt(CoreProtocol.KEY_REQ_ID)
        val replyTo = msg.replyTo
        // The grant takes its epoch now, in event order with onRevoke; the
        // worker only reports it to Go, which drops it if a revocation is newer.
        val grantEpoch = if (what == CoreProtocol.MSG_V3_VPN_GRANTED) getOrCreateV3Host().onGranted() else null
        v3Worker.execute {
            val error: String? = when (what) {
                CoreProtocol.MSG_V3_ENSURE_CONTROL_PLANE -> ensureV3ControlPlaneOnWorker()
                CoreProtocol.MSG_V3_VPN_GRANTED -> notifyV3VpnGrantedOnWorker(grantEpoch!!)
                else -> "unknown V3 message $what"
            }
            if (replyTo != null) {
                val reply = Message.obtain(null, what + CoreProtocol.REPLY_OFFSET).apply {
                    data = Bundle().apply {
                        putInt(CoreProtocol.KEY_REQ_ID, reqId)
                        putString(CoreProtocol.KEY_ERROR, error)
                    }
                }
                runCatching { replyTo.send(reply) }
            }
        }
    }

    // On first launch the VPN cannot yet fetch rule data through itself.
    // Publish complete files only, without replacing downloaded updates.
    private fun seedGeoData() {
        val dir = File(V3ControlPlaneBridge.dataDir(filesDir), "engine")
        dir.mkdirs()
        for (name in listOf("GeoSite.dat", "geoip.metadb")) {
            val target = File(dir, name)
            if (io.github.seweratian.mimox.v3.GeoDataValidator.isValid(name, target)) continue
            val temp = File.createTempFile("geo", ".tmp", dir)
            try {
                assets.open(name).use { input -> temp.outputStream().use { input.copyTo(it) } }
                if (!temp.renameTo(target)) throw IOException("Cannot install $name")
            } finally {
                temp.delete()
            }
        }
    }

    /** Must run on [v3Worker]. Starts libmimox_controlplane.so once and returns null on success. */
    private fun ensureV3ControlPlaneOnWorker(): String? {
        if (v3ControlPlaneStarted) return null
        runCatching { previousV3Release?.get() }
        try {
            seedGeoData()
        } catch (e: IOException) {
            return "Unable to initialize offline rule data"
        }
        val host = getOrCreateV3Host()
        return when (val res = V3ControlPlaneBridge.start(filesDir, host, host.gate.current())) {
            is V3BridgeResult.Ok -> {
                v3ControlPlaneStarted = true
                null
            }
            is V3BridgeResult.Failed -> res.error
            is V3BridgeResult.Unavailable -> res.reason
        }
    }

    /**
     * Must run on [v3Worker]. Reports a grant whose [epoch] the gate issued
     * when the event arrived; Go refuses it if a later revocation was seen.
     */
    private fun notifyV3VpnGrantedOnWorker(epoch: Long): String? {
        if (!v3ControlPlaneStarted) return null
        return when (val res = V3ControlPlaneBridge.notifyVpnState(V3Grant.GRANTED, epoch)) {
            is V3BridgeResult.Ok -> null
            is V3BridgeResult.Failed -> res.error
            is V3BridgeResult.Unavailable -> res.reason
        }
    }

    /** Must run on [v3Worker]. */
    private fun stopV3ControlPlaneOnWorker() {
        if (!v3ControlPlaneStarted) return
        v3ControlPlaneStarted = false
        val res = V3ControlPlaneBridge.stop()
        if (res !is V3BridgeResult.Ok) {
            Log.w(TAG, "V3 control plane stop: $res")
        }
    }

    private fun runOnMain(block: () -> Unit) {
        if (Looper.myLooper() == Looper.getMainLooper()) {
            block()
        } else {
            main.post(block)
        }
    }

    /** Validate / reload run on [worker] (they can block); the reply goes to msg.replyTo. */
    private fun handleRequest(msg: Message) {
        val what = msg.what
        val reqId = msg.data.getInt(CoreProtocol.KEY_REQ_ID)
        val replyTo = msg.replyTo ?: return
        val callIn = msg.data.getString(CoreProtocol.KEY_IN)
        val callOut = msg.data.getString(CoreProtocol.KEY_OUT)
        val reqSeq = runSeq
        if (what == CoreProtocol.MSG_RELOAD && (state != State.RUNNING || revoked || !coreRunning)) {
            if (callIn != null) runCatching { java.io.File(callIn).delete() }
            val err = if (revoked) "VPN was revoked" else "core is not running"
            Log.i(TAG, "reload rejected on main reqId=$reqId seq=$reqSeq: $err")
            runCatching {
                replyTo.send(
                    Message.obtain(null, what + CoreProtocol.REPLY_OFFSET).apply {
                        data = Bundle().apply {
                            putInt(CoreProtocol.KEY_REQ_ID, reqId)
                            putString(CoreProtocol.KEY_ERROR, err)
                        }
                    },
                )
            }
            return
        }
        worker.execute {
            val candidate = if (callIn != null && what != CoreProtocol.MSG_CALL) java.io.File(callIn) else CoreProtocol.candidateFile(this)
            val error = try {
                runCatching {
                    when (what) {
                        CoreProtocol.MSG_CALL ->
                            if (callIn == null || callOut == null) "bad call" else NativeCore.nativeCall(callIn, callOut)
                        CoreProtocol.MSG_VALIDATE ->
                            NativeCore.nativeValidate(
                                CoreProtocol.homeDir(this).absolutePath,
                                candidate.absolutePath,
                                xrayBinary(),
                            )
                        else -> if (!VpnLifecycleGuard.canApplyReload(reqSeq, runSeq, revoked, coreRunning)) {
                            val err = if (revoked) "VPN was revoked" else "core is not running"
                            Log.i(TAG, "reload rejected before nativeReload reqId=$reqId seq=$reqSeq: $err")
                            err
                        } else {
                            Log.i(TAG, "reload begin reqId=$reqId seq=$reqSeq")
                            val reloadErr = NativeCore.nativeReload(candidate.absolutePath)
                            if (reloadErr != null) {
                                reloadErr
                            } else if (!VpnLifecycleGuard.canApplyReload(reqSeq, runSeq, revoked, coreRunning)) {
                                // Superseded or revoked while nativeReload ran: do not persist candidate
                                // or report a live reload success.
                                val err = if (revoked) "VPN was revoked" else "core is not running"
                                Log.i(TAG, "reload aborted after nativeReload reqId=$reqId seq=$reqSeq: $err")
                                err
                            } else {
                                candidate.copyTo(CoreProtocol.configFile(this), overwrite = true)
                                null
                            }
                        }
                    }
                }.getOrElse { it.message ?: it.toString() }
            } finally {
                if (callIn != null && what != CoreProtocol.MSG_CALL) runCatching { candidate.delete() }
            }
            val reply = Message.obtain(null, what + CoreProtocol.REPLY_OFFSET).apply {
                data = Bundle().apply {
                    putInt(CoreProtocol.KEY_REQ_ID, reqId)
                    putString(CoreProtocol.KEY_ERROR, error)
                }
            }
            try {
                replyTo.send(reply)
            } catch (e: RemoteException) {
                // client went away
            }
        }
    }

    private var mtu = MTU
    @Volatile private var state = State.IDLE
    @Volatile private var runSeq = 0

    /** Session facts (M4-AND-01). This service object, for the UI to tell a restart. */
    private val instanceId = randomSecret().take(16)
    /** The system revoked the VPN since the last start. */
    @Volatile private var revoked = false
    /** The [runSeq] whose core runs; -1 when none. Set on [worker]. */
    @Volatile private var coreRun = -1
    /** Observed states of the three runtime resources for stop/revoke read-back (M4-AND-02). */
    @Volatile private var vpnInterfaceState = ResourceStopState.STOPPED
    @Volatile private var foregroundServiceState = ResourceStopState.STOPPED
    @Volatile private var coreResourceState = ResourceStopState.STOPPED
    private var lastError: String? = null
    private var secret: String = ""

    private val networkCallback = NetworkCallbackSlot<ConnectivityManager.NetworkCallback>(
        systemRegister = { getSystemService(ConnectivityManager::class.java).registerDefaultNetworkCallback(it) },
        systemUnregister = { getSystemService(ConnectivityManager::class.java).unregisterNetworkCallback(it) },
    )
    private var activeNetwork: Network? = null
    @Volatile private var lastSystemDns: String? = null
    /** The card's node (its group's choice), read every few seconds. */
    @Volatile private var cardNode: String? = null
    private var lastUp = 0L
    private var lastDown = 0L
    private var ticks = 0
    private var notifiedRunning = false
    private var showingNotification = false

    private val trafficTick = object : Runnable {
        override fun run() {
            if (state != State.RUNNING || revoked) return
            val seq = runSeq
            val readNode = ticks++ % 5 == 0
            val mode = cardMode
            if (mode == CoreProtocol.CARD_MODE_NATIVE) {
                // Native control card avoids 1s speed-update spam so HyperOS /
                // ColorOS / OriginOS do not rate-limit or fold the notification.
                if (readNode || !notifiedRunning) {
                    worker.execute {
                        val c = CardNodes.load(this@CoreVpnService)
                        val nextNode = if (c == null) null else (CardNodes.now(this@CoreVpnService, secret, c.group) ?: cardNode)
                        main.post {
                            if (seq != runSeq || revoked || state != State.RUNNING) return@post
                            val changed = nextNode != cardNode || !notifiedRunning
                            cardNode = nextNode
                            activeNode = nextNode
                            if (changed) {
                                notifiedRunning = true
                                updateNotification(lastUp, lastDown)
                                refreshTiles(this@CoreVpnService)
                            }
                        }
                    }
                }
            } else {
                worker.execute {
                    val prevNode = cardNode
                    var nextNode = prevNode
                    if (readNode) {
                        val c = CardNodes.load(this@CoreVpnService)
                        nextNode = if (c == null) null else (CardNodes.now(this@CoreVpnService, secret, c.group) ?: cardNode)
                        cardNode = nextNode
                        activeNode = nextNode
                    }
                    val t = runCatching { NativeCore.nativeTraffic() }.getOrNull() ?: return@execute
                    main.post {
                        if (seq == runSeq && !revoked && state == State.RUNNING) {
                            notifiedRunning = true
                            updateNotification(t[0], t[1])
                            if (nextNode != prevNode) refreshTiles(this@CoreVpnService)
                        }
                    }
                }
            }
            main.postDelayed(this, 1000)
        }
    }

    override fun onBind(intent: Intent?): IBinder? =
        if (intent?.action == CoreProtocol.ACTION_BIND_STATE) messenger.binder else super.onBind(intent)

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        when (intent?.action) {
            CoreProtocol.ACTION_START -> {
                // Must enter the foreground quickly after startForegroundService().
                enterForeground()
                if (v3HostInstance?.isActive() == true) {
                    stop("V3 VPN session is active; stop it first")
                } else {
                    val o = Options.from(intent)
                    o.save(this)
                    start(o)
                }
            }
            CoreProtocol.ACTION_START_LAST -> {
                enterForeground()
                if (v3HostInstance?.isActive() == true) {
                    stop("V3 VPN session is active; stop it first")
                } else if (!CoreProtocol.configFile(this).exists()) {
                    stop("connect once in MimoX first")
                } else {
                    start(Options.load(this))
                }
            }
            CoreProtocol.ACTION_V3_START_CONTROL_PLANE -> {
                v3Worker.execute {
                    val err = ensureV3ControlPlaneOnWorker()
                    if (err != null) Log.w(TAG, "V3 control plane start: $err")
                }
            }
            CoreProtocol.ACTION_V3_VPN_GRANTED -> {
                val epoch = getOrCreateV3Host().onGranted()
                v3Worker.execute {
                    val err = notifyV3VpnGrantedOnWorker(epoch)
                    if (err != null) Log.w(TAG, "V3 notifyVpnState(GRANTED): $err")
                }
            }
            CoreProtocol.ACTION_V3_STOP_CONTROL_PLANE -> {
                v3Worker.execute { stopV3ControlPlaneOnWorker() }
            }
            CoreProtocol.ACTION_V3_CONNECT -> connectV3()
            CoreProtocol.ACTION_STOP -> requestStop()
            CoreProtocol.ACTION_NODE_PREV, CoreProtocol.ACTION_NODE_NEXT -> {
                val delta = if (intent.action == CoreProtocol.ACTION_NODE_NEXT) 1 else -1
                if (v3Running()) stepV3Node(delta) else stepNode(delta)
            }
            CoreProtocol.ACTION_REFRESH_NOTIFICATION -> {
                if (cardMode != CoreProtocol.CARD_MODE_MEDIA) {
                    session?.isActive = false
                }
                if (v3Running()) {
                    // A new card style or node: rebuild now; the tick keeps it current.
                    showingNotification = true
                    v3Ticks = 0
                    updateV3Notification(v3Rates)
                    main.removeCallbacks(v3CardTick)
                    main.post(v3CardTick)
                    refreshTiles(this)
                } else if (state == State.RUNNING) {
                    cardNode = activeNode ?: cardNode
                    notifiedRunning = true
                    updateNotification(lastUp, lastDown)
                    refreshTiles(this)
                } else if (idleEverywhere()) {
                    if (cardMode == CoreProtocol.CARD_MODE_PLAIN) {
                        showingNotification = false
                        session?.isActive = false
                        getSystemService(NotificationManager::class.java).cancel(NOTIFICATION_ID)
                        leaveForeground(STOP_FOREGROUND_REMOVE)
                        stopSelf()
                    } else if (showingNotification) {
                        ensureChannels()
                        runCatching {
                            getSystemService(NotificationManager::class.java).notify(NOTIFICATION_ID, buildIdleNotification(lastError))
                        }
                    } else {
                        stopSelf()
                    }
                }
            }
            CoreProtocol.ACTION_HIDE_CARD -> {
                showingNotification = false
                getSystemService(NotificationManager::class.java).cancel(NOTIFICATION_ID)
                if (idleEverywhere()) {
                    session?.isActive = false
                    leaveForeground(STOP_FOREGROUND_REMOVE)
                    stopSelf()
                }
            }
            CoreProtocol.ACTION_CLEAR_SNAPSHOT -> {
                CoreProtocol.configFile(this).delete()
                CardNodes.file(this).delete()
                CardNodes.pickFile(this).delete()
                CoreProtocol.lastStart(this).edit().clear().commit()
                cardNode = null
                activeNode = null
                refreshTiles(this)
                if (state == State.IDLE || state == State.ERROR) {
                    showingNotification = false
                    getSystemService(NotificationManager::class.java).cancel(NOTIFICATION_ID)
                    session?.isActive = false
                    leaveForeground(STOP_FOREGROUND_REMOVE)
                    stopSelf()
                }
            }
            // Restarted by the system with a null intent: nothing to resume yet (M0).
            else -> if (state == State.IDLE && !v3ControlPlaneStarted) stopSelf()
        }
        return START_NOT_STICKY
    }

    /** What a start needs besides the config file; kept for the tile and boot. */
    data class Options(
        val mode: AppMode,
        val apps: List<String>,
        val mtu: Int,
        val ipv6: Boolean,
        val allowBypass: Boolean,
        val bypassLan: Boolean,
        val httpPort: Int,
    ) {
        fun save(ctx: android.content.Context) {
            CoreProtocol.lastStart(ctx).edit()
                .putString("mode", mode.name)
                .putStringSet("apps", apps.toSet())
                .putInt("mtu", mtu)
                .putBoolean("ipv6", ipv6)
                .putBoolean("allowBypass", allowBypass)
                .putBoolean("bypassLan", bypassLan)
                .putInt("httpPort", httpPort)
                .apply()
        }

        companion object {
            fun from(i: Intent) = Options(
                mode = runCatching { AppMode.valueOf(i.getStringExtra(CoreProtocol.EXTRA_APP_MODE) ?: "ALL") }.getOrDefault(AppMode.ALL),
                apps = i.getStringArrayListExtra(CoreProtocol.EXTRA_APPS) ?: arrayListOf(),
                mtu = i.getIntExtra(CoreProtocol.EXTRA_MTU, MTU).coerceIn(1280, 9000),
                ipv6 = i.getBooleanExtra(CoreProtocol.EXTRA_IPV6, true),
                allowBypass = i.getBooleanExtra(CoreProtocol.EXTRA_ALLOW_BYPASS, false),
                bypassLan = i.getBooleanExtra(CoreProtocol.EXTRA_BYPASS_LAN, false),
                httpPort = i.getIntExtra(CoreProtocol.EXTRA_HTTP_PORT, 0),
            )

            fun load(ctx: android.content.Context): Options {
                val p = CoreProtocol.lastStart(ctx)
                return Options(
                    mode = runCatching { AppMode.valueOf(p.getString("mode", "ALL")!!) }.getOrDefault(AppMode.ALL),
                    apps = p.getStringSet("apps", emptySet())!!.toList(),
                    mtu = p.getInt("mtu", MTU).coerceIn(1280, 9000),
                    ipv6 = p.getBoolean("ipv6", true),
                    allowBypass = p.getBoolean("allowBypass", false),
                    bypassLan = p.getBoolean("bypassLan", false),
                    httpPort = p.getInt("httpPort", 0),
                )
            }
        }
    }

    /** Stops the Go core (and closes its TUN device) on [worker], updating resource read-back. */
    private fun stopCoreOnWorker() {
        if (!coreRunning) {
            coreRun = -1
            coreResourceState = ResourceStopState.STOPPED
            if (vpnInterfaceState == ResourceStopState.RUNNING) {
                vpnInterfaceState = ResourceStopState.STOPPED
            }
            releaseLegacyIfStopped()
            return
        }
        val stoppedOk = runCatching { NativeCore.nativeStop() }.isSuccess
        if (stoppedOk) {
            coreRunning = false
            coreRun = -1
            coreResourceState = ResourceStopState.STOPPED
            vpnInterfaceState = ResourceStopState.STOPPED
            releaseLegacyIfStopped()
        } else {
            coreRunning = false
            coreRun = -1
            coreResourceState = ResourceStopState.UNKNOWN
            vpnInterfaceState = ResourceStopState.UNKNOWN
        }
    }

    /**
     * Gives the VPN back to V3 once the legacy TUN and core are known to be
     * closed; an UNKNOWN one keeps it until the service goes. On [worker].
     */
    private fun releaseLegacyIfStopped() {
        VpnLifecycleGuard.releaseLegacyIfStopped(ownership, coreResourceState, vpnInterfaceState)
    }

    /** Starting while running is a full restart: per-app changes need a new TUN. */
    private fun start(o: Options) {
        val seq = ++runSeq
        mtu = o.mtu
        cardNode = null
        activeNode = null
        ticks = 0
        notifiedRunning = false
        revoked = false
        setState(State.STARTING)
        worker.execute {
            if (!VpnLifecycleGuard.canCommitStart(seq, runSeq, revoked)) return@execute
            if (coreRunning) {
                stopCoreOnWorker()
                if (!VpnLifecycleGuard.canCommitStart(seq, runSeq, revoked)) return@execute
            }
            val err = runCatching { startCore(o, seq) }.getOrElse { it.message ?: it.toString() }
            if (err != null && !coreRunning) releaseLegacyIfStopped()
            if (err == ABORTED_BY_NEWER_OP) return@execute
            main.post {
                if (!VpnLifecycleGuard.canCommitStart(seq, runSeq, revoked)) return@post
                if (err == null) {
                    setState(State.RUNNING)
                    registerNetworkCallbackOrLog()
                    main.removeCallbacks(trafficTick)
                    main.post(trafficTick)
                } else {
                    Log.e(TAG, "start failed: $err")
                    stop(err)
                }
            }
        }
    }

    @Volatile private var coreRunning = false

    /** Runs on [worker]. Returns null on success, [ABORTED_BY_NEWER_OP] if superseded/revoked, or an error message. */
    private fun startCore(o: Options, seq: Int): String? {
        val mode = o.mode
        val apps = o.apps
        val config = CoreProtocol.configFile(this)
        if (!config.exists()) return "config file is missing"
        if (mode == AppMode.ALLOW && apps.none { it != packageName }) {
            // An empty allow-list must not silently turn into "route every app".
            return "allow-list is empty"
        }

        // Snapshot the real underlying non-VPN network (DNS + NAT64 prefix) BEFORE
        // establishing the VPN interface so `cm.activeNetwork` cannot return our own TUN.
        val cm = getSystemService(ConnectivityManager::class.java)
        val underlying = findUnderlyingNetwork(cm)
        val initialDns = collectSystemDns(cm, underlying)
        val nat64Prefix = collectNat64Prefix(cm, underlying)

        val builder = Builder()
        val builderErr = configureVpnBuilder(builder, o, nat64Prefix)
        if (builderErr != null) return builderErr

        if (!VpnLifecycleGuard.canCommitStart(seq, runSeq, revoked)) return ABORTED_BY_NEWER_OP
        // Atomic with V3's claim: the loser never reaches establish().
        if (!ownership.claimLegacy()) return "V3 VPN session is active; stop it first"
        val pfd: ParcelFileDescriptor = builder.establish()
            ?: return "VPN permission was revoked or another VPN is always-on"
        if (!VpnLifecycleGuard.canCommitStart(seq, runSeq, revoked)) {
            // Revoked or superseded right as establish() returned: release the TUN PFD immediately.
            vpnInterfaceState = if (runCatching { pfd.close() }.isSuccess) {
                ResourceStopState.STOPPED
            } else {
                ResourceStopState.UNKNOWN
            }
            return ABORTED_BY_NEWER_OP
        }
        val fd = pfd.detachFd() // Go owns it from here on
        vpnInterfaceState = ResourceStopState.RUNNING

        secret = randomSecret()
        activeSecret = secret
        val sock = CoreProtocol.controllerSocket(this)
        sock.delete()
        pushSystemDns(initialDns, force = true)
        val err = NativeCore.nativeStart(
            CoreProtocol.homeDir(this).absolutePath,
            config.absolutePath,
            fd,
            sock.absolutePath,
            secret,
            xrayBinary(),
        )
        if (err != null) {
            // Start failed before mihomo took the fd: close it ourselves.
            vpnInterfaceState = if (runCatching { ParcelFileDescriptor.adoptFd(fd).close() }.isSuccess) {
                ResourceStopState.STOPPED
            } else {
                ResourceStopState.UNKNOWN
            }
            coreResourceState = ResourceStopState.STOPPED
            return err
        }
        coreRunning = true
        coreResourceState = ResourceStopState.RUNNING
        if (!VpnLifecycleGuard.canCommitStart(seq, runSeq, revoked)) {
            // Revoked or superseded while nativeStart ran: stop core & TUN immediately on worker.
            stopCoreOnWorker()
            return ABORTED_BY_NEWER_OP
        }
        coreRun = seq
        ownership.legacyRunning()
        return null
    }

    /**
     * Shared TUN builder configuration used by both the legacy path and V3.
     * Always keeps this app's own UID outside the VPN to prevent outbound loops.
     */
    private fun configureVpnBuilder(
        builder: Builder,
        o: Options,
        nat64Prefix: Pair<java.net.InetAddress, Int>?,
    ): String? {
        builder
            .setSession("MimoX")
            .setMtu(o.mtu)
            .addAddress(TUN_V4, 30)
            .addDnsServer(TUN_DNS)
        if (o.ipv6) {
            builder.addAddress(TUN_V6, 126)
        }
        if (o.bypassLan) {
            // Private, link-local and multicast ranges stay on the real
            // network (printers, NAS, casting); everything else, the fake-ip
            // range included, goes into the TUN. IPv6: global unicast + NAT64.
            PUBLIC_V4.forEach { r -> r.split('/').let { builder.addRoute(it[0], it[1].toInt()) } }
            builder.addRoute("172.19.0.0", 30) // the TUN's own subnet (DNS)
            if (o.ipv6) {
                builder.addRoute("2000::", 3)
                builder.addRoute("fdfe:dcba:9876::", 126)
                // RFC 6052 Well-Known NAT64 Prefix (IPv6-only cellular networks).
                builder.addRoute("64:ff9b::", 96)
                // Also include any carrier-specific NAT64 prefix reported by Android 11+.
                if (nat64Prefix != null) {
                    runCatching { builder.addRoute(nat64Prefix.first, nat64Prefix.second) }
                }
            }
        } else {
            builder.addRoute("0.0.0.0", 0)
            // Only advertise IPv6 routes when IPv6 is enabled; otherwise apps
            // see an IPv4-only VPN (matching official WireGuard) and never stall
            // waiting for IPv6 timeouts on IPv4-only nodes.
            if (o.ipv6) {
                builder.addRoute("::", 0)
            }
        }
        // Apps may bind their sockets to the real network themselves
        // (VpnService.Builder.allowBypass), as in v2rayNG / NekoBox.
        if (o.allowBypass) builder.allowBypass()
        // Apps that read the system HTTP proxy use the core's port directly.
        if (o.httpPort in 1..65535 && Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) {
            builder.setHttpProxy(ProxyInfo.buildDirectProxy("127.0.0.1", o.httpPort))
        }
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) builder.setMetered(false)
        // An allow list whose apps are all gone would leave the builder with
        // none, and a VPN without allowed apps takes every app (review
        // 0.7.5 #4): refuse instead.
        if (applyAppMode(builder, o.mode, o.apps) == 0 && o.mode == AppMode.ALLOW) {
            return "none of the apps in the allow list is installed any more: choose the apps again"
        }
        return null
    }

    /** SPEC §6.4: libxray.so is an executable, extracted with the other native libraries. */
    private fun xrayBinary(): String {
        val f = java.io.File(applicationInfo.nativeLibraryDir, "libxray.so")
        return if (f.canExecute()) f.absolutePath else ""
    }

    /** V3-D2b: preflight-validates standalone `xray.json` using `libxray.so run -test -c`. */
    private fun validateV3XrayProcess(xrayBin: String, xrayConfigPath: String): String? {
        val proc = try {
            ProcessBuilder(xrayBin, "run", "-test", "-c", xrayConfigPath)
                .redirectErrorStream(true)
                .start()
        } catch (e: Exception) {
            return e.message ?: e.toString()
        }
        val output = StringBuilder()
        val reader = Thread {
            runCatching {
                proc.inputStream.bufferedReader().use { r ->
                    val buf = CharArray(1024)
                    while (true) {
                        val n = r.read(buf)
                        if (n <= 0) break
                        synchronized(output) {
                            if (output.length < 4096) {
                                output.append(buf, 0, minOf(n, 4096 - output.length))
                            }
                        }
                    }
                }
            }
        }.apply { isDaemon = true; start() }
        val finished = proc.waitFor(10, TimeUnit.SECONDS)
        if (!finished) {
            proc.destroyForcibly()
            return "xray config validation timed out"
        }
        runCatching { reader.join(1000) }
        if (proc.exitValue() == 0) return null
        val detail = synchronized(output) { output.toString().trim() }
        return if (detail.isNotEmpty()) detail else "xray -test exited with code ${proc.exitValue()}"
    }

    /**
     * V3-D2b: launches standalone `libxray.so run -c <xray.json>` inside `:core`.
     * Because `:core` UID is excluded via `addDisallowedApplication(packageName)`,
     * Xray's outbound sockets bypass the TUN automatically without looping.
     */
    private fun startV3XrayProcess(xrayBin: String, xrayConfigPath: String): String? {
        stopV3XrayProcess()
        val proc = try {
            ProcessBuilder(xrayBin, "run", "-c", xrayConfigPath)
                .redirectErrorStream(true)
                .start()
        } catch (e: Exception) {
            return e.message ?: e.toString()
        }
        val tail = StringBuilder()
        Thread {
            runCatching {
                proc.inputStream.bufferedReader().use { r ->
                    val buf = CharArray(1024)
                    while (true) {
                        val n = r.read(buf)
                        if (n <= 0) break
                        synchronized(tail) {
                            tail.append(buf, 0, n)
                            if (tail.length > 2048) {
                                tail.delete(0, tail.length - 2048)
                            }
                        }
                    }
                }
            }
        }.apply { isDaemon = true; start() }

        // Short window check so an immediate config/bind failure surfaces right away.
        if (proc.waitFor(150, TimeUnit.MILLISECONDS)) {
            val detail = synchronized(tail) { tail.toString().trim() }
            return if (detail.isNotEmpty()) detail else "xray exited immediately with code ${proc.exitValue()}"
        }
        synchronized(v3XrayLock) {
            v3XrayProcess = proc
        }
        return null
    }

    /** Idempotently terminates the V3 Xray sidecar process. */
    private fun stopV3XrayProcess() {
        val proc = synchronized(v3XrayLock) {
            val current = v3XrayProcess
            v3XrayProcess = null
            current
        } ?: return
        runCatching { proc.destroy() }
        val exited = runCatching { proc.waitFor(2, TimeUnit.SECONDS) }.getOrDefault(false)
        if (!exited) {
            runCatching { proc.destroyForcibly() }
            runCatching { proc.waitFor(1, TimeUnit.SECONDS) }
        }
    }

    /**
     * SPEC §6.1: addAllowedApplication and addDisallowedApplication cannot be
     * mixed on one Builder. In every mode our own uid (core + Xray) ends up
     * outside the VPN, so outbound sockets never loop back into the TUN.
     */
    /** Returns how many allowed apps were actually added (installed ones). */
    private fun applyAppMode(builder: Builder, mode: AppMode, apps: List<String>): Int {
        val routing = AppRouting.of(mode, apps, packageName)
        routing.disallowed.forEach { pkg ->
            if (pkg == packageName) builder.addDisallowedApplication(pkg) else addSafely { builder.addDisallowedApplication(pkg) }
        }
        return routing.allowed.count { addSafely { builder.addAllowedApplication(it) } }
    }

    /** True when the app was added; false when it is no longer installed. */
    private inline fun addSafely(block: () -> Unit): Boolean = try {
        block()
        true
    } catch (e: PackageManager.NameNotFoundException) {
        false // uninstalled since the list was saved; skipped
    }

    private fun stop(error: String?, isRevoke: Boolean = false) {
        if (!VpnLifecycleGuard.shouldAcceptStop(state, error, isRevoke)) return
        val seq = ++runSeq
        cardNode = null
        activeNode = null
        activeSecret = ""
        notifiedRunning = false
        setState(State.STOPPING)
        main.removeCallbacks(trafficTick)
        unregisterNetworkCallbackOrLog()
        worker.execute {
            stopCoreOnWorker()
            main.post {
                if (seq != runSeq) return@post
                if (cardMode != CoreProtocol.CARD_MODE_PLAIN) {
                    // Both native control card and media card stay visible with
                    // a 1-tap Connect action until the user taps 隐藏, while the
                    // foreground service itself stops cleanly (STOP_FOREGROUND_DETACH).
                    if (cardMode != CoreProtocol.CARD_MODE_MEDIA) session?.isActive = false
                    showingNotification = true
                    ensureChannels()
                    runCatching {
                        getSystemService(NotificationManager::class.java).notify(NOTIFICATION_ID, buildIdleNotification(error))
                    }
                    leaveForeground(STOP_FOREGROUND_DETACH)
                } else {
                    // The plain notification goes with the connection.
                    showingNotification = false
                    session?.isActive = false
                    leaveForeground(STOP_FOREGROUND_REMOVE)
                    stopSelf()
                }
                lastError = error
                setState(if (error == null) State.IDLE else State.ERROR)
            }
        }
    }

    /** SPEC F-RUN-10: the user revoked the VPN or another VPN took over. */
    override fun onRevoke() {
        // R6: an existing V3 host revokes its gate right here on the Binder
        // thread, even while idle, so no in-flight V3 start can revive the
        // VPN; if V3 is in use, resources are released and Go is told on
        // v3Worker.
        val v3Host = v3HostInstance
        val v3InUse = routeV3Revoke(v3Host, v3ControlPlaneStarted) { epoch ->
            v3Worker.execute {
                runCatching { v3Host?.stop() }
                if (v3ControlPlaneStarted) {
                    val res = V3ControlPlaneBridge.notifyVpnRevoked(epoch)
                    if (res !is V3BridgeResult.Ok) {
                        Log.w(TAG, "V3 notifyVpnRevoked: $res")
                    }
                }
            }
        }
        if (v3InUse && !coreRunning && (state == State.IDLE || state == State.ERROR)) {
            return
        }
        // onRevoke() arrives on a Binder thread: mark revoked immediately so
        // in-flight worker tasks (start/reload) fail before committing, then
        // serialize generation, session state, and client updates on [main].
        revoked = true
        runOnMain {
            revoked = true
            stop("VPN was revoked by the system or another VPN app", isRevoke = true)
        }
    }

    override fun onDestroy() {
        // Fence first, here and without blocking: a V3 start in flight on a Go
        // thread can no longer turn the core, the foreground service, the
        // network callback or a media session on, and no later start is
        // admitted. Then, atomically with any session or foreground being
        // made, release what the card holds, and cut the card's reads.
        val v3Host = v3HostInstance
        v3Host?.markDestroyed()
        fence.destroy {
            session?.release()
            session = null
        }
        cardPoller.close()
        ++runSeq
        showingNotification = false
        activeSecret = ""
        activeNode = null
        clients.clear()
        main.removeCallbacksAndMessages(null)
        unregisterNetworkCallbackOrLog()
        // Releasing blocks and must never run on the main thread (ANR). It
        // queues on v3Worker behind any V3 task in flight; shutdown() below
        // lets it run to the end. destroy() waits for a start in flight to
        // return before the bridge stops, so the bridge never waits on a Go
        // call that is itself waiting on the host.
        v3Release = v3Worker.submit {
            v3Host?.let { host ->
                runCatching { host.destroy() }.onFailure { Log.w(TAG, "V3 host release on destroy: $it") }
            }
            if (v3ControlPlaneStarted) {
                v3ControlPlaneStarted = false
                val res = runCatching { V3ControlPlaneBridge.stop() }.getOrNull()
                if (res != null && res !is V3BridgeResult.Ok) {
                    Log.w(TAG, "V3 control plane stop on destroy: $res")
                }
            }
            runCatching { stopV3XrayProcess() }
        }
        if (foregroundServiceState == ResourceStopState.RUNNING) {
            leaveForeground(STOP_FOREGROUND_REMOVE)
        }
        worker.execute {
            if (coreRunning) stopCoreOnWorker()
            // Only a legacy TUN and core known closed give the VPN back.
            releaseLegacyIfStopped()
        }
        v3ApiWorker.shutdownNow()
        v3Worker.shutdown()
        worker.shutdown()
        super.onDestroy()
    }

    // --- network changes (SPEC F-RUN-9) ---

    private fun isUnderlyingNetwork(cm: ConnectivityManager, network: Network?): Boolean {
        if (network == null) return false
        val caps = runCatching { cm.getNetworkCapabilities(network) }.getOrNull() ?: return false
        return !caps.hasTransport(NetworkCapabilities.TRANSPORT_VPN) &&
            caps.hasCapability(NetworkCapabilities.NET_CAPABILITY_INTERNET)
    }

    @Suppress("DEPRECATION")
    private fun findUnderlyingNetwork(cm: ConnectivityManager): Network? {
        val active = runCatching { cm.activeNetwork }.getOrNull()
        if (isUnderlyingNetwork(cm, active) && collectSystemDns(cm, active).isNotEmpty()) {
            return active
        }
        var fallback: Network? = if (isUnderlyingNetwork(cm, active)) active else null
        val all = runCatching { cm.allNetworks }.getOrNull() ?: emptyArray()
        for (n in all) {
            if (!isUnderlyingNetwork(cm, n)) continue
            if (collectSystemDns(cm, n).isNotEmpty()) return n
            if (fallback == null) fallback = n
        }
        return fallback
    }

    private fun collectSystemDns(cm: ConnectivityManager, network: Network?): String {
        val lp = network?.let { runCatching { cm.getLinkProperties(it) }.getOrNull() } ?: return ""
        return formatLinkDns(lp)
    }

    private fun collectNat64Prefix(cm: ConnectivityManager, network: Network?): Pair<java.net.InetAddress, Int>? {
        if (Build.VERSION.SDK_INT < Build.VERSION_CODES.R) return null
        val lp = network?.let { runCatching { cm.getLinkProperties(it) }.getOrNull() } ?: return null
        val p = lp.nat64Prefix ?: return null
        return p.address to p.prefixLength
    }

    private fun formatLinkDns(lp: LinkProperties): String =
        lp.dnsServers
            .mapNotNull { it.hostAddress?.trim() }
            .filter { it.isNotEmpty() && it != TUN_DNS }
            .distinct()
            .joinToString(",")

    /** Must run on [worker]. */
    private fun pushSystemDns(servers: String, force: Boolean = false) {
        if (!force && servers == lastSystemDns) return
        lastSystemDns = servers
        runCatching { NativeCore.nativeUpdateSystemDns(servers) }
    }

    private fun isAnyCoreRunning(): Boolean =
        coreRunning || (v3HostInstance?.isCoreRunning() == true)

    /** Throws when the system refuses the callback; nothing is registered then. */
    private fun registerNetworkCallback() {
        networkCallback.register {
            val cm = getSystemService(ConnectivityManager::class.java)
            activeNetwork = findUnderlyingNetwork(cm)
            val cb = object : ConnectivityManager.NetworkCallback() {
                override fun onAvailable(network: Network) {
                    if (!isUnderlyingNetwork(cm, network)) return
                    update(network)
                }

                override fun onCapabilitiesChanged(network: Network, caps: NetworkCapabilities) {
                    if (caps.hasTransport(NetworkCapabilities.TRANSPORT_VPN)) return
                    if (network != activeNetwork) update(network)
                }

                override fun onLinkPropertiesChanged(network: Network, linkProperties: LinkProperties) {
                    if (!isUnderlyingNetwork(cm, network)) return
                    if (activeNetwork == null || network == activeNetwork) {
                        activeNetwork = network
                        val dns = formatLinkDns(linkProperties)
                        if (dns.isNotEmpty()) {
                            worker.execute { pushSystemDns(dns) }
                        }
                    }
                }

                override fun onLost(network: Network) {
                    if (network == activeNetwork) {
                        val next = findUnderlyingNetwork(cm)?.takeIf { it != network }
                        activeNetwork = next
                        setUnderlyingNetworks(next?.let { arrayOf(it) })
                        val nextDns = collectSystemDns(cm, next)
                        worker.execute {
                            pushSystemDns(nextDns)
                            if (isAnyCoreRunning()) runCatching { NativeCore.nativeCloseConnections() }
                        }
                    }
                }

                private fun update(network: Network) {
                    val switched = activeNetwork != null && activeNetwork != network
                    activeNetwork = network
                    setUnderlyingNetworks(arrayOf(network))
                    val dns = collectSystemDns(cm, network)
                    // SPEC F-RUN-9 / §6.1: sync underlying DNS and close stale connections when switching networks.
                    worker.execute {
                        if (dns.isNotEmpty()) pushSystemDns(dns)
                        if (switched && isAnyCoreRunning()) runCatching { NativeCore.nativeCloseConnections() }
                    }
                }
            }
            // Our uid is excluded from our own VPN in every AppMode, so the default
            // network seen here is the real underlying network (Wi-Fi / cellular).
            cb
        }
    }

    /** Throws when the system refuses; the callback stays registered for a retry. */
    private fun unregisterNetworkCallback() {
        networkCallback.unregister()
        activeNetwork = null
    }

    /** The legacy session follows the network on a best-effort basis. */
    private fun registerNetworkCallbackOrLog() {
        runCatching { registerNetworkCallback() }.onFailure { Log.w(TAG, "network callback: $it") }
    }

    private fun unregisterNetworkCallbackOrLog() {
        runCatching { unregisterNetworkCallback() }.onFailure { Log.w(TAG, "network callback unregister: $it") }
    }

    // --- state fan-out ---

    private fun setState(s: State) {
        state = s
        current = s
        // Both quick settings tiles reflect the new state.
        refreshTiles(this)
        if (s == State.IDLE || s == State.STARTING || s == State.RUNNING) lastError = null
        // One frame for every client: the same facts, read once.
        val frame = stateFrame()
        clients.toList().forEach { pushState(it, frame) }
    }

    /**
     * The state frame now. [coreRun] is written on [worker]: it is read once
     * here, and the frame's core_run and auth both come from that read
     * ([SessionFrame.of]).
     */
    private fun stateFrame(): Bundle {
        val f = SessionFrame.of(instanceId, runSeq, coreRun, revoked)
        val rb = StopReadback(vpnInterfaceState, foregroundServiceState, coreResourceState)
        return Bundle().apply {
            putString(CoreProtocol.KEY_STATE, state.name)
            putString(CoreProtocol.KEY_ERROR, lastError)
            putString(CoreProtocol.KEY_SECRET, secret)
            putString(CoreProtocol.KEY_INSTANCE, f.instance)
            putInt(CoreProtocol.KEY_GENERATION, f.generation)
            putInt(CoreProtocol.KEY_CORE_RUN, f.coreRun)
            f.auth?.let { putString(CoreProtocol.KEY_AUTH, it) }
            putString(CoreProtocol.KEY_VPN_STATE, rb.vpnInterface.wire)
            putString(CoreProtocol.KEY_FG_STATE, rb.foregroundService.wire)
            putString(CoreProtocol.KEY_CORE_STATE, rb.core.wire)
        }
    }

    private fun pushState(client: Messenger, frame: Bundle) {
        try {
            client.send(Message.obtain(null, CoreProtocol.MSG_STATE).apply { this.data = Bundle(frame) })
        } catch (e: RemoteException) {
            clients -= client
        }
    }

    // --- foreground notification ---

    private fun ensureChannels() = ensureNotificationChannels(this)

    private fun enterForeground() {
        ensureChannels()
        if (cardMode != CoreProtocol.CARD_MODE_MEDIA) {
            session?.isActive = false
        }
        showingNotification = true
        val n = buildNotification(getString(R.string.core_connecting))
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.UPSIDE_DOWN_CAKE) {
            startForeground(NOTIFICATION_ID, n, ServiceInfo.FOREGROUND_SERVICE_TYPE_SPECIAL_USE)
        } else {
            startForeground(NOTIFICATION_ID, n)
        }
        foregroundServiceState = ResourceStopState.RUNNING
    }

    /**
     * Foreground notification of a V3 session, in the chosen card style;
     * [busy] while a connect from a tile, the card or boot is under way.
     * Safe to invoke from Go JNI threads.
     */
    private fun enterV3Foreground(busy: Boolean = false) {
        check(!fence.destroyed) { DESTROYED }
        ensureChannels()
        val n = buildV3Notification(busy, rates = null)
        // Atomic with onDestroy: entered before it (and left by it), or refused.
        fence.ifAlive {
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.UPSIDE_DOWN_CAKE) {
                startForeground(NOTIFICATION_ID, n, ServiceInfo.FOREGROUND_SERVICE_TYPE_SPECIAL_USE)
            } else {
                startForeground(NOTIFICATION_ID, n)
            }
            foregroundServiceState = ResourceStopState.RUNNING
        } ?: throw IllegalStateException(DESTROYED)
        if (!busy) {
            main.post {
                showingNotification = true
                v3Ticks = 0
                main.removeCallbacks(v3CardTick)
                main.post(v3CardTick)
            }
        }
    }

    private fun leaveForeground(flags: Int) {
        foregroundServiceState = if (runCatching { stopForeground(flags) }.isSuccess) {
            ResourceStopState.STOPPED
        } else {
            ResourceStopState.UNKNOWN
        }
    }

    private fun updateNotification(up: Long, down: Long) {
        if (state != State.RUNNING) return
        lastUp = up
        lastDown = down
        val rates = "↑ ${formatRate(up)}   ↓ ${formatRate(down)}"
        showingNotification = true
        getSystemService(NotificationManager::class.java).notify(NOTIFICATION_ID, buildNotification(rates))
    }

    private fun openApp(): PendingIntent = PendingIntent.getActivity(
        this, 0, Intent(this, MainActivity::class.java),
        PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT,
    )

    // --- notification control cards (native / media / plain) ---

    private val cardMode get() = CoreProtocol.readCardMode(this)

    @Volatile private var session: MediaSession? = null

    /** [onDestroy] against the media session, the V3 foreground and the card. */
    private val fence = DestroyFence()

    /**
     * The media card's session; the V3 card may build it on a Go thread.
     * Null once destroying, so none outlives the service.
     */
    private fun session(): MediaSession? = fence.ifAlive { sessionLocked() }

    private fun sessionLocked(): MediaSession = (session ?: MediaSession(this, "MimoX").also { s ->
        // The card's controls: connect V3, disconnect, the previous / next node.
        s.setCallback(object : MediaSession.Callback() {
            override fun onPlay() = connectV3()
            override fun onPause() = requestStop()
            override fun onStop() = requestStop()
            override fun onSkipToNext() = if (v3Running()) stepV3Node(1) else stepNode(1)
            override fun onSkipToPrevious() = if (v3Running()) stepV3Node(-1) else stepNode(-1)
        }, main)
        session = s
    }).also { it.isActive = true }

    private fun stepNode(delta: Int) {
        if (state != State.RUNNING || revoked) return
        val seq = runSeq
        worker.execute {
            val n = CardNodes.step(this, secret, delta)
            if (n != null) {
                cardNode = n
                activeNode = n
            }
            main.post {
                if (seq == runSeq && !revoked && state == State.RUNNING) {
                    notifiedRunning = true
                    updateNotification(lastUp, lastDown)
                    refreshTiles(this)
                }
            }
        }
    }

    // --- V3 entries of the tiles, the card and boot (V3-R2) ---

    /** A V3 connect from a tile, the card or boot is under way. Main thread. */
    private var v3Connecting = false
    /** The last V3 rates line of the card, kept between ticks. */
    @Volatile private var v3Rates: String? = null
    /** The V3 primary group has nodes to step through (the card's ⏮ ⏭). */
    @Volatile private var v3CardNodes = false
    private var v3Ticks = 0
    /** The user's commands (connect, node steps): never queued behind the card's reads. */
    private val v3ApiWorker = Executors.newSingleThreadExecutor()

    /** The card's periodic reads: one round at a time, cut on destroy. */
    private val cardPoller by lazy {
        val transport = V3LocalSocketTransport(V3ControlPlaneBridge.socket(filesDir).absolutePath)
        V3CardPoller(Executors.newSingleThreadExecutor(), { main.post(it) }, transport, transport::close)
    }

    /** Queues [block] for [v3ApiWorker]; false once the service is going away. */
    private fun onV3Api(block: () -> Unit): Boolean = runCatching { v3ApiWorker.execute(block) }.isSuccess

    private fun v3Api() = V3SessionApi(V3LocalSocketTransport(V3ControlPlaneBridge.socket(filesDir).absolutePath))

    private fun v3Running(): Boolean = !isAnyLegacyActive() && v3HostInstance?.isCoreRunning() == true

    private fun isAnyLegacyActive(): Boolean = coreRunning || (state != State.IDLE && state != State.ERROR)

    /** Neither the legacy path nor V3 holds anything: the service may go. */
    private fun idleEverywhere(): Boolean = VpnLifecycleGuard.idleEverywhere(
        legacyActive = isAnyLegacyActive(),
        legacyCore = coreResourceState,
        legacyVpnInterface = vpnInterfaceState,
        owner = ownership.owner,
        v3Active = v3HostInstance?.isActive() == true,
        v3Connecting = v3Connecting,
    )

    /** The card's, the tile's and the notification's Disconnect. */
    private fun requestStop() {
        val v3Host = v3HostInstance
        if (!isAnyLegacyActive() && v3Host?.isActive() == true) {
            v3Worker.execute {
                routeV3ActionStop(
                    requestControlPlaneStop = {
                        if (v3ControlPlaneStarted) {
                            V3ControlPlaneBridge.requestStop()
                        } else {
                            V3BridgeResult.Unavailable("V3 control plane not started")
                        }
                    },
                    fallbackLocalStop = { v3Host.stop() },
                )
            }
        } else {
            stop(null)
        }
    }

    /**
     * Connects V3 without the UI (tile, card, boot): the control plane
     * starts the profile the last V3 session ran, through the same `start`
     * command the UI submits. Without VPN consent or a profile, MimoX opens
     * to connect from the foreground instead. Main thread.
     */
    private fun connectV3() {
        if (isAnyLegacyActive()) return
        val active = v3HostInstance?.isActive() == true
        // Often started with startForegroundService: in the foreground at
        // once, whatever follows, or the system ends the app.
        val inForeground = runCatching { enterV3Foreground(busy = !active) }.isSuccess
        if (active || v3Connecting) return
        val profile = V3AndroidFiles.lastProfile(filesDir)
        if (!inForeground || VpnService.prepare(this) != null || profile == null) {
            if (inForeground) {
                leaveForeground(STOP_FOREGROUND_REMOVE)
                getSystemService(NotificationManager::class.java).cancel(NOTIFICATION_ID)
                showingNotification = false
            }
            openAppToConnect(inForeground && profile != null)
            if (idleEverywhere()) stopSelf()
            return
        }
        v3Connecting = true
        current = State.STARTING
        refreshTiles(this)
        // Consent is held: the grant takes its epoch now, in event order with onRevoke.
        val epoch = getOrCreateV3Host().onGranted()
        v3Worker.execute {
            val err = ensureV3ControlPlaneOnWorker() ?: notifyV3VpnGrantedOnWorker(epoch)
            if (err != null) {
                main.post { finishV3Connect(err) }
                return@execute
            }
            val queued = onV3Api {
                val failure = runCatching { v3Api().start(profile.id, profile.epoch) }.exceptionOrNull()
                main.post { finishV3Connect(failure?.let { it.message ?: it.toString() }) }
            }
            if (!queued) main.post { finishV3Connect("the VPN service is stopping") }
        }
    }

    private fun finishV3Connect(error: String?) {
        v3Connecting = false
        if (error == null || v3HostInstance?.isActive() == true || v3HostInstance?.gate?.isDestroyed == true) return
        Log.w(TAG, "V3 connect: $error")
        current = State.IDLE
        refreshTiles(this)
        leaveForeground(STOP_FOREGROUND_REMOVE)
        if (!showV3IdleCard(error)) {
            getSystemService(NotificationManager::class.java).cancel(NOTIFICATION_ID)
        }
    }

    /** After a V3 session: the card styles keep a Connect button. Main thread; false when nothing is shown. */
    private fun showV3IdleCard(error: String?): Boolean {
        if (v3HostInstance?.gate?.isDestroyed == true || !idleEverywhere()) return false
        if (cardMode == CoreProtocol.CARD_MODE_PLAIN) {
            showingNotification = false
            return false
        }
        session?.isActive = cardMode == CoreProtocol.CARD_MODE_MEDIA
        showingNotification = true
        ensureChannels()
        return runCatching {
            getSystemService(NotificationManager::class.java).notify(NOTIFICATION_ID, buildIdleNotification(error))
        }.isSuccess
    }

    private fun openAppToConnect(askConsent: Boolean) {
        runCatching {
            startActivity(
                Intent(this, if (askConsent) TileConnectActivity::class.java else MainActivity::class.java)
                    .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_ACTIVITY_SINGLE_TOP),
            )
        }.onFailure { Log.w(TAG, "open MimoX to connect: $it") }
    }

    /** The card's ⏮ ⏭ for V3: the next node of the primary group, through `select`. */
    private fun stepV3Node(delta: Int) {
        onV3Api {
            val picked = runCatching {
                val api = v3Api()
                val group = api.primaryGroup() ?: return@runCatching null
                val target = group.step(delta) ?: return@runCatching null
                if (target != group.current) api.select(group.name, target)
                target
            }.onFailure { Log.w(TAG, "V3 node step: $it") }.getOrNull() ?: return@onV3Api
            activeNode = picked
            main.post {
                if (!fence.destroyed && v3Running()) {
                    updateV3Notification(v3Rates)
                    refreshTiles(this)
                }
            }
        }
    }

    /**
     * The V3 card, every [V3_TICK_MS]: the node every third tick and, for the
     * media and plain styles, the rates. The native card changes only when
     * the node does, so HyperOS / ColorOS / OriginOS do not rate-limit or
     * fold it.
     */
    private val v3CardTick = object : Runnable {
        override fun run() {
            if (!v3Running()) return
            val readNode = v3Ticks++ % 3 == 0
            val rates = cardMode != CoreProtocol.CARD_MODE_NATIVE
            if (readNode || rates) {
                cardPoller.poll(
                    read = { api ->
                        // A failed read keeps what the card shows.
                        V3CardRead(
                            group = if (readNode) runCatching { api.primaryGroup() } else null,
                            traffic = if (rates) runCatching { api.traffic() }.getOrNull() else null,
                        )
                    },
                    deliver = ::applyV3CardRead,
                )
            }
            main.postDelayed(this, V3_TICK_MS)
        }
    }

    private class V3CardRead(val group: Result<V3NodeGroup?>?, val traffic: Pair<Long, Long>?)

    /** On main, after [V3CardPoller] checked the service is not destroyed. */
    private fun applyV3CardRead(read: V3CardRead) {
        if (!v3Running()) return
        var changed = false
        read.group?.onSuccess { g ->
            val node = g?.current?.takeIf { it.isNotEmpty() }
            val nodes = g != null && g.options.size > 1
            changed = node != activeNode || nodes != v3CardNodes
            activeNode = node
            v3CardNodes = nodes
        }
        val line = read.traffic?.let { (up, down) -> "↑ ${formatRate(up)}   ↓ ${formatRate(down)}" }
        if (line != null) v3Rates = line
        if (changed || line != null) {
            updateV3Notification(v3Rates)
            if (changed) refreshTiles(this)
        }
    }

    private fun updateV3Notification(rates: String?) {
        fence.ifAlive {
            if (!v3Running()) return@ifAlive
            showingNotification = true
            runCatching {
                getSystemService(NotificationManager::class.java).notify(NOTIFICATION_ID, buildV3Notification(false, rates))
            }
        }
    }

    private fun buildV3Notification(busy: Boolean, rates: String?): Notification {
        val title = getString(if (busy) R.string.core_connecting else R.string.core_on_title)
        val node = activeNode
        return when (cardMode) {
            CoreProtocol.CARD_MODE_NATIVE -> buildNativeCard(
                on = !busy,
                busy = busy,
                title = title,
                text = if (busy) title else node ?: getString(R.string.core_native_connected_text),
                connect = null,
                nodes = !busy && v3CardNodes,
            )
            CoreProtocol.CARD_MODE_MEDIA -> buildMedia(
                on = !busy,
                busy = busy,
                title = title,
                text = if (busy) title else listOfNotNull(node, rates).joinToString(" · ")
                    .ifEmpty { getString(R.string.core_native_connected_text) },
                connect = null,
                nodes = !busy && v3CardNodes,
            )
            else -> buildPlain(if (busy) title else rates ?: getString(R.string.core_native_connected_text))
        }
    }

    private var art: android.graphics.Bitmap? = null

    private fun art(): android.graphics.Bitmap = art ?: run {
        val d = getDrawable(R.mipmap.ic_launcher)!!
        val size = 192
        val b = android.graphics.Bitmap.createBitmap(size, size, android.graphics.Bitmap.Config.ARGB_8888)
        d.setBounds(0, 0, size, size)
        d.draw(android.graphics.Canvas(b))
        art = b
        b
    }

    private fun svcIntent(req: Int, action: String) = PendingIntent.getService(
        this, req, Intent(this, CoreVpnService::class.java).setAction(action), PendingIntent.FLAG_IMMUTABLE,
    )

    /**
     * Cross-OEM native control card: standard Android notification with action
     * buttons, no MediaSession hijacking, and no 1s speed-update spam.
     */
    private fun buildNativeCard(
        on: Boolean,
        busy: Boolean,
        title: String,
        text: String,
        connect: PendingIntent?,
        nodes: Boolean = on && CardNodes.file(this).exists(),
    ): Notification {
        session?.isActive = false
        val b = Notification.Builder(this, CoreProtocol.CHANNEL_CARD)
            .setSmallIcon(R.drawable.ic_tile)
            .setLargeIcon(art())
            .setContentTitle(title)
            .setContentText(text)
            .setContentIntent(openApp())
            .setOngoing(true)
            .setOnlyAlertOnce(true)
            .setWhen(System.currentTimeMillis())
            .setShowWhen(false)
            .setSortKey("0000_mimox")
            .setVisibility(Notification.VISIBILITY_PUBLIC)
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.S) {
            b.setForegroundServiceBehavior(Notification.FOREGROUND_SERVICE_IMMEDIATE)
        }
        fun add(icon: Int, label: Int, pi: PendingIntent) {
            b.addAction(
                Notification.Action.Builder(
                    android.graphics.drawable.Icon.createWithResource(this, icon),
                    getString(label),
                    pi,
                ).build(),
            )
        }
        if (nodes) add(R.drawable.ic_prev, R.string.core_prev_short, svcIntent(5, CoreProtocol.ACTION_NODE_PREV))
        if (on) {
            add(R.drawable.ic_pause, R.string.core_disconnect, svcIntent(1, CoreProtocol.ACTION_STOP))
        } else if (connect != null) {
            add(R.drawable.ic_play, R.string.core_connect, connect)
        }
        if (nodes) add(R.drawable.ic_next, R.string.core_next_short, svcIntent(6, CoreProtocol.ACTION_NODE_NEXT))
        if (!on && !busy) add(R.drawable.ic_close, R.string.core_hide, svcIntent(4, CoreProtocol.ACTION_HIDE_CARD))
        return b.build()
    }

    /**
     * on: connected (⏮ ⏸ ⏭: previous node, disconnect, next node);
     * off: ▶ connects, and 隐藏 takes the card away.
     */
    private fun buildMedia(
        on: Boolean,
        busy: Boolean,
        title: String,
        text: String,
        connect: PendingIntent?,
        nodes: Boolean = on && CardNodes.file(this).exists(),
    ): Notification {
        val s = session() ?: throw IllegalStateException(DESTROYED)
        s.setMetadata(
            MediaMetadata.Builder()
                .putString(MediaMetadata.METADATA_KEY_TITLE, title)
                .putString(MediaMetadata.METADATA_KEY_ARTIST, text)
                .putBitmap(MediaMetadata.METADATA_KEY_ALBUM_ART, art())
                .build(),
        )
        var actions = PlaybackState.ACTION_PLAY or PlaybackState.ACTION_PAUSE or PlaybackState.ACTION_PLAY_PAUSE
        if (nodes) actions = actions or PlaybackState.ACTION_SKIP_TO_NEXT or PlaybackState.ACTION_SKIP_TO_PREVIOUS
        val st = when {
            busy -> PlaybackState.STATE_BUFFERING
            on -> PlaybackState.STATE_PLAYING
            else -> PlaybackState.STATE_PAUSED
        }
        s.setPlaybackState(
            PlaybackState.Builder().setActions(actions).setState(st, PlaybackState.PLAYBACK_POSITION_UNKNOWN, if (on) 1f else 0f).build(),
        )
        val b = Notification.Builder(this, CoreProtocol.CHANNEL_CARD)
            .setSmallIcon(R.drawable.ic_tile)
            .setLargeIcon(art())
            .setContentTitle(title)
            .setContentText(text)
            .setContentIntent(openApp())
            .setOngoing(true)
            .setOnlyAlertOnce(true)
            .setShowWhen(false)
            .setVisibility(Notification.VISIBILITY_PUBLIC)
        val compact = mutableListOf<Int>()
        var i = 0
        fun add(icon: Int, label: Int, pi: PendingIntent, inCompact: Boolean = true) {
            b.addAction(
                Notification.Action.Builder(android.graphics.drawable.Icon.createWithResource(this, icon), getString(label), pi).build(),
            )
            if (inCompact) compact += i
            i++
        }
        if (nodes) add(R.drawable.ic_prev, R.string.core_prev, svcIntent(5, CoreProtocol.ACTION_NODE_PREV))
        if (on) {
            add(R.drawable.ic_pause, R.string.core_disconnect, svcIntent(1, CoreProtocol.ACTION_STOP))
        } else if (connect != null) {
            add(R.drawable.ic_play, R.string.core_connect, connect)
        }
        if (nodes) add(R.drawable.ic_next, R.string.core_next, svcIntent(6, CoreProtocol.ACTION_NODE_NEXT))
        if (!on && !busy) add(R.drawable.ic_close, R.string.core_hide, svcIntent(4, CoreProtocol.ACTION_HIDE_CARD), inCompact = false)
        b.setStyle(Notification.MediaStyle().setMediaSession(s.sessionToken).setShowActionsInCompactView(*compact.take(3).toIntArray()))
        return b.build()
    }

    private fun buildNotification(text: String): Notification {
        val mode = cardMode
        val busy = state == State.STARTING || text == getString(R.string.core_connecting)
        if (mode == CoreProtocol.CARD_MODE_NATIVE) {
            val title = getString(if (busy) R.string.core_connecting else R.string.core_on_title)
            val line = when {
                busy -> getString(R.string.core_connecting)
                cardNode != null -> cardNode!!
                else -> getString(R.string.core_native_connected_text)
            }
            return buildNativeCard(!busy, busy, title, line, null)
        }
        if (mode == CoreProtocol.CARD_MODE_MEDIA) {
            val line = if (busy) text else (cardNode?.let { "$it · $text" } ?: text)
            return buildMedia(!busy, busy, getString(if (busy) R.string.core_connecting else R.string.core_on_title), line, null)
        }
        return buildPlain(text)
    }

    /** The plain notification: MimoX and the speed, 断开 when expanded. */
    private fun buildPlain(text: String): Notification {
        session?.isActive = false
        return Notification.Builder(this, CoreProtocol.CHANNEL_PLAIN)
            .setSmallIcon(R.drawable.ic_tile)
            .setContentTitle("MimoX")
            .setContentText(text)
            .setContentIntent(openApp())
            .setOngoing(true)
            .setOnlyAlertOnce(true)
            .setShowWhen(false)
            .addAction(Notification.Action.Builder(null, getString(R.string.core_disconnect), svcIntent(1, CoreProtocol.ACTION_STOP)).build())
            .build()
    }

    /**
     * After a disconnect (native or media card): passive notification
     * rendering and refresh read state only and never call
     * VpnService.prepare() (which would silently take VPN consent back from
     * another active VPN app). Tapping Connect routes to the private
     * TileConnectActivity, which requests VPN consent if needed
     * and starts CoreVpnService when the user explicitly taps Connect.
     */
    private fun buildIdleNotification(error: String?): Notification {
        val connect = PendingIntent.getActivity(
            this, 3,
            Intent(this, TileConnectActivity::class.java)
                .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_ACTIVITY_SINGLE_TOP),
            PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT,
        )
        val title = getString(R.string.core_off_title)
        val text = error ?: getString(R.string.core_off_text)
        return if (cardMode == CoreProtocol.CARD_MODE_MEDIA) {
            buildMedia(false, false, title, text, connect)
        } else {
            buildNativeCard(false, false, title, text, connect)
        }
    }

    companion object {
        private const val DESTROYED = "the VPN service was destroyed"

        /** Which path builds the VPN; one per `:core` process, outliving a service instance. */
        val ownership = VpnOwnership()

        /** The V3 release of the last destroyed instance. Main thread only. */
        private var v3Release: Future<*>? = null

        /** Read by the tiles (same :core process). */
        @Volatile var current: State = State.IDLE
        @Volatile var activeSecret: String = ""
        @Volatile var activeNode: String? = null

        fun refreshTiles(ctx: android.content.Context) {
            runCatching { TileService.requestListeningState(ctx, ComponentName(ctx, CoreTileService::class.java)) }
            runCatching { TileService.requestListeningState(ctx, ComponentName(ctx, NodeTileService::class.java)) }
        }

        fun ensureNotificationChannels(ctx: android.content.Context) {
            val nm = ctx.getSystemService(NotificationManager::class.java)
            runCatching { nm.deleteNotificationChannel("core") }
            // Native / media card channel: default importance, completely silent.
            nm.createNotificationChannel(
                NotificationChannel(CoreProtocol.CHANNEL_CARD, ctx.getString(R.string.core_channel), NotificationManager.IMPORTANCE_DEFAULT).apply {
                    setSound(null, null)
                    enableVibration(false)
                    enableLights(false)
                    setShowBadge(false)
                }
            )
            // Plain speed-only channel: low importance (no sound, no pop-up).
            nm.createNotificationChannel(
                NotificationChannel(CoreProtocol.CHANNEL_PLAIN, ctx.getString(R.string.core_channel_plain), NotificationManager.IMPORTANCE_LOW).apply {
                    setShowBadge(false)
                }
            )
        }

        // 0.0.0.0/0 without the private, CGNAT, loopback, link-local and
        // multicast / reserved ranges (for "bypass LAN").
        private val PUBLIC_V4 = listOf(
            "0.0.0.0/5", "8.0.0.0/7", "11.0.0.0/8", "12.0.0.0/6", "16.0.0.0/4", "32.0.0.0/3", "64.0.0.0/3",
            "96.0.0.0/6", "100.0.0.0/10", "100.128.0.0/9", "101.0.0.0/8", "102.0.0.0/7", "104.0.0.0/5",
            "112.0.0.0/5", "120.0.0.0/6", "124.0.0.0/7", "126.0.0.0/8", "128.0.0.0/3", "160.0.0.0/5",
            "168.0.0.0/8", "169.0.0.0/9", "169.128.0.0/10", "169.192.0.0/11", "169.224.0.0/12",
            "169.240.0.0/13", "169.248.0.0/14", "169.252.0.0/15", "169.255.0.0/16", "170.0.0.0/7",
            "172.0.0.0/12", "172.32.0.0/11", "172.64.0.0/10", "172.128.0.0/9", "173.0.0.0/8", "174.0.0.0/7",
            "176.0.0.0/4", "192.0.0.0/9", "192.128.0.0/11", "192.160.0.0/13", "192.169.0.0/16",
            "192.170.0.0/15", "192.172.0.0/14", "192.176.0.0/12", "192.192.0.0/10", "193.0.0.0/8",
            "194.0.0.0/7", "196.0.0.0/6", "200.0.0.0/5", "208.0.0.0/4",
        )

        private const val TAG = "MimoXCore"
        private const val ABORTED_BY_NEWER_OP = "__ABORTED_BY_NEWER_OP__"
        private const val NOTIFICATION_ID = 1
        private const val MTU = 1500
        private const val V3_TICK_MS = 2000L
        // Must match engine.androidTunPrefix in core/engine/engine.go.
        private const val TUN_V4 = "172.19.0.1"
        private const val TUN_DNS = "172.19.0.2"
        private const val TUN_V6 = "fdfe:dcba:9876::1"

        private fun randomSecret(): String {
            val b = ByteArray(24)
            SecureRandom().nextBytes(b)
            return b.joinToString("") { "%02x".format(it) }
        }

        fun formatRate(bytesPerSec: Long): String = when {
            bytesPerSec >= 1 shl 20 -> "%.1f MB/s".format(bytesPerSec / 1048576.0)
            bytesPerSec >= 1 shl 10 -> "%.1f KB/s".format(bytesPerSec / 1024.0)
            else -> "$bytesPerSec B/s"
        }
    }
}
