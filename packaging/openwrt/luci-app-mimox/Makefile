# SPDX-License-Identifier: GPL-3.0-only
#
# LuCI page and rpcd bridge for MimoX. The browser calls ubus methods that
# rpcd authorizes per ACL group; the bridge runs fixed mimoxctl commands
# against the daemon's private socket.

include $(TOPDIR)/rules.mk

PKG_NAME:=luci-app-mimox
PKG_VERSION:=1.0.15
PKG_RELEASE:=1
PKG_LICENSE:=GPL-3.0-only
PKG_MAINTAINER:=MimoX maintainers

include $(INCLUDE_DIR)/package.mk

define Package/luci-app-mimox
  SECTION:=luci
  CATEGORY:=LuCI
  SUBMENU:=3. Applications
  TITLE:=LuCI support for MimoX
  DEPENDS:=+mimox-controlplane +luci-base +rpcd
  PKGARCH:=all
endef

define Build/Compile
endef

define Package/luci-app-mimox/install
	$(INSTALL_DIR) $(1)/usr/libexec/rpcd $(1)/usr/share/rpcd/acl.d $(1)/usr/share/luci/menu.d
	$(INSTALL_DIR) $(1)/www/luci-static/resources/view/mimox
	$(INSTALL_BIN) $(CURDIR)/../files/mimox.rpcd $(1)/usr/libexec/rpcd/mimox
	$(INSTALL_DATA) $(CURDIR)/../files/luci-app-mimox.json $(1)/usr/share/rpcd/acl.d/luci-app-mimox.json
	$(INSTALL_DATA) $(CURDIR)/../files/luci-menu.json $(1)/usr/share/luci/menu.d/luci-app-mimox.json
	$(INSTALL_DATA) $(CURDIR)/../files/luci-status.js $(1)/www/luci-static/resources/view/mimox/status.js
endef

define Package/luci-app-mimox/postinst
#!/bin/sh
[ -n "$${IPKG_INSTROOT}" ] || /etc/init.d/rpcd reload
exit 0
endef

# Removes only what the bridge created: the exported backup file.
define Package/luci-app-mimox/postrm
#!/bin/sh
[ -n "$${IPKG_INSTROOT}" ] && exit 0
/etc/init.d/rpcd reload
rm -f /tmp/mimox-backup/backup.mimoxbak
rmdir /tmp/mimox-backup 2>/dev/null
exit 0
endef

$(eval $(call BuildPackage,luci-app-mimox))
