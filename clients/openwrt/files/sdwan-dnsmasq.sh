#!/bin/sh
# 把 agent 生成的 hosts 片段接入 dnsmasq，避免与 fw4/LuCI 的配置冲突。
CONF=/tmp/dnsmasq.d/sdwan.conf

apply() {
	domain="$1"
	hosts="$2"
	mkdir -p /tmp/dnsmasq.d
	{
		[ -n "$hosts" ] && echo "addn-hosts=$hosts"
		[ -n "$domain" ] && echo "rebind-domain-ok=/$domain/"
	} >"$CONF"
	/etc/init.d/dnsmasq reload
}

clear() {
	rm -f "$CONF"
	/etc/init.d/dnsmasq reload
}

case "$1" in
apply) apply "$2" "$3" ;;
clear) clear ;;
*) echo "usage: $0 apply <domain> <hosts-file>|clear" >&2; exit 1 ;;
esac
