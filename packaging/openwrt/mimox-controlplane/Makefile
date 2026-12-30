# SPDX-License-Identifier: GPL-3.0-only
#
# MimoX device control service (mimoxd) and CLI (mimoxctl), built with the
# OpenWrt SDK's golang feed from this repository's controlplane/ module.
# First supported targets: x86_64 and aarch64 (arm64). The stock mihomo and
# Xray engines come from their own packages or files; see /etc/config/mimox.

include $(TOPDIR)/rules.mk

PKG_NAME:=mimox-controlplane
PKG_VERSION:=3.1.1
PKG_RELEASE:=5
PKG_LICENSE:=GPL-3.0-only
PKG_LICENSE_FILES:=LICENSE
PKG_MAINTAINER:=MimoX maintainers

# The repository checkout that holds controlplane/ (override for an
# out-of-tree feed).
MIMOX_SOURCE_DIR ?= $(CURDIR)/../../..

ifndef MIMOX_VENDOR
PKG_BUILD_DEPENDS:=golang/host
endif
PKG_BUILD_PARALLEL:=1
PKG_BUILD_FLAGS:=no-mips16

GO_PKG:=github.com/seweratian/mimox/controlplane
GO_PKG_BUILD_PKG:=$(GO_PKG)/cmd/mimoxd $(GO_PKG)/cmd/mimoxctl
GO_PKG_TAGS:=mimox_openwrt
GO_PKG_LDFLAGS:=-s -w

include $(INCLUDE_DIR)/package.mk
ifdef MIMOX_VENDOR
include $(CURDIR)/../go-offline.mk
else
include $(TOPDIR)/feeds/packages/lang/golang/golang-package.mk
endif

# Pure Go: SQLite is modernc.org/sqlite, so no libc ABI coupling.
GO_PKG_TARGET_VARS:=$(filter-out CGO_ENABLED=%,$(GO_PKG_TARGET_VARS)) CGO_ENABLED=0

define Package/mimox-controlplane
  SECTION:=net
  CATEGORY:=Network
  SUBMENU:=Web Servers/Proxies
  TITLE:=MimoX device control service and CLI
  URL:=https://github.com/seweratian/mimox
  DEPENDS:=$(GO_ARCH_DEPENDS) @(x86_64||aarch64)
  USERID:=mimox=4269:mimox=4269
endef

define Package/mimox-controlplane/description
  Runs MimoX on the router without a desktop: profiles, subscription refresh,
  plan compilation, sessions, backups and recovery, driving the stock mihomo
  and Xray engines. Managed by procd; configured by /etc/config/mimox.
endef

# Only the start parameters. The private data directory (with the live
# SQLite catalog) is not a conffile; back it up with mimoxctl before an
# upgrade.
define Package/mimox-controlplane/conffiles
/etc/config/mimox
endef

define Build/Prepare
	$(INSTALL_DIR) $(PKG_BUILD_DIR)
	$(CP) $(MIMOX_SOURCE_DIR)/controlplane/. $(PKG_BUILD_DIR)/
	$(CP) $(MIMOX_SOURCE_DIR)/LICENSE $(PKG_BUILD_DIR)/
endef

define Package/mimox-controlplane/install
	$(call GoPackage/Package/Install/Bin,$(PKG_INSTALL_DIR))
	$(INSTALL_DIR) $(1)/usr/bin $(1)/etc/config $(1)/etc/init.d
	$(INSTALL_BIN) $(PKG_INSTALL_DIR)/usr/bin/mimoxd $(1)/usr/bin/
	$(INSTALL_BIN) $(PKG_INSTALL_DIR)/usr/bin/mimoxctl $(1)/usr/bin/
	$(INSTALL_CONF) $(CURDIR)/../files/mimox.config $(1)/etc/config/mimox
	$(INSTALL_DIR) $(1)/usr/libexec/mimox
	$(INSTALL_BIN) $(CURDIR)/../files/mimox.init $(1)/etc/init.d/mimox
endef

# The service starts only once the admin sets enabled=1 in UCI.
define Package/mimox-controlplane/postinst
#!/bin/sh
[ -n "$${IPKG_INSTROOT}" ] && exit 0
/etc/init.d/mimox enable
# apk post-upgrade can leave procd supervising the previous executable.
# Reopen the service only when an installed executable was replaced.
for pid in $$(pidof mimoxd); do
    if [ "$$(readlink /proc/$$pid/exe)" = "/usr/bin/mimoxd (deleted)" ]; then
        /etc/init.d/mimox restart || exit 1
        break
    fi
done
exit 0
endef

# Stopping lets mimoxd release the gateway and engines it owns. The data
# directory stays: it holds the user's profiles.
define Package/mimox-controlplane/prerm
#!/bin/sh
[ -n "$${IPKG_INSTROOT}" ] && exit 0
/etc/init.d/mimox stop
/etc/init.d/mimox disable
exit 0
endef

ifndef MIMOX_VENDOR
$(eval $(call GoBinPackage,mimox-controlplane))
endif
$(eval $(call BuildPackage,mimox-controlplane))
