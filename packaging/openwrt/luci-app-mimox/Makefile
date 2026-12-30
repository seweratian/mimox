# SPDX-License-Identifier: GPL-3.0-only
#
# LuCI page and rpcd bridge for MimoX. The browser calls ubus methods that
# rpcd authorizes per ACL group; the bridge runs fixed mimoxctl commands
# against the daemon's private socket.

include $(TOPDIR)/rules.mk

PKG_NAME:=luci-app-mimox
PKG_VERSION:=3.1.1
PKG_RELEASE:=20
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
	$(INSTALL_DATA) $(CURDIR)/../files/luci-common.js $(1)/www/luci-static/resources/view/mimox/common.js
	$(INSTALL_DATA) $(CURDIR)/../files/luci-qr.js $(1)/www/luci-static/resources/view/mimox/qr.js
	$(INSTALL_DATA) $(CURDIR)/../files/luci-formats.js $(1)/www/luci-static/resources/view/mimox/formats.js
	$(INSTALL_DATA) $(CURDIR)/../files/luci-workspace.js $(1)/www/luci-static/resources/view/mimox/workspace.js
	$(INSTALL_DATA) $(CURDIR)/../files/luci-panel.js $(1)/www/luci-static/resources/view/mimox/panel.js
	$(INSTALL_DATA) $(CURDIR)/../files/luci-globe.js $(1)/www/luci-static/resources/view/mimox/globe.js
	$(INSTALL_DATA) $(CURDIR)/../files/luci-earth.js $(1)/www/luci-static/resources/view/mimox/earth.js
	$(INSTALL_DATA) $(CURDIR)/../files/luci-mimox.css $(1)/www/luci-static/resources/view/mimox/mimox.css
	$(INSTALL_DATA) $(CURDIR)/../files/luci-panel.css $(1)/www/luci-static/resources/view/mimox/panel.css
endef

define Package/luci-app-mimox/postinst
#!/bin/sh
[ -n "$${IPKG_INSTROOT}" ] || /etc/init.d/rpcd reload
exit 0
endef

# Removes only what the bridge created: the staged backup files and
# their directory, and only while both directories are real, root-owned ones.
define Package/luci-app-mimox/postrm
#!/bin/sh
[ -n "$${IPKG_INSTROOT}" ] && exit 0
/etc/init.d/rpcd reload
run=/var/run/mimox
backup=$$run/backup
root_owned() { [ -d "$$1" ] && [ ! -L "$$1" ] && [ "$$(ls -ldn "$$1" | awk '{print $$3}')" = 0 ]; }
if root_owned "$$run" && root_owned "$$backup"; then
	rm -f "$$backup"/transfer.*
	rmdir "$$backup" 2>/dev/null
fi
exit 0
endef

$(eval $(call BuildPackage,luci-app-mimox))
