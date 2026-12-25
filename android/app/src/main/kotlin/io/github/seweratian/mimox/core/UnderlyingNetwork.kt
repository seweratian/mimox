package io.github.seweratian.mimox.core

import android.net.ConnectivityManager
import android.net.LinkProperties
import android.net.Network
import android.net.NetworkCapabilities
import android.os.Build
import java.net.InetAddress
import java.util.concurrent.Executors

/**
 * The real network under the VPN (Wi-Fi, cellular). While watched, the core
 * gets its DNS servers, and a switch closes the connections of the old one
 * (SPEC F-RUN-9). [onChanged] tells the system which network the VPN uses.
 */
internal class UnderlyingNetwork(
    private val cm: ConnectivityManager,
    private val coreRunning: () -> Boolean,
    private val onChanged: (Network?) -> Unit,
) {
    // Changes reach the core one at a time, off the main thread.
    private val worker = Executors.newSingleThreadExecutor()
    private val callback = NetworkCallbackSlot<ConnectivityManager.NetworkCallback>(
        systemRegister = { cm.registerDefaultNetworkCallback(it) },
        systemUnregister = { cm.unregisterNetworkCallback(it) },
    )
    private var active: Network? = null
    @Volatile private var pushed: String? = null

    /** What a new TUN needs to know of the network. */
    class Snapshot(val dns: String, val nat64Prefix: Pair<InetAddress, Int>?)

    fun snapshot(): Snapshot = find().let { Snapshot(dnsOf(it), nat64Of(it)) }

    /** Lets what is queued finish; nothing more is taken. */
    fun close() = worker.shutdown()

    private fun isUnderlying(network: Network?): Boolean {
        if (network == null) return false
        val caps = runCatching { cm.getNetworkCapabilities(network) }.getOrNull() ?: return false
        return !caps.hasTransport(NetworkCapabilities.TRANSPORT_VPN) &&
            caps.hasCapability(NetworkCapabilities.NET_CAPABILITY_INTERNET)
    }

    @Suppress("DEPRECATION")
    private fun find(): Network? {
        val active = runCatching { cm.activeNetwork }.getOrNull()
        if (isUnderlying(active) && dnsOf(active).isNotEmpty()) {
            return active
        }
        var fallback: Network? = if (isUnderlying(active)) active else null
        val all = runCatching { cm.allNetworks }.getOrNull() ?: emptyArray()
        for (n in all) {
            if (!isUnderlying(n)) continue
            if (dnsOf(n).isNotEmpty()) return n
            if (fallback == null) fallback = n
        }
        return fallback
    }

    private fun dnsOf(network: Network?): String {
        val lp = network?.let { runCatching { cm.getLinkProperties(it) }.getOrNull() } ?: return ""
        return formatLinkDns(lp)
    }

    private fun nat64Of(network: Network?): Pair<InetAddress, Int>? {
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

    /** Tells the core its first DNS servers, before it starts. */
    fun pushDns(servers: String) {
        pushed = servers
        runCatching { NativeCore.nativeUpdateSystemDns(servers) }
    }

    private fun pushDnsIfNew(servers: String) {
        if (servers != pushed) pushDns(servers)
    }

    /** Throws when the system refuses the callback; nothing is registered then. */
    fun watch() {
        callback.register {
            active = find()
            // Our uid is excluded from our own VPN in every AppMode, so the default
            // network seen here is the real underlying network (Wi-Fi / cellular).
            object : ConnectivityManager.NetworkCallback() {
                override fun onAvailable(network: Network) {
                    if (!isUnderlying(network)) return
                    update(network)
                }

                override fun onCapabilitiesChanged(network: Network, caps: NetworkCapabilities) {
                    if (caps.hasTransport(NetworkCapabilities.TRANSPORT_VPN)) return
                    if (network != active) update(network)
                }

                override fun onLinkPropertiesChanged(network: Network, linkProperties: LinkProperties) {
                    if (!isUnderlying(network)) return
                    if (active == null || network == active) {
                        active = network
                        val dns = formatLinkDns(linkProperties)
                        if (dns.isNotEmpty()) {
                            worker.execute { pushDnsIfNew(dns) }
                        }
                    }
                }

                override fun onLost(network: Network) {
                    if (network == active) {
                        val next = find()?.takeIf { it != network }
                        active = next
                        onChanged(next)
                        val nextDns = dnsOf(next)
                        worker.execute {
                            pushDnsIfNew(nextDns)
                            if (coreRunning()) runCatching { NativeCore.nativeCloseConnections() }
                        }
                    }
                }

                private fun update(network: Network) {
                    val switched = active != null && active != network
                    active = network
                    onChanged(network)
                    val dns = dnsOf(network)
                    // SPEC F-RUN-9 / §6.1: sync underlying DNS and close stale connections when switching networks.
                    worker.execute {
                        if (dns.isNotEmpty()) pushDnsIfNew(dns)
                        if (switched && coreRunning()) runCatching { NativeCore.nativeCloseConnections() }
                    }
                }
            }
        }
    }

    /** Throws when the system refuses; the callback stays registered for a retry. */
    fun unwatch() {
        callback.unregister()
        active = null
    }
}
