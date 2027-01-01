package io.github.seweratian.mimox.core

import android.content.pm.PackageManager
import android.net.ProxyInfo
import android.net.VpnService
import android.os.Build
import io.github.seweratian.mimox.core.CoreProtocol.AppMode
import java.net.InetAddress

// Must match androidTunMTU in core/engine/engine.go.
private const val MTU = 1500

// Must match engine.androidTunPrefix in core/engine/engine.go.
private const val TUN_V4 = "172.19.0.1"
internal const val TUN_DNS = "172.19.0.2"
private const val TUN_V6 = "fdfe:dcba:9876::1"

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

/** The user's VPN options for one TUN. */
internal class TunOptions(
    val mode: AppMode,
    val apps: List<String>,
    val ipv6: Boolean,
    val allowBypass: Boolean,
    val bypassLan: Boolean,
    val httpPort: Int,
)

/**
 * Configures the TUN builder; returns why it cannot, or null.
 * Always keeps this app's own UID ([self]) outside the VPN to prevent outbound loops.
 */
internal fun configureTun(
    builder: VpnService.Builder,
    o: TunOptions,
    nat64Prefix: Pair<InetAddress, Int>?,
    self: String,
    isInstalled: (String) -> Boolean,
): String? {
    builder
        .setSession("MimoX")
        .setMtu(MTU)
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
    // An allow list whose apps are all gone protects nothing: refuse it
    // instead of showing a connected VPN.
    if (applyAppMode(builder, o, self, isInstalled) == 0 && o.mode == AppMode.ALLOW) {
        return "none of the apps in the allow list is installed any more: choose the apps again"
    }
    return null
}

/**
 * The builder takes addAllowedApplication or addDisallowedApplication, never
 * both. In every mode our own uid (core + Xray) ends up
 * outside the VPN, so outbound sockets never loop back into the TUN. Returns
 * how many allowed apps were actually added (installed ones).
 */
private fun applyAppMode(
    builder: VpnService.Builder, o: TunOptions, self: String, isInstalled: (String) -> Boolean,
): Int {
    val routing = AppRouting.of(o.mode, o.apps, self, isInstalled)
    routing.disallowed.forEach { pkg ->
        if (pkg == self) builder.addDisallowedApplication(pkg) else addSafely { builder.addDisallowedApplication(pkg) }
    }
    return routing.allowed.count { addSafely { builder.addAllowedApplication(it) } }
}

/** True when the app was added; false when it was uninstalled just now. */
private inline fun addSafely(block: () -> Unit): Boolean = try {
    block()
    true
} catch (e: PackageManager.NameNotFoundException) {
    false
}
