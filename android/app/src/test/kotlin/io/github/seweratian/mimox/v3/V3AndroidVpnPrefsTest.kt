package io.github.seweratian.mimox.v3

import io.github.seweratian.mimox.core.AppRouting
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Assert.fail
import org.junit.Rule
import org.junit.Test
import org.junit.rules.TemporaryFolder

/** V3-R2: the Android V3 VPN options and the files they live in. */
class V3AndroidVpnPrefsTest {
    @get:Rule
    val tmp = TemporaryFolder()

    private val self = "io.github.seweratian.mimox"

    @Test
    fun roundTripsThroughTheFile() {
        val prefs = V3AndroidVpnPrefs(
            perAppMode = V3PerAppMode.BYPASS,
            packages = listOf("com.tencent.mm", "com.example.app_2"),
            allowBypass = true,
            bypassLan = true,
            appendHttpProxy = true,
            ipv6 = false,
        )
        val dir = tmp.root
        V3AndroidFiles.writeVpnPrefs(dir, prefs)
        assertEquals(prefs, V3AndroidFiles.readVpnPrefs(dir))
        assertEquals(prefs, V3AndroidVpnPrefs.fromChannel(prefs.toMap()))
        assertFalse(java.io.File(dir, "v3/.android-vpn.json.tmp").exists())
    }

    @Test
    fun aMissingOrBrokenFileReadsAsTheDefaults() {
        assertEquals(V3AndroidVpnPrefs(), V3AndroidFiles.readVpnPrefs(tmp.root))
        assertEquals(V3AndroidVpnPrefs(), V3AndroidVpnPrefs.parseOrDefault("{not json"))
        assertEquals(V3AndroidVpnPrefs(), V3AndroidVpnPrefs.parseOrDefault("[]"))
    }

    @Test
    fun invalidFieldsFallBackOneByOne() {
        val p = V3AndroidVpnPrefs.parseOrDefault(
            """{"perAppMode":"sometimes","packages":["com.ok.app","../etc","", 7, "com.ok.app"],
               "allowBypass":"yes","bypassLan":true,"appendHttpProxy":null,"ipv6":false}""",
        )
        assertEquals(V3PerAppMode.ALL, p.perAppMode)
        assertEquals(listOf("com.ok.app"), p.packages)
        assertFalse(p.allowBypass)
        assertTrue(p.bypassLan)
        assertFalse(p.appendHttpProxy)
        assertFalse(p.ipv6)
    }

    @Test
    fun anAllowListWithNothingLeftRoutesEveryApp() {
        // A broken file must never leave an allow list that admits no app.
        val p = V3AndroidVpnPrefs.parseOrDefault("""{"perAppMode":"only","packages":["not a package"]}""")
        assertEquals(V3PerAppMode.ALL, p.perAppMode)
    }

    @Test
    fun theChannelRefusesInvalidValuesWhole() {
        val good = V3AndroidVpnPrefs(perAppMode = V3PerAppMode.ONLY, packages = listOf("com.ok.app")).toMap()
        for (bad in listOf(
            good + ("perAppMode" to "deny"),
            good + ("packages" to listOf("com.ok.app", "bad name")),
            good + ("packages" to emptyList<String>()),
            good + ("packages" to "com.ok.app"),
            good + ("ipv6" to "true"),
            good - "bypassLan",
            good + ("packages" to List(V3AndroidVpnPrefs.MAX_PACKAGES + 1) { "com.app.n$it" }),
        )) {
            try {
                V3AndroidVpnPrefs.fromChannel(bad)
                fail("accepted $bad")
            } catch (e: IllegalArgumentException) {
                // refused
            }
        }
    }

    @Test
    fun ourOwnPackageIsNeverProxied() {
        for (mode in V3PerAppMode.entries) {
            for (packages in listOf(emptyList(), listOf(self), listOf(self, "com.tencent.mm"), listOf("com.tencent.mm"))) {
                val r = AppRouting.of(mode.appMode, packages, self)
                assertFalse("$mode $packages allows us", self in r.allowed)
                assertTrue("$mode $packages mixes lists", r.allowed.isEmpty() || r.disallowed.isEmpty())
                if (r.allowed.isEmpty()) {
                    // No allow list: everything not disallowed goes in, so we must be disallowed.
                    assertTrue("$mode $packages routes us", self in r.disallowed || mode == V3PerAppMode.ONLY)
                }
            }
        }
        // An allow list of only ourselves leaves nothing: CoreVpnService refuses to build it.
        assertEquals(AppRouting(emptyList(), emptyList()), AppRouting.of(V3PerAppMode.ONLY.appMode, listOf(self), self))
        assertEquals(listOf(self, "com.tencent.mm"), AppRouting.of(V3PerAppMode.BYPASS.appMode, listOf("com.tencent.mm", self), self).disallowed)
    }

    @Test
    fun theHttpProxyNeedsAValidLocalPortAndIpv6NeedsTheConfig() {
        val on = V3AndroidVpnPrefs(appendHttpProxy = true)
        assertEquals(7891, on.httpProxyPort(7891))
        assertEquals(0, on.httpProxyPort(null))
        assertEquals(0, on.httpProxyPort(0))
        assertEquals(0, on.httpProxyPort(70000))
        assertEquals(0, V3AndroidVpnPrefs().httpProxyPort(7891))
        assertTrue(V3AndroidVpnPrefs().tunIpv6(configEnablesIpv6 = true))
        assertFalse(V3AndroidVpnPrefs().tunIpv6(configEnablesIpv6 = false))
        assertFalse(V3AndroidVpnPrefs(ipv6 = false).tunIpv6(configEnablesIpv6 = true))
    }

    @Test
    fun readsTheRenderedConfigTopLevelOnly() {
        val c = V3RenderedConfig.read(
            sequenceOf("mixed-port: 7891 # local", "ipv6: true", "dns:", "  ipv6: false", "  mixed-port: 1"),
        )
        assertEquals(V3RenderedConfig(ipv6 = true, mixedPort = 7891), c)
        assertEquals(V3RenderedConfig(ipv6 = false, mixedPort = null), V3RenderedConfig.read(sequenceOf("# ipv6: true")))
    }

    @Test
    fun bootConnectAndTheLastProfileAreFiles() {
        val dir = tmp.root
        assertFalse(V3AndroidFiles.bootConnect(dir))
        V3AndroidFiles.setBootConnect(dir, true)
        assertTrue(V3AndroidFiles.bootConnect(dir))
        V3AndroidFiles.setBootConnect(dir, false)
        assertFalse(V3AndroidFiles.bootConnect(dir))

        assertEquals(null, V3AndroidFiles.lastProfile(dir))
        V3AndroidFiles.setLastProfile(dir, "42", "3")
        assertEquals(V3AndroidFiles.LastProfile("42", "3"), V3AndroidFiles.lastProfile(dir))
        try {
            V3AndroidFiles.setLastProfile(dir, "../x", "3")
            fail("accepted an invalid id")
        } catch (e: IllegalArgumentException) {
            assertEquals(V3AndroidFiles.LastProfile("42", "3"), V3AndroidFiles.lastProfile(dir))
        }
    }

    // --- V3-R2 audit: bounded files (P2-02) ---

    private fun write(name: String, text: String) {
        val f = java.io.File(tmp.root, "v3/$name")
        f.parentFile.mkdirs()
        f.writeText(text)
    }

    @Test
    fun anOversizedPrefsFileFallsBackWithoutBeingRead() {
        val good = V3AndroidVpnPrefs(perAppMode = V3PerAppMode.BYPASS, packages = listOf("com.tencent.mm")).toJson()
        // Valid JSON padded past 64 KiB: still refused, by its size alone.
        write("android-vpn.json", good + " ".repeat(V3AndroidFiles.VPN_PREFS_LIMIT))
        assertEquals(V3AndroidVpnPrefs(), V3AndroidFiles.readVpnPrefs(tmp.root))
        // At the limit it is read.
        write("android-vpn.json", good.padEnd(V3AndroidFiles.VPN_PREFS_LIMIT))
        assertEquals(V3PerAppMode.BYPASS, V3AndroidFiles.readVpnPrefs(tmp.root).perAppMode)
    }

    @Test
    fun deeplyNestedPrefsFallBackWithoutCrashing() {
        write("android-vpn.json", "{\"packages\":" + "[".repeat(100) + "]".repeat(100) + "}")
        assertEquals(V3AndroidVpnPrefs(), V3AndroidFiles.readVpnPrefs(tmp.root))
        write("android-vpn.json", "{\"a\":".repeat(100) + "1" + "}".repeat(100))
        assertEquals(V3AndroidVpnPrefs(), V3AndroidFiles.readVpnPrefs(tmp.root))
    }

    @Test
    fun tooManyPackagesFallBackToEveryAppNotACutDownList() {
        val names = List(V3AndroidVpnPrefs.MAX_PACKAGES + 1) { "\"a.b$it\"" }.joinToString(",")
        val json = "{\"perAppMode\":\"only\",\"packages\":[$names]}"
        assertTrue(json.length < V3AndroidFiles.VPN_PREFS_LIMIT)
        write("android-vpn.json", json)
        val read = V3AndroidFiles.readVpnPrefs(tmp.root)
        assertEquals(V3PerAppMode.ALL, read.perAppMode)
        assertTrue(read.packages.isEmpty())
    }

    @Test
    fun anOversizedLastProfileFileIsIgnored() {
        write("android-last-profile", "7".repeat(V3AndroidFiles.LAST_PROFILE_LIMIT + 1))
        assertEquals(null, V3AndroidFiles.lastProfile(tmp.root))
        write("android-last-profile", "42" + " ".repeat(V3AndroidFiles.LAST_PROFILE_LIMIT - 2))
        assertEquals(null, V3AndroidFiles.lastProfile(tmp.root))
    }
}
