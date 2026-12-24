package io.github.seweratian.mimox.core

import android.content.Intent
import android.net.ConnectivityManager
import android.net.VpnService
import android.service.quicksettings.TileService
import android.content.ComponentName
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
import io.github.seweratian.mimox.v3.V3AndroidFiles
import io.github.seweratian.mimox.v3.V3AndroidHost
import io.github.seweratian.mimox.v3.V3BridgeResult
import io.github.seweratian.mimox.v3.V3ControlPlaneBridge
import io.github.seweratian.mimox.v3.V3EstablishedTun
import io.github.seweratian.mimox.v3.V3Grant
import io.github.seweratian.mimox.v3.V3LocalSocketTransport
import io.github.seweratian.mimox.v3.V3Platform
import io.github.seweratian.mimox.v3.V3RenderedConfig
import io.github.seweratian.mimox.v3.V3SessionApi
import io.github.seweratian.mimox.v3.routeV3ActionStop
import io.github.seweratian.mimox.v3.routeV3Revoke
import java.io.File
import java.io.IOException
import java.util.concurrent.Executors
import java.util.concurrent.Future

/**
 * Runs mihomo behind a VpnService, in the separate `:core` process so the
 * tunnel survives the UI process being killed (SPEC §6.1).
 */
class CoreVpnService : VpnService() {

    private val main: Handler = Handler(Looper.getMainLooper()) { msg ->
        when (msg.what) {
            CoreProtocol.MSG_V3_ENSURE_CONTROL_PLANE, CoreProtocol.MSG_V3_VPN_GRANTED -> handleV3Message(msg)
        }
        true
    }
    private val messenger = Messenger(main)
    // Dedicated worker for V3 control-plane bridge calls (never blocks main).
    private val v3Worker = Executors.newSingleThreadExecutor()
    // The V3 release of the instance destroyed before this one was made. The
    // Go control plane is one per process, so it must stop before ours starts.
    private val previousV3Release = v3Release
    @Volatile private var v3ControlPlaneStarted = false
    @Volatile private var v3HostInstance: V3AndroidHost? = null

    /** [onDestroy] against the media session, the foreground and the card. */
    private val fence = DestroyFence()
    private val card = SessionCard(
        this, main, fence,
        running = ::v3Running,
        idle = ::idleEverywhere,
        connect = ::connectV3,
        disconnect = ::requestStop,
        step = ::stepV3Node,
    )
    private val xray = XrayProcess()
    private val network by lazy {
        UnderlyingNetwork(getSystemService(ConnectivityManager::class.java), ::v3Running) { next ->
            setUnderlyingNetworks(next?.let { arrayOf(it) })
        }
    }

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

        override fun nativeValidate(homeDir: String, configPath: String): String? =
            NativeCore.nativeValidate(homeDir, configPath)

        override fun establishTun(configPath: String): V3EstablishedTun? {
            val underlying = network.snapshot()
            // The user's V3 VPN options, read afresh for every TUN; the
            // rendered config decides IPv6 and the local port to append.
            val prefs = V3AndroidFiles.readVpnPrefs(filesDir)
            val config = runCatching { java.io.File(configPath).useLines { V3RenderedConfig.read(it) } }
                .getOrDefault(V3RenderedConfig(ipv6 = false, mixedPort = null))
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
            configureTun(builder, opts, underlying.nat64Prefix, packageName)?.let { throw IllegalStateException(it) }
            val pfd = builder.establish() ?: return null
            return V3EstablishedTun(fd = pfd.detachFd(), initialDns = underlying.dns)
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
                        .setAction(CoreProtocol.ACTION_V3_START_CONTROL_PLANE),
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
            refreshTiles(this@CoreVpnService)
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

    override fun onBind(intent: Intent?): IBinder? =
        if (intent?.action == CoreProtocol.ACTION_BIND_STATE) messenger.binder else super.onBind(intent)

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        when (intent?.action) {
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
            CoreProtocol.ACTION_NODE_PREV -> stepV3Node(-1)
            CoreProtocol.ACTION_NODE_NEXT -> stepV3Node(1)
            CoreProtocol.ACTION_REFRESH_NOTIFICATION -> if (!card.refresh()) stopSelf()
            CoreProtocol.ACTION_HIDE_CARD -> if (card.hide()) stopSelf()
            // Restarted by the system with a null intent: nothing to resume yet (M0).
            else -> if (!v3ControlPlaneStarted) stopSelf()
        }
        return START_NOT_STICKY
    }

    /** SPEC §6.4: libxray.so is an executable, extracted with the other native libraries. */
    private fun xrayBinary(): String {
        val f = java.io.File(applicationInfo.nativeLibraryDir, "libxray.so")
        return if (f.canExecute()) f.absolutePath else ""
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
        // Nothing of V3 to release: a connect under way fails on its old epoch.
        if (!v3InUse) main.post { if (idleEverywhere()) stopSelf() }
    }

    override fun onDestroy() {
        // Fence first, here and without blocking: a V3 start in flight on a Go
        // thread can no longer turn the core, the foreground service, the
        // network callback or a media session on, and no later start is
        // admitted. Then, atomically with any session or foreground being
        // made, release what the card holds, and cut the card's reads.
        val v3Host = v3HostInstance
        v3Host?.markDestroyed()
        fence.destroy { card.releaseSession() }
        card.close()
        activeNode = null
        main.removeCallbacksAndMessages(null)
        runCatching { network.unwatch() }.onFailure { Log.w(TAG, "network callback unregister: $it") }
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
            runCatching { xray.stop() }
        }
        card.dropForeground()
        v3ApiWorker.shutdownNow()
        v3Worker.shutdown()
        network.close()
        super.onDestroy()
    }

    // --- V3 entries of the tiles, the card and boot (V3-R2) ---

    /** A V3 connect from a tile, the card or boot is under way. Main thread. */
    private var v3Connecting = false
    /** The user's commands (connect, node steps): never queued behind the card's reads. */
    private val v3ApiWorker = Executors.newSingleThreadExecutor()

    /** Queues [block] for [v3ApiWorker]; false once the service is going away. */
    private fun onV3Api(block: () -> Unit): Boolean = runCatching { v3ApiWorker.execute(block) }.isSuccess

    private fun v3Api() = V3SessionApi(V3LocalSocketTransport(V3ControlPlaneBridge.socket(filesDir).absolutePath))

    private fun v3Running(): Boolean = v3HostInstance?.isCoreRunning() == true

    /** Nothing is held or under way: the service may hide its card and go. */
    private fun idleEverywhere(): Boolean =
        ownership.owner != VpnOwner.V3_STARTING && v3HostInstance?.isActive() != true && !v3Connecting

    /** The card's, the tile's and the notification's Disconnect. */
    private fun requestStop() {
        val v3Host = v3HostInstance
        if (v3Host?.isActive() == true) {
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
        }
    }

    /**
     * Connects V3 without the UI (tile, card, boot): the control plane
     * starts the profile the last V3 session ran, through the same `start`
     * command the UI submits. Without VPN consent or a profile, MimoX opens
     * to connect from the foreground instead. Main thread.
     */
    private fun connectV3() {
        val active = v3HostInstance?.isActive() == true
        // Often started with startForegroundService: in the foreground at
        // once, whatever follows, or the system ends the app.
        val inForeground = runCatching { card.enterForeground(busy = !active) }.isSuccess
        if (active || v3Connecting) return
        val profile = V3AndroidFiles.lastProfile(filesDir)
        if (!inForeground || VpnService.prepare(this) != null || profile == null) {
            if (inForeground) card.clear()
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

    /** The card's ⏮ ⏭ for V3: the next node of the primary group, through `select`. */
    private fun stepV3Node(delta: Int) {
        if (!v3Running()) return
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
                    card.update()
                    refreshTiles(this)
                }
            }
        }
    }

    companion object {
        /** Whether V3 holds the VPN; one per `:core` process, outliving a service instance. */
        val ownership = VpnOwnership()

        /** The V3 release of the last destroyed instance. Main thread only. */
        private var v3Release: Future<*>? = null

        /** Read by the tiles (same :core process). */
        @Volatile var current: State = State.IDLE
        @Volatile var activeNode: String? = null

        fun refreshTiles(ctx: android.content.Context) {
            runCatching { TileService.requestListeningState(ctx, ComponentName(ctx, CoreTileService::class.java)) }
            runCatching { TileService.requestListeningState(ctx, ComponentName(ctx, NodeTileService::class.java)) }
        }

        private const val TAG = "MimoXCore"
    }
}
