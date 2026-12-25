package io.github.seweratian.mimox.host

import io.github.seweratian.mimox.core.CoreProtocol.AppMode
import java.io.File

/** Per-app routing of the VPN, as `mimox/app` and the prefs file spell it. */
enum class PerAppMode(val wire: String, val appMode: AppMode) {
    /** Every app but MimoX. */
    ALL("all", AppMode.ALL),

    /** The listed apps go direct; the rest through the VPN. */
    BYPASS("bypass", AppMode.DENY),

    /** Only the listed apps go through the VPN. */
    ONLY("only", AppMode.ALLOW);

    companion object {
        fun parse(wire: String?): PerAppMode? = entries.firstOrNull { it.wire == wire }
    }
}

/**
 * The VPN options the user chose on Android. Read by `:core` each time it
 * builds a TUN, so a change applies on the next connect. [ipv6] only narrows:
 * the TUN gets IPv6 when this and the rendered config both ask for it.
 */
data class AndroidVpnPrefs(
    val perAppMode: PerAppMode = PerAppMode.ALL,
    val packages: List<String> = emptyList(),
    val allowBypass: Boolean = false,
    val bypassLan: Boolean = false,
    val appendHttpProxy: Boolean = false,
    val ipv6: Boolean = true,
    /** Connect once the phone has started; see BootReceiver. */
    val startOnBoot: Boolean = false,
) {
    /** The port of the HTTP proxy to append to the VPN, or 0 for none. */
    fun httpProxyPort(mixedPort: Int?): Int =
        if (appendHttpProxy && mixedPort != null && mixedPort in 1..65535) mixedPort else 0

    fun tunIpv6(configEnablesIpv6: Boolean): Boolean = ipv6 && configEnablesIpv6

    fun toMap(): Map<String, Any> = mapOf(
        "perAppMode" to perAppMode.wire,
        "packages" to packages,
        "allowBypass" to allowBypass,
        "bypassLan" to bypassLan,
        "appendHttpProxy" to appendHttpProxy,
        "ipv6" to ipv6,
        "startOnBoot" to startOnBoot,
    )

    fun toJson(): String = buildString {
        append("{\"perAppMode\":").append(jsonString(perAppMode.wire))
        append(",\"packages\":[")
        packages.forEachIndexed { i, p ->
            if (i > 0) append(',')
            append(jsonString(p))
        }
        append("],\"allowBypass\":").append(allowBypass)
        append(",\"bypassLan\":").append(bypassLan)
        append(",\"appendHttpProxy\":").append(appendHttpProxy)
        append(",\"ipv6\":").append(ipv6)
        append(",\"startOnBoot\":").append(startOnBoot)
        append('}')
    }

    companion object {
        const val MAX_PACKAGES = 4096
        const val MAX_PACKAGE_LENGTH = 255
        private val PACKAGE = Regex("^[A-Za-z][A-Za-z0-9_]*(\\.[A-Za-z0-9_]+)+$")

        fun isPackageName(s: String): Boolean = s.length <= MAX_PACKAGE_LENGTH && PACKAGE.matches(s)

        /**
         * The saved file. Whatever cannot be read falls back field by field
         * to the defaults: a broken file never stops a connect, and an allow
         * list it can no longer trust routes every app rather than none.
         */
        fun parseOrDefault(json: String?): AndroidVpnPrefs {
            val d = AndroidVpnPrefs()
            val o = json?.let { runCatching { JsonObject.parse(it) }.getOrNull() } ?: return d
            val raw = o.list("packages")
            // Not a list this app wrote: all of it falls back, never a cut-down list.
            if (raw != null && raw.size > MAX_PACKAGES) return d
            val packages = raw?.filterIsInstance<String>()?.filter(::isPackageName)
                ?.distinct() ?: emptyList()
            var mode = PerAppMode.parse(o.string("perAppMode")) ?: d.perAppMode
            if (mode == PerAppMode.ONLY && packages.isEmpty()) mode = PerAppMode.ALL
            return AndroidVpnPrefs(
                perAppMode = mode,
                packages = packages,
                allowBypass = o.bool("allowBypass") ?: d.allowBypass,
                bypassLan = o.bool("bypassLan") ?: d.bypassLan,
                appendHttpProxy = o.bool("appendHttpProxy") ?: d.appendHttpProxy,
                ipv6 = o.bool("ipv6") ?: d.ipv6,
                startOnBoot = o.bool("startOnBoot") ?: d.startOnBoot,
            )
        }

        /** A `setVpnPrefs` request; any invalid value refuses the whole of it. */
        fun fromChannel(args: Map<*, *>): AndroidVpnPrefs {
            val mode = PerAppMode.parse(args["perAppMode"] as? String)
                ?: throw IllegalArgumentException("perAppMode must be all, bypass or only")
            val raw = args["packages"] as? List<*>
                ?: throw IllegalArgumentException("packages must be a list")
            if (raw.size > MAX_PACKAGES) throw IllegalArgumentException("too many packages")
            val packages = raw.map {
                (it as? String)?.takeIf(::isPackageName)
                    ?: throw IllegalArgumentException("invalid package name")
            }.distinct()
            if (mode == PerAppMode.ONLY && packages.isEmpty()) {
                throw IllegalArgumentException("the allow list is empty")
            }
            fun flag(key: String): Boolean =
                args[key] as? Boolean ?: throw IllegalArgumentException("$key must be a boolean")
            return AndroidVpnPrefs(
                perAppMode = mode,
                packages = packages,
                allowBypass = flag("allowBypass"),
                bypassLan = flag("bypassLan"),
                appendHttpProxy = flag("appendHttpProxy"),
                ipv6 = flag("ipv6"),
                startOnBoot = flag("startOnBoot"),
            )
        }
    }
}

/**
 * Top-level keys of a rendered mihomo YAML config the TUN must agree with.
 * Only unindented `key: value` lines count; comments are ignored.
 */
internal data class RenderedConfig(val ipv6: Boolean, val mixedPort: Int?) {
    companion object {
        fun read(lines: Sequence<String>): RenderedConfig {
            var ipv6 = false
            var port: Int? = null
            for (line in lines) {
                if (line.startsWith(" ") || line.startsWith("\t")) continue
                val l = line.substringBefore('#').trim()
                when {
                    l.equals("ipv6: true", ignoreCase = true) -> ipv6 = true
                    l.startsWith("mixed-port:") ->
                        port = l.removePrefix("mixed-port:").trim().trim('"', '\'').toIntOrNull()
                }
            }
            return RenderedConfig(ipv6, port)
        }
    }
}

/**
 * The Android host's own files beside the control plane's, under
 * `<filesDir>/v3/`. The UI process writes them, `:core` reads them; each
 * write replaces the file whole, so a reader never sees half of one.
 */
object HostFiles {
    /** The control plane's data directory (ControlPlaneBridge.dataDir), named here so the UI process never touches the bridge. */
    private fun dir(filesDir: File) = File(filesDir, "v3")

    fun vpnPrefsFile(filesDir: File) = File(dir(filesDir), "android-vpn.json")

    /** The profile the last session ran, for the tiles and the card. */
    fun lastProfileFile(filesDir: File) = File(dir(filesDir), "android-last-profile")

    /** The longest names in the largest number, quoted, and the other fields; a larger file is not ours. */
    const val VPN_PREFS_LIMIT = AndroidVpnPrefs.MAX_PACKAGES * (AndroidVpnPrefs.MAX_PACKAGE_LENGTH + 3) + 1024
    const val LAST_PROFILE_LIMIT = 4 * 1024

    fun readVpnPrefs(filesDir: File): AndroidVpnPrefs =
        AndroidVpnPrefs.parseOrDefault(readBounded(vpnPrefsFile(filesDir), VPN_PREFS_LIMIT))

    fun writeVpnPrefs(filesDir: File, prefs: AndroidVpnPrefs) =
        replace(vpnPrefsFile(filesDir), prefs.toJson())

    // SQLite IDs can be reused after restore. An old ID alone cannot identify a profile.
    data class LastProfile(val id: String, val epoch: String)

    fun lastProfile(filesDir: File): LastProfile? {
        val fields = readBounded(lastProfileFile(filesDir), LAST_PROFILE_LIMIT)?.trim()?.split(':') ?: return null
        if (fields.size != 2 || !fields.all(::isProfileId)) return null
        return LastProfile(fields[0], fields[1])
    }

    fun setLastProfile(filesDir: File, id: String, epoch: String) {
        require(isProfileId(id) && isProfileId(epoch))
        if (lastProfile(filesDir) != LastProfile(id, epoch)) replace(lastProfileFile(filesDir), "$id:$epoch")
    }

    fun isProfileId(s: String): Boolean = s.length in 1..19 && s.all { it in '0'..'9' }

    /**
     * The file as text when it is at most [limit] bytes; null when missing,
     * unreadable or larger. Never reads more than [limit] + 1 bytes, even
     * if the file grows while it is read.
     */
    internal fun readBounded(file: File, limit: Int): String? = runCatching {
        if (!file.isFile || file.length() > limit) return null
        file.inputStream().use { input ->
            val buf = ByteArray(limit + 1)
            var n = 0
            while (n < buf.size) {
                val r = input.read(buf, n, buf.size - n)
                if (r < 0) break
                n += r
            }
            if (n > limit) null else String(buf, 0, n, Charsets.UTF_8)
        }
    }.getOrNull()

    private fun replace(target: File, text: String) {
        target.parentFile?.mkdirs()
        val tmp = File(target.parentFile, ".${target.name}.tmp")
        tmp.writeText(text)
        if (!tmp.renameTo(target)) {
            tmp.delete()
            throw java.io.IOException("cannot replace $target")
        }
    }
}

internal fun jsonString(s: String): String = buildString {
    append('"')
    for (c in s) {
        when {
            c == '"' -> append("\\\"")
            c == '\\' -> append("\\\\")
            c < ' ' -> append("\\u%04x".format(c.code))
            else -> append(c)
        }
    }
    append('"')
}
