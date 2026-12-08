# SPDX-License-Identifier: GPL-3.0-only
#
# Router gateway takeover for MimoX. mimoxd owns exactly one nftables table,
# `inet mimox_gateway`, next to firewall4's `inet fw4`, and reads it back as
# JSON (hence nftables-json). Enable with gateway_enabled in /etc/config/mimox.

include $(TOPDIR)/rules.mk

PKG_NAME:=mimox-gateway
PKG_VERSION:=1.0.15
PKG_RELEASE:=1
PKG_LICENSE:=GPL-3.0-only
PKG_MAINTAINER:=MimoX maintainers

include $(INCLUDE_DIR)/package.mk

define Package/mimox-gateway
  SECTION:=net
  CATEGORY:=Network
  SUBMENU:=Web Servers/Proxies
  TITLE:=MimoX router gateway takeover (firewall4/nftables)
  DEPENDS:=+mimox-controlplane +firewall4 +nftables-json
  PKGARCH:=all
endef

define Package/mimox-gateway/description
  Lets mimoxd redirect LAN and, optionally, router TCP and DNS to the stock
  engine through its own nftables table. SSH and LuCI stay reachable; the
  system firewall is never replaced.
endef

define Build/Compile
endef

define Package/mimox-gateway/install
	$(INSTALL_DIR) $(1)/usr/libexec/mimox
	$(INSTALL_BIN) $(CURDIR)/../files/mimox-gateway-cleanup $(1)/usr/libexec/mimox/gateway-cleanup
endef

# Turning the gateway off restarts mimoxd in capture mode none, which
# releases the table; the cleanup then removes only a MimoX-marked leftover.
define Package/mimox-gateway/prerm
#!/bin/sh
[ -n "$${IPKG_INSTROOT}" ] && exit 0
if [ "$$(uci -q get mimox.main.gateway_enabled)" = 1 ]; then
	uci set mimox.main.gateway_enabled=0
	uci commit mimox
	/etc/init.d/mimox restart
fi
/usr/libexec/mimox/gateway-cleanup
exit 0
endef

$(eval $(call BuildPackage,mimox-gateway))
