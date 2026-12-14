# OpenWrt 打包模板（未在本仓库环境验证，需 OpenWrt SDK 22.03/23.05/24.10）。
include $(TOPDIR)/rules.mk
include $(INCLUDE_DIR)/package.mk
include $(INCLUDE_DIR)/golang.mk

PKG_NAME:=sdwan
PKG_VERSION:=0.1.0
PKG_RELEASE:=1
PKG_LICENSE:=GPL-3.0
PKG_MAINTAINER:=sdwan team

GO_PKG:=sdwan
GO_PKG_BUILD_PKG:=sdwan/cmd/agent sdwan/cmd/relay
GO_PKG_INSTALL_ALL:=1
GO_PKG_LDFLAGS_X:=sdwan/internal/version.Version=$(PKG_VERSION)-$(PKG_RELEASE)

define Package/$(PKG_NAME)
  SECTION:=net
  CATEGORY:=Network
  TITLE:=SD-WAN agent and relay
  DEPENDS:=+kmod-tun +nftables +ip-full
endef

define Package/$(PKG_NAME)/description
 自研组网工具：agent（数据面）与 relay（区域中继）。
endef

define Package/$(PKG_NAME)/conffiles
/etc/config/sdwan
endef

define Package/$(PKG_NAME)/install
	$(INSTALL_DIR) $(1)/usr/sbin $(1)/etc/init.d $(1)/etc/config $(1)/usr/lib/sdwan
	$(INSTALL_BIN) $(GO_PKG_BUILD_DIR)/bin/agent $(1)/usr/sbin/sdwan-agent
	$(INSTALL_BIN) $(GO_PKG_BUILD_DIR)/bin/relay $(1)/usr/sbin/sdwan-relay
	$(INSTALL_BIN) ./files/sdwan.init $(1)/etc/init.d/sdwan
	$(INSTALL_CONF) ./files/sdwan.config $(1)/etc/config/sdwan
	$(INSTALL_BIN) ./files/sdwan-nft.sh $(1)/usr/lib/sdwan/nft.sh
	$(INSTALL_BIN) ./files/sdwan-dnsmasq.sh $(1)/usr/lib/sdwan/dnsmasq.sh
endef

define Package/$(PKG_NAME)/postinst
#!/bin/sh
[ -n "$${IPKG_INSTROOT}" ] || /etc/init.d/sdwan enable
endef

define Package/$(PKG_NAME)/prerm
#!/bin/sh
[ -n "$${IPKG_INSTROOT}" ] || /etc/init.d/sdwan stop
endef

$(eval $(call BuildPackage,$(PKG_NAME)))
