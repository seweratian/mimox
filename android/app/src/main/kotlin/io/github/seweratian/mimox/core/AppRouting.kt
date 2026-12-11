package io.github.seweratian.mimox.core

import io.github.seweratian.mimox.core.CoreProtocol.AppMode

/**
 * Which apps a VpnService.Builder lets in ([allowed]) or keeps out
 * ([disallowed]). SPEC §6.1: the two cannot be mixed on one builder. Our own
 * package (core and Xray share its uid) never routes through the VPN, so
 * outbound sockets never loop back into the TUN: it is disallowed in ALL and
 * DENY, and never in an allow list.
 */
internal data class AppRouting(val allowed: List<String>, val disallowed: List<String>) {
    companion object {
        fun of(mode: AppMode, apps: List<String>, self: String): AppRouting {
            val others = apps.filter { it != self }.distinct()
            return when (mode) {
                AppMode.ALL -> AppRouting(emptyList(), listOf(self))
                AppMode.DENY -> AppRouting(emptyList(), listOf(self) + others)
                AppMode.ALLOW -> AppRouting(others, emptyList())
            }
        }
    }
}
