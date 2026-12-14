#!/bin/sh
# 独立 nft 表：中继入站限速 + TUN 出方向 MSS 钳制，fw4 reload 不会 flush。
TABLE=sdwan

apply() {
	port="${1##*:}"
	cat <<RULE | nft -f -
table inet $TABLE {
	chain input {
		type filter hook input priority -10; policy accept;
		tcp dport $port ct state new limit rate 50/second accept comment "sdwan relay"
		tcp dport $port ct state new drop
	}
}
RULE
}

mss() {
	iface="$1"
	size="$2"
	cat <<RULE | nft -f -
table inet $TABLE {
	chain postrouting {
		type filter hook postrouting priority mangle; policy accept;
		oifname "$iface" tcp flags syn tcp option maxseg size set $size
	}
}
RULE
}

clear() {
	nft delete table inet "$TABLE" 2>/dev/null || true
}

case "$1" in
apply) apply "$2" ;;
mss) mss "$2" "$3" ;;
clear) clear ;;
*) echo "usage: $0 apply <listen>|mss <iface> <size>|clear" >&2; exit 1 ;;
esac
