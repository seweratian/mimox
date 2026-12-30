# SPDX-License-Identifier: GPL-3.0-only
#
# Router gateway takeover for MimoX. The root helper mimox-gateway owns
# exactly one nftables table, `inet mimox_gateway`, next to firewall4's
# `inet fw4`, and reads it back as JSON (hence nftables-json); mimoxd drives
# it over a Unix socket as its own unprivileged user. Enable with
# gateway_enabled in /etc/config/mimox.

include $(TOPDIR)/rules.mk

PKG_NAME:=mimox-gateway
PKG_VERSION:=3.1.1
PKG_RELEASE:=20
PKG_LICENSE:=GPL-3.0-only
PKG_LICENSE_FILES:=LICENSE
PKG_MAINTAINER:=MimoX maintainers

MIMOX_SOURCE_DIR ?= $(CURDIR)/../../..

ifndef MIMOX_VENDOR
PKG_BUILD_DEPENDS:=golang/host
endif
PKG_BUILD_PARALLEL:=1
PKG_BUILD_FLAGS:=no-mips16

GO_PKG:=github.com/seweratian/mimox/controlplane
GO_PKG_TAGS:=mimox_openwrt
GO_PKG_BUILD_PKG:=$(GO_PKG)/cmd/mimox-gateway $(GO_PKG)/cmd/mimox-netexec
GO_PKG_LDFLAGS:=-s -w

include $(INCLUDE_DIR)/package.mk
ifdef MIMOX_VENDOR
include $(CURDIR)/../go-offline.mk
else
include $(TOPDIR)/feeds/packages/lang/golang/golang-package.mk
endif

GO_PKG_TARGET_VARS:=$(filter-out CGO_ENABLED=%,$(GO_PKG_TARGET_VARS)) CGO_ENABLED=0

define Package/mimox-gateway
  SECTION:=net
  CATEGORY:=Network
  SUBMENU:=Web Servers/Proxies
  TITLE:=MimoX router gateway takeover (firewall4/nftables)
  URL:=https://github.com/seweratian/mimox
  DEPENDS:=+mimox-controlplane +firewall4 +nftables-json $(GO_ARCH_DEPENDS) @(x86_64||aarch64)
endef

define Package/mimox-gateway/description
  Lets mimoxd redirect LAN and, optionally, router TCP and DNS to the stock
  engine through its own nftables table. SSH and LuCI stay reachable; the
  system firewall is never replaced. Only the small mimox-gateway helper
  runs as root.
endef

define Build/Prepare
	$(INSTALL_DIR) $(PKG_BUILD_DIR)
	$(CP) $(MIMOX_SOURCE_DIR)/controlplane/. $(PKG_BUILD_DIR)/
	$(CP) $(MIMOX_SOURCE_DIR)/LICENSE $(PKG_BUILD_DIR)/
endef

define Package/mimox-gateway/install
	$(call GoPackage/Package/Install/Bin,$(PKG_INSTALL_DIR))
	$(INSTALL_DIR) $(1)/usr/libexec/mimox $(1)/etc/hotplug.d/iface
	$(INSTALL_BIN) $(PKG_INSTALL_DIR)/usr/bin/mimox-gateway $(1)/usr/libexec/mimox/mimox-gateway
	$(INSTALL_BIN) $(PKG_INSTALL_DIR)/usr/bin/mimox-netexec $(1)/usr/libexec/mimox/mimox-netexec
	$(INSTALL_BIN) $(CURDIR)/../files/mimox-gateway-cleanup $(1)/usr/libexec/mimox/gateway-cleanup
	$(INSTALL_DIR) $(1)/usr/share/nftables.d/ruleset-post
	$(INSTALL_DATA) $(CURDIR)/../files/75-mimox-syn.nft $(1)/usr/share/nftables.d/ruleset-post/75-mimox-syn.nft
	$(INSTALL_DIR) $(1)/usr/share/nftables.d/chain-pre/input $(1)/usr/share/nftables.d/chain-pre/forward
	$(INSTALL_DATA) $(CURDIR)/../files/75-mimox-input.nft $(1)/usr/share/nftables.d/chain-pre/input/75-mimox.nft
	$(INSTALL_DATA) $(CURDIR)/../files/75-mimox-forward.nft $(1)/usr/share/nftables.d/chain-pre/forward/75-mimox.nft
	$(INSTALL_DATA) $(CURDIR)/../files/mimox.hotplug $(1)/etc/hotplug.d/iface/95-mimox
endef

# apk can start the control service before replacing the helper. Re-evaluate
# capabilities on the final launcher inode, only for an enabled gateway.
define Package/mimox-gateway/postinst
#!/bin/sh
[ -n "$${IPKG_INSTROOT}" ] && exit 0
if [ "$$(uci -q get mimox.main.enabled)" = 1 ] && [ "$$(uci -q get mimox.main.gateway_enabled)" = 1 ]; then
    if [ -x /usr/libexec/mimox/refresh ]; then
        /usr/libexec/mimox/refresh gateway || exit 1
    else
        /etc/init.d/mimox start || exit 1
    fi
fi
exit 0
endef

# Turning the gateway off restarts the service without the helper, which
# releases the table; the cleanup then removes only a MimoX-marked leftover.
define Package/mimox-gateway/prerm
#!/bin/sh
[ -n "$${IPKG_INSTROOT}" ] && exit 0
[ "$$PKG_UPGRADE" = 1 ] && exit 0
[ "$$1" = upgrade ] && exit 0
if [ "$$(uci -q get mimox.main.gateway_enabled)" = 1 ]; then
	uci set mimox.main.gateway_enabled=0
	uci commit mimox
	/etc/init.d/mimox restart
fi
/usr/libexec/mimox/gateway-cleanup
exit 0
endef

ifndef MIMOX_VENDOR
$(eval $(call GoBinPackage,mimox-gateway))
endif
$(eval $(call BuildPackage,mimox-gateway))
