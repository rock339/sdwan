#!/usr/bin/env bash
# 用 release 产物组装 OpenWrt ipk（本仓库环境未安装 OpenWrt SDK，仅做格式组装与校验）。
set -euo pipefail

cd "$(dirname "$0")/.."

ARCH="${ARCH:-mips_24kc}"          # 按目标 SDK 的架构名调整（mips_24kc / mipsel_24kc ...）
TARGET="${TARGET:-linux-mipsle}"   # 从 dist 选择对应产物目录
VERSION="${VERSION:-$(git describe --tags --always --dirty 2>/dev/null || echo dev)}"
SRC="dist/sdwan-${VERSION}/${TARGET}"

if [ ! -d "$SRC" ]; then
	echo "缺少 $SRC，请先运行 ./scripts/release.sh" >&2
	exit 1
fi

WORK="$(mktemp -d)"
trap 'rm -rf "$WORK"' EXIT

mkdir -p "$WORK/data/usr/sbin" "$WORK/data/etc/init.d" "$WORK/data/etc/config" "$WORK/data/usr/lib/sdwan" "$WORK/control"
install -m 0755 "$SRC/agent" "$WORK/data/usr/sbin/sdwan-agent"
install -m 0755 "$SRC/relay" "$WORK/data/usr/sbin/sdwan-relay"
install -m 0755 clients/openwrt/files/sdwan.init "$WORK/data/etc/init.d/sdwan"
install -m 0644 clients/openwrt/files/sdwan.config "$WORK/data/etc/config/sdwan"
install -m 0755 clients/openwrt/files/sdwan-nft.sh "$WORK/data/usr/lib/sdwan/nft.sh"
install -m 0755 clients/openwrt/files/sdwan-dnsmasq.sh "$WORK/data/usr/lib/sdwan/dnsmasq.sh"

size=$(du -sk "$WORK/data" | awk '{print $1}')
cat >"$WORK/control/control" <<CTRL
Package: sdwan
Version: ${VERSION}-1
Architecture: ${ARCH}
Maintainer: sdwan team
Section: net
Priority: optional
Depends: kmod-tun, nftables
Installed-Size: ${size}
Description: SD-WAN agent and relay (self-hosted)
CTRL

cat >"$WORK/control/postinst" <<'SH'
#!/bin/sh
[ -n "${IPKG_INSTROOT}" ] || {
	echo "sdwan: 请把控制面 token.key.pub 放到 /etc/sdwan/token.key.pub，并在 /etc/config/sdwan 中启用"
	/etc/init.d/sdwan enable
}
SH
cat >"$WORK/control/prerm" <<'SH'
#!/bin/sh
[ -n "${IPKG_INSTROOT}" ] || /etc/init.d/sdwan stop
SH
chmod +x "$WORK/control/postinst" "$WORK/control/prerm"

( cd "$WORK/data" && tar -czf "$WORK/data.tar.gz" . )
( cd "$WORK/control" && tar -czf "$WORK/control.tar.gz" . )
printf '2.0\n' >"$WORK/debian-binary"

mkdir -p dist
out="$PWD/dist/sdwan_${VERSION}-1_${ARCH}.ipk"
if command -v ar >/dev/null 2>&1; then
	( cd "$WORK" && ar r "$out" debian-binary control.tar.gz data.tar.gz >/dev/null )
else
	( cd "$WORK" && tar -czf "$out" debian-binary control.tar.gz data.tar.gz )
	echo "警告：缺少 ar，已输出 tar.gz 形式的 .ipk（opkg 可能不接受）；安装 binutils 后重试" >&2
fi

echo "built: $out"
sha256sum "$out"
