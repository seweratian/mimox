package io.github.seweratian.mimox.core

import android.app.ActivityManager
import android.content.Intent
import android.content.pm.PackageManager
import android.net.ConnectivityManager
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
import android.util.Log
import io.github.seweratian.mimox.MainActivity
import io.github.seweratian.mimox.core.CoreProtocol.State
import io.github.seweratian.mimox.host.HostFiles
import io.github.seweratian.mimox.host.AndroidHost
import io.github.seweratian.mimox.host.BridgeResult
import io.github.seweratian.mimox.host.ControlPlaneBridge
import io.github.seweratian.mimox.host.EstablishedTun
import io.github.seweratian.mimox.host.VpnGrant
import io.github.seweratian.mimox.host.LocalSocketTransport
import io.github.seweratian.mimox.host.HostPlatform
import io.github.seweratian.mimox.host.RenderedConfig
import io.github.seweratian.mimox.host.SessionApi
import io.github.seweratian.mimox.host.routeActionStop
import io.github.seweratian.mimox.host.routeRevoke
import java.io.File
import java.io.IOException
import java.time.Instant
import java.util.concurrent.Executors
import java.util.concurrent.Future
import org.json.JSONObject

/**
 * Runs mihomo behind a VpnService, in the separate `:core` process so the
 * tunnel survives the UI process being killed.
 */
class CoreVpnService : VpnService() {

    private val main: Handler = Handler(Looper.getMainLooper()) { msg ->
        when (msg.what) {
            CoreProtocol.MSG_ENSURE_CONTROL_PLANE, CoreProtocol.MSG_VPN_GRANTED -> handleMessage(msg)
        }
        true
    }
    private val messenger = Messenger(main)
    // Dedicated worker for control-plane bridge calls (never blocks main).
    private val worker = Executors.newSingleThreadExecutor()
    // The release of the instance destroyed before this one was made. The
    // Go control plane is one per process, so it must stop before ours starts.
    private val previousRelease = lastRelease
    @Volatile private var controlPlaneStarted = false
    @Volatile private var hostInstance: AndroidHost? = null

    /** [onDestroy] against the media session, the foreground and the card. */
    private val fence = DestroyFence()
    private val card = SessionCard(
        this, main, fence,
        running = ::coreRunning,
        idle = ::idleEverywhere,
        connect = ::connect,
        disconnect = ::requestStop,
        step = ::stepNode,
    )
    private val xray = XrayProcess()
    private val network by lazy {
        UnderlyingNetwork(getSystemService(ConnectivityManager::class.java), ::coreRunning) { next ->
            setUnderlyingNetworks(next?.let { arrayOf(it) })
        }
    }

    private fun getOrCreateHost(): AndroidHost {
        hostInstance?.let { return it }
        return synchronized(this) {
            hostInstance ?: AndroidHost(platform, ownership).also { hostInstance = it }
        }
    }

    private val platform = object : HostPlatform {
        override fun hasVpnPermission(): Boolean =
            VpnService.prepare(this@CoreVpnService) == null

        override fun defaultXrayBinary(): String = xrayBinary()

        override fun probe(
            input: String, output: String, xray: String, port: Int, user: String, password: String,
        ) = OfflineProbe.run(xrayBinary(), xray, port, user, password) {
            check(NativeCore.nativeCall(input, output) == null)
        }

        override fun nativeSetMode(mode: String): String? = NativeCore.nativeSetMode(mode)

        override fun nativeValidate(homeDir: String, configPath: String): String? =
            NativeCore.nativeValidate(homeDir, configPath)

        override fun establishTun(configPath: String): EstablishedTun? {
            val underlying = network.snapshot()
            // The user's VPN options, read afresh for every TUN; the
            // rendered config decides IPv6 and the local port to append.
            val prefs = HostFiles.readVpnPrefs(filesDir)
            val config = runCatching { java.io.File(configPath).useLines { RenderedConfig.read(it) } }
                .getOrDefault(RenderedConfig(ipv6 = false, mixedPort = null))
            val opts = TunOptions(
                mode = prefs.perAppMode.appMode,
                apps = prefs.packages,
                ipv6 = prefs.tunIpv6(config.ipv6),
                allowBypass = prefs.allowBypass,
                bypassLan = prefs.bypassLan,
                httpPort = prefs.httpProxyPort(config.mixedPort),
            )
            val builder = Builder()
            // The host reports the reason (VpnEstablishFailed) and cleans up.
            configureTun(builder, opts, underlying.nat64Prefix, packageName, ::isInstalled)?.let { throw IllegalStateException(it) }
            val pfd = builder.establish() ?: return null
            return EstablishedTun(fd = pfd.detachFd(), initialDns = underlying.dns)
        }

        override fun prepareCoreStart(controllerSocket: String, initialDns: String) {
            runCatching { java.io.File(controllerSocket).delete() }
            network.pushDns(initialDns)
        }

        override fun nativeStart(
            homeDir: String,
            configPath: String,
            tunFd: Int,
            controllerSocket: String,
            secret: String,
        ): String? = NativeCore.nativeStart(homeDir, configPath, tunFd, controllerSocket, secret)

        override fun nativeStop() = NativeCore.nativeStop()

        override fun validateXray(xrayBin: String, xrayConfigPath: String): String? =
            xray.validate(xrayBin, xrayConfigPath)

        override fun startXray(xrayBin: String, xrayConfigPath: String): String? =
            xray.start(xrayBin, xrayConfigPath)

        override fun stopXray() = xray.stop()

        override fun isXrayAlive(): Boolean = xray.alive

        override fun closeFd(fd: Int) {
            ParcelFileDescriptor.adoptFd(fd).close()
        }

        override fun enterForeground() {
            // Keep the service started so swiping away the UI process does not tear down :core.
            runCatching {
                startService(
                    Intent(this@CoreVpnService, CoreVpnService::class.java)
                        .setAction(CoreProtocol.ACTION_START_CONTROL_PLANE),
                )
            }
            card.enterForeground()
        }

        override fun leaveForeground() = card.leaveForeground()

        override fun registerNetworkCallback() = network.watch()

        override fun unregisterNetworkCallback() = network.unwatch()

        override fun onStateChanged(running: Boolean) {
            if (!running) activeNode = null
            current = if (running) State.RUNNING else State.IDLE
            refreshControls(this@CoreVpnService)
        }
    }

    private fun isInstalled(pkg: String): Boolean = try {
        packageManager.getApplicationInfo(pkg, 0)
        true
    } catch (e: PackageManager.NameNotFoundException) {
        false
    }

    private fun handleMessage(msg: Message) {
        val what = msg.what
        val reqId = msg.data.getInt(CoreProtocol.KEY_REQ_ID)
        val replyTo = msg.replyTo
        // The grant takes its epoch now, in event order with onRevoke; the
        // worker only reports it to Go, which drops it if a revocation is newer.
        val grantEpoch = if (what == CoreProtocol.MSG_VPN_GRANTED) getOrCreateHost().onGranted() else null
        worker.execute {
            val error: String? = when (what) {
                CoreProtocol.MSG_ENSURE_CONTROL_PLANE -> ensureControlPlaneOnWorker()
                CoreProtocol.MSG_VPN_GRANTED -> notifyVpnGrantedOnWorker(grantEpoch!!)
                else -> "unknown message $what"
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
        val dir = File(ControlPlaneBridge.dataDir(filesDir), "engine")
        dir.mkdirs()
        for (name in listOf("GeoSite.dat", "geoip.metadb")) {
            val target = File(dir, name)
            if (io.github.seweratian.mimox.host.GeoDataValidator.isValid(name, target)) continue
            val temp = File.createTempFile("geo", ".tmp", dir)
            try {
                assets.open(name).use { input -> temp.outputStream().use { input.copyTo(it) } }
                if (!temp.renameTo(target)) throw IOException("Cannot install $name")
            } finally {
                temp.delete()
            }
        }
    }

    /** Leaves why the last `:core` process ended for the diagnostics (Android 11 on). */
    private fun recordLastExit() {
        if (Build.VERSION.SDK_INT < Build.VERSION_CODES.R) return
        val last = getSystemService(ActivityManager::class.java)
            .getHistoricalProcessExitReasons(packageName, 0, 0)
            .firstOrNull { it.processName.endsWith(":core") } ?: return
        val exit = JSONObject()
            .put("at", Instant.ofEpochMilli(last.timestamp).toString())
            .put("reason", last.reason)
            .put("status", last.status)
        runCatching { File(ControlPlaneBridge.dataDir(filesDir), "last-exit.json").writeText(exit.toString()) }
            .onFailure { Log.w(TAG, "last exit: $it") }
    }

    /** Must run on [worker]. Starts libmimox_controlplane.so once and returns null on success. */
    private fun ensureControlPlaneOnWorker(): String? {
        if (controlPlaneStarted) return null
        runCatching { previousRelease?.get() }
        try {
            seedGeoData()
        } catch (e: IOException) {
            return "Unable to initialize offline rule data"
        }
        recordLastExit()
        val host = getOrCreateHost()
        return when (val res = ControlPlaneBridge.start(filesDir, host, host.gate.current())) {
            is BridgeResult.Ok -> {
                controlPlaneStarted = true
                null
            }
            is BridgeResult.Failed -> res.error
            is BridgeResult.Unavailable -> res.reason
        }
    }

    /**
     * Must run on [worker]. Reports a grant whose [epoch] the gate issued
     * when the event arrived; Go refuses it if a later revocation was seen.
     */
    private fun notifyVpnGrantedOnWorker(epoch: Long): String? {
        if (!controlPlaneStarted) return null
        return when (val res = ControlPlaneBridge.notifyVpnState(VpnGrant.GRANTED, epoch)) {
            is BridgeResult.Ok -> null
            is BridgeResult.Failed -> res.error
            is BridgeResult.Unavailable -> res.reason
        }
    }

    override fun onBind(intent: Intent?): IBinder? =
        if (intent?.action == CoreProtocol.ACTION_BIND_STATE) messenger.binder else super.onBind(intent)

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        when (intent?.action) {
            CoreProtocol.ACTION_START_CONTROL_PLANE -> {
                worker.execute {
                    val err = ensureControlPlaneOnWorker()
                    if (err != null) Log.w(TAG, "control plane start: $err")
                }
            }
            CoreProtocol.ACTION_CONNECT -> connect()
            CoreProtocol.ACTION_STOP -> requestStop()
            CoreProtocol.ACTION_NODE_PREV -> stepNode(-1)
            CoreProtocol.ACTION_NODE_NEXT -> stepNode(1)
            CoreProtocol.ACTION_REFRESH_NOTIFICATION -> if (!card.refresh()) stopSelf()
            CoreProtocol.ACTION_HIDE_CARD -> if (card.hide()) stopSelf()
            // Restarted by the system with a null intent: nothing to resume yet.
            else -> if (!controlPlaneStarted) stopSelf()
        }
        return START_NOT_STICKY
    }

    /** libxray.so is an executable, extracted with the other native libraries. */
    private fun xrayBinary(): String {
        val f = java.io.File(applicationInfo.nativeLibraryDir, "libxray.so")
        return if (f.canExecute()) f.absolutePath else ""
    }

    /** The user revoked the VPN or another VPN took over. */
    override fun onRevoke() {
        // An existing host revokes its gate right here on the Binder
        // thread, even while idle, so no in-flight start can revive the
        // VPN; if the host is in use, resources are released and Go is told on
        // worker.
        val host = hostInstance
        val inUse = routeRevoke(host, controlPlaneStarted) { epoch ->
            worker.execute {
                runCatching { host?.stop() }
                if (controlPlaneStarted) {
                    val res = ControlPlaneBridge.notifyVpnState(VpnGrant.REVOKED, epoch)
                    if (res !is BridgeResult.Ok) {
                        Log.w(TAG, "notifyVpnState(REVOKED): $res")
                    }
                }
            }
        }
        // Nothing to release: a connect under way fails on its old epoch.
        if (!inUse) main.post { if (idleEverywhere()) stopSelf() }
    }

    override fun onDestroy() {
        // Fence first, here and without blocking: a start in flight on a Go
        // thread can no longer turn the core, the foreground service, the
        // network callback or a media session on, and no later start is
        // admitted. Then, atomically with any session or foreground being
        // made, release what the card holds, and cut the card's reads.
        val host = hostInstance
        host?.markDestroyed()
        fence.destroy { card.releaseSession() }
        card.close()
        activeNode = null
        main.removeCallbacksAndMessages(null)
        runCatching { network.unwatch() }.onFailure { Log.w(TAG, "network callback unregister: $it") }
        // Releasing blocks and must never run on the main thread (ANR). It
        // queues on worker behind any task in flight; shutdown() below
        // lets it run to the end. destroy() waits for a start in flight to
        // return before the bridge stops, so the bridge never waits on a Go
        // call that is itself waiting on the host.
        lastRelease = worker.submit {
            host?.let { host ->
                runCatching { host.destroy() }.onFailure { Log.w(TAG, "host release on destroy: $it") }
            }
            if (controlPlaneStarted) {
                controlPlaneStarted = false
                val res = runCatching { ControlPlaneBridge.stop() }.getOrNull()
                if (res != null && res !is BridgeResult.Ok) {
                    Log.w(TAG, "control plane stop on destroy: $res")
                }
            }
            runCatching { xray.stop() }
        }
        card.dropForeground()
        apiWorker.shutdownNow()
        worker.shutdown()
        network.close()
        super.onDestroy()
    }

    // --- Entries of the tiles and the card ---

    /** A connect from a tile or the card is under way. Main thread. */
    private var connecting = false
    /** The user's commands (connect, node steps): never queued behind the card's reads. */
    private val apiWorker = Executors.newSingleThreadExecutor()

    /** Queues [block] for [apiWorker]; false once the service is going away. */
    private fun onApi(block: () -> Unit): Boolean = runCatching { apiWorker.execute(block) }.isSuccess

    private fun sessionApi() = SessionApi(LocalSocketTransport(ControlPlaneBridge.socket(filesDir).absolutePath))

    private fun coreRunning(): Boolean = hostInstance?.isCoreRunning() == true

    /** Nothing is held or under way: the service may hide its card and go. */
    private fun idleEverywhere(): Boolean =
        ownership.owner != VpnOwner.STARTING && hostInstance?.isActive() != true && !connecting

    /** The card's, the tile's and the notification's Disconnect. */
    private fun requestStop() {
        val host = hostInstance
        if (host?.isActive() == true) {
            worker.execute {
                routeActionStop(
                    requestControlPlaneStop = {
                        if (controlPlaneStarted) {
                            ControlPlaneBridge.requestStop()
                        } else {
                            BridgeResult.Unavailable("control plane not started")
                        }
                    },
                    fallbackLocalStop = { host.stop() },
                )
            }
        }
    }

    /**
     * Connects without the UI (tile, card): the control plane
     * starts the profile the last session ran, through the same `start`
     * command the UI submits. Without VPN consent or a profile, MimoX opens
     * to connect from the foreground instead. Main thread.
     */
    private fun connect() {
        val active = hostInstance?.isActive() == true
        // Often started with startForegroundService: in the foreground at
        // once, whatever follows, or the system ends the app.
        val inForeground = runCatching { card.enterForeground(busy = !active) }.isSuccess
        if (active || connecting) return
        val profile = HostFiles.lastProfile(filesDir)
        if (!inForeground || VpnService.prepare(this) != null || profile == null) {
            if (inForeground) card.clear()
            openAppToConnect(inForeground && profile != null)
            if (idleEverywhere()) stopSelf()
            return
        }
        connecting = true
        current = State.STARTING
        refreshControls(this)
        // Consent is held: the grant takes its epoch now, in event order with onRevoke.
        val epoch = getOrCreateHost().onGranted()
        worker.execute {
            val err = ensureControlPlaneOnWorker() ?: notifyVpnGrantedOnWorker(epoch)
            if (err != null) {
                main.post { finishConnect(err) }
                return@execute
            }
            val queued = onApi {
                val failure = runCatching { sessionApi().start(profile.id, profile.epoch) }.exceptionOrNull()
                main.post { finishConnect(failure?.let { it.message ?: it.toString() }) }
            }
            if (!queued) main.post { finishConnect("the VPN service is stopping") }
        }
    }

    private fun finishConnect(error: String?) {
        connecting = false
        if (error == null || hostInstance?.isActive() == true || hostInstance?.gate?.isDestroyed == true) return
        Log.w(TAG, "connect: $error")
        current = State.IDLE
        refreshControls(this)
        card.dropForeground()
        if (!card.showIdle(error)) card.clear()
    }

    private fun openAppToConnect(askConsent: Boolean) {
        runCatching {
            startActivity(
                Intent(this, if (askConsent) TileConnectActivity::class.java else MainActivity::class.java)
                    .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_ACTIVITY_SINGLE_TOP),
            )
        }.onFailure { Log.w(TAG, "open MimoX to connect: $it") }
    }

    /** The card's ⏮ ⏭: the next node of the primary group, through `select`. */
    private fun stepNode(delta: Int) {
        if (!coreRunning()) return
        onApi {
            val picked = runCatching {
                val api = sessionApi()
                val group = api.primaryGroup() ?: return@runCatching null
                val target = group.step(delta) ?: return@runCatching null
                if (target != group.current) api.select(group.name, target)
                target
            }.onFailure { Log.w(TAG, "node step: $it") }.getOrNull() ?: return@onApi
            activeNode = picked
            main.post {
                if (!fence.destroyed && coreRunning()) {
                    card.update()
                    refreshControls(this)
                }
            }
        }
    }

    companion object {
        /** Whether the host holds the VPN; one per `:core` process, outliving a service instance. */
        val ownership = VpnOwnership()

        /** The release of the last destroyed instance. Main thread only. */
        private var lastRelease: Future<*>? = null

        /** Read by the tiles and the widget (same :core process). */
        @Volatile var current: State = State.IDLE
        @Volatile var activeNode: String? = null

        /**
         * Connected or connecting, or a session a failed stop left holding
         * the VPN (a resource UNKNOWN): a tap stops, and so retries the stop.
         */
        val stoppable: Boolean
            get() = current == State.RUNNING || current == State.STARTING || ownership.holds

        /** Has the tiles and the widget show the state again. */
        fun refreshControls(ctx: android.content.Context) {
            runCatching { TileService.requestListeningState(ctx, ComponentName(ctx, CoreTileService::class.java)) }
            runCatching { TileService.requestListeningState(ctx, ComponentName(ctx, NodeTileService::class.java)) }
            runCatching { MimoWidget.refresh(ctx) }
        }

        private const val TAG = "MimoXCore"
    }
}
