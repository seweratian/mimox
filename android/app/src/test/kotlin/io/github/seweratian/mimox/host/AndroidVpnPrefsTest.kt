package io.github.seweratian.mimox.host

import io.github.seweratian.mimox.core.AppRouting
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Assert.fail
import org.junit.Rule
import org.junit.Test
import org.junit.rules.TemporaryFolder

/** The Android VPN options and the files they live in. */
class AndroidVpnPrefsTest {
    @get:Rule
    val tmp = TemporaryFolder()

    private val self = "io.github.seweratian.mimox"

    @Test
    fun roundTripsThroughTheFile() {
        val prefs = AndroidVpnPrefs(
            perAppMode = PerAppMode.BYPASS,
            packages = listOf("com.tencent.mm", "com.example.app_2"),
            allowBypass = true,
            bypassLan = true,
            appendHttpProxy = true,
            ipv6 = false,
            startOnBoot = true,
        )
        val dir = tmp.root
        HostFiles.writeVpnPrefs(dir, prefs)
        assertEquals(prefs, HostFiles.readVpnPrefs(dir))
        assertEquals(prefs, AndroidVpnPrefs.fromChannel(prefs.toMap()))
        assertFalse(java.io.File(dir, "v3/.android-vpn.json.tmp").exists())
    }

    @Test
    fun aMissingOrBrokenFileReadsAsTheDefaults() {
        assertEquals(AndroidVpnPrefs(), HostFiles.readVpnPrefs(tmp.root))
        assertEquals(AndroidVpnPrefs(), AndroidVpnPrefs.parseOrDefault("{not json"))
        assertEquals(AndroidVpnPrefs(), AndroidVpnPrefs.parseOrDefault("[]"))
    }

    @Test
    fun invalidFieldsFallBackOneByOne() {
        val p = AndroidVpnPrefs.parseOrDefault(
            """{"perAppMode":"sometimes","packages":["com.ok.app","../etc","", 7, "com.ok.app"],
               "allowBypass":"yes","bypassLan":true,"appendHttpProxy":null,"ipv6":false}""",
        )
        assertEquals(PerAppMode.ALL, p.perAppMode)
        assertEquals(listOf("com.ok.app"), p.packages)
        assertFalse(p.allowBypass)
        assertTrue(p.bypassLan)
        assertFalse(p.appendHttpProxy)
        assertFalse(p.ipv6)
    }

    @Test
    fun anAllowListWithNothingLeftRoutesEveryApp() {
        // A broken file must never leave an allow list that admits no app.
        val p = AndroidVpnPrefs.parseOrDefault("""{"perAppMode":"only","packages":["not a package"]}""")
        assertEquals(PerAppMode.ALL, p.perAppMode)
    }

    @Test
    fun theChannelRefusesInvalidValuesWhole() {
        val good = AndroidVpnPrefs(perAppMode = PerAppMode.ONLY, packages = listOf("com.ok.app")).toMap()
        for (bad in listOf(
            good + ("perAppMode" to "deny"),
            good + ("packages" to listOf("com.ok.app", "bad name")),
            good + ("packages" to emptyList<String>()),
            good + ("packages" to "com.ok.app"),
            good + ("ipv6" to "true"),
            good - "bypassLan",
            good + ("packages" to List(AndroidVpnPrefs.MAX_PACKAGES + 1) { "com.app.n$it" }),
        )) {
            try {
                AndroidVpnPrefs.fromChannel(bad)
                fail("accepted $bad")
            } catch (e: IllegalArgumentException) {
                // refused
            }
        }
    }

    @Test
    fun ourOwnPackageIsNeverProxied() {
        for (mode in PerAppMode.entries) {
            for (packages in listOf(emptyList(), listOf(self), listOf(self, "com.tencent.mm"), listOf("com.tencent.mm"))) {
                val r = AppRouting.of(mode.appMode, packages, self) { true }
                assertFalse("$mode $packages allows us", self in r.allowed)
                assertTrue("$mode $packages mixes lists", r.allowed.isEmpty() || r.disallowed.isEmpty())
                if (r.allowed.isEmpty()) {
                    // No allow list: everything not disallowed goes in, so we must be disallowed.
                    assertTrue("$mode $packages routes us", self in r.disallowed || mode == PerAppMode.ONLY)
                }
            }
        }
        // An allow list of only ourselves leaves nothing: CoreVpnService refuses to build it.
        assertEquals(AppRouting(emptyList(), emptyList()), AppRouting.of(PerAppMode.ONLY.appMode, listOf(self), self) { true })
        assertEquals(listOf(self, "com.tencent.mm"), AppRouting.of(PerAppMode.BYPASS.appMode, listOf("com.tencent.mm", self), self) { true }.disallowed)
    }

    @Test
    fun uninstalledAppsAreLeftOutOfBothLists() {
        val packages = listOf("com.gone", "com.tencent.mm")
        val installed = { pkg: String -> pkg == "com.tencent.mm" }
        assertEquals(listOf("com.tencent.mm"), AppRouting.of(PerAppMode.ONLY.appMode, packages, self, installed).allowed)
        assertEquals(listOf(self, "com.tencent.mm"), AppRouting.of(PerAppMode.BYPASS.appMode, packages, self, installed).disallowed)
        // Nothing left to allow: configureTun refuses the start.
        assertEquals(AppRouting(emptyList(), emptyList()), AppRouting.of(PerAppMode.ONLY.appMode, listOf("com.gone"), self, installed))
    }

    @Test
    fun theHttpProxyNeedsAValidLocalPortAndIpv6NeedsTheConfig() {
        val on = AndroidVpnPrefs(appendHttpProxy = true)
        assertEquals(7891, on.httpProxyPort(7891))
        assertEquals(0, on.httpProxyPort(null))
        assertEquals(0, on.httpProxyPort(0))
        assertEquals(0, on.httpProxyPort(70000))
        assertEquals(0, AndroidVpnPrefs().httpProxyPort(7891))
        assertTrue(AndroidVpnPrefs().tunIpv6(configEnablesIpv6 = true))
        assertFalse(AndroidVpnPrefs().tunIpv6(configEnablesIpv6 = false))
        assertFalse(AndroidVpnPrefs(ipv6 = false).tunIpv6(configEnablesIpv6 = true))
    }

    @Test
    fun readsTheRenderedConfigTopLevelOnly() {
        val c = RenderedConfig.read(
            sequenceOf("mixed-port: 7891 # local", "ipv6: true", "dns:", "  ipv6: false", "  mixed-port: 1"),
        )
        assertEquals(RenderedConfig(ipv6 = true, mixedPort = 7891), c)
        assertEquals(RenderedConfig(ipv6 = false, mixedPort = null), RenderedConfig.read(sequenceOf("# ipv6: true")))
    }

    @Test
    fun lastProfileIsPersisted() {
        val dir = tmp.root
        assertEquals(null, HostFiles.lastProfile(dir))
        HostFiles.setLastProfile(dir, "42", "3")
        assertEquals(HostFiles.LastProfile("42", "3"), HostFiles.lastProfile(dir))
        try {
            HostFiles.setLastProfile(dir, "../x", "3")
            fail("accepted an invalid id")
        } catch (e: IllegalArgumentException) {
            assertEquals(HostFiles.LastProfile("42", "3"), HostFiles.lastProfile(dir))
        }
    }

    // --- bounded files ---

    private fun write(name: String, text: String) {
        val f = java.io.File(tmp.root, "v3/$name")
        f.parentFile.mkdirs()
        f.writeText(text)
    }

    @Test
    fun anOversizedPrefsFileFallsBackWithoutBeingRead() {
        val good = AndroidVpnPrefs(perAppMode = PerAppMode.BYPASS, packages = listOf("com.tencent.mm")).toJson()
        // Valid JSON padded past the limit: still refused, by its size alone.
        write("android-vpn.json", good + " ".repeat(HostFiles.VPN_PREFS_LIMIT))
        assertEquals(AndroidVpnPrefs(), HostFiles.readVpnPrefs(tmp.root))
        // At the limit it is read.
        write("android-vpn.json", good.padEnd(HostFiles.VPN_PREFS_LIMIT))
        assertEquals(PerAppMode.BYPASS, HostFiles.readVpnPrefs(tmp.root).perAppMode)
    }

    @Test
    fun theLargestListThatCanBeSavedIsReadBack() {
        val names = List(AndroidVpnPrefs.MAX_PACKAGES) { "a.b$it".padEnd(AndroidVpnPrefs.MAX_PACKAGE_LENGTH, 'x') }
        val saved = AndroidVpnPrefs(perAppMode = PerAppMode.ONLY, packages = names)
        HostFiles.writeVpnPrefs(tmp.root, saved)
        assertEquals(saved, HostFiles.readVpnPrefs(tmp.root))
    }

    @Test
    fun deeplyNestedPrefsFallBackWithoutCrashing() {
        write("android-vpn.json", "{\"packages\":" + "[".repeat(100) + "]".repeat(100) + "}")
        assertEquals(AndroidVpnPrefs(), HostFiles.readVpnPrefs(tmp.root))
        write("android-vpn.json", "{\"a\":".repeat(100) + "1" + "}".repeat(100))
        assertEquals(AndroidVpnPrefs(), HostFiles.readVpnPrefs(tmp.root))
    }

    @Test
    fun tooManyPackagesFallBackToEveryAppNotACutDownList() {
        val names = List(AndroidVpnPrefs.MAX_PACKAGES + 1) { "\"a.b$it\"" }.joinToString(",")
        val json = "{\"perAppMode\":\"only\",\"packages\":[$names]}"
        assertTrue(json.length < HostFiles.VPN_PREFS_LIMIT)
        write("android-vpn.json", json)
        val read = HostFiles.readVpnPrefs(tmp.root)
        assertEquals(PerAppMode.ALL, read.perAppMode)
        assertTrue(read.packages.isEmpty())
    }

    @Test
    fun anOversizedLastProfileFileIsIgnored() {
        write("android-last-profile", "7".repeat(HostFiles.LAST_PROFILE_LIMIT + 1))
        assertEquals(null, HostFiles.lastProfile(tmp.root))
        write("android-last-profile", "42" + " ".repeat(HostFiles.LAST_PROFILE_LIMIT - 2))
        assertEquals(null, HostFiles.lastProfile(tmp.root))
    }
}
