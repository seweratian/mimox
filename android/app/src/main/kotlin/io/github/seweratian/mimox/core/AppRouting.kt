package io.github.seweratian.mimox.core

import io.github.seweratian.mimox.core.CoreProtocol.AppMode

/**
 * Which apps a VpnService.Builder lets in ([allowed]) or keeps out
 * ([disallowed]). The two cannot be mixed on one builder. Our own
 * package (core and Xray share its uid) never routes through the VPN, so
 * outbound sockets never loop back into the TUN: it is disallowed in ALL and
 * DENY, and never in an allow list. Apps no longer installed are left out:
 * not every Android version refuses them (14 does not), and an allow list
 * of nothing else would connect a VPN that no app uses.
 */
internal data class AppRouting(val allowed: List<String>, val disallowed: List<String>) {
    companion object {
        fun of(mode: AppMode, apps: List<String>, self: String, isInstalled: (String) -> Boolean): AppRouting {
            val others = apps.filter { it != self }.distinct().filter(isInstalled)
            return when (mode) {
                AppMode.ALL -> AppRouting(emptyList(), listOf(self))
                AppMode.DENY -> AppRouting(emptyList(), listOf(self) + others)
                AppMode.ALLOW -> AppRouting(others, emptyList())
            }
        }
    }
}
