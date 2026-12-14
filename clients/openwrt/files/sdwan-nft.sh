#!/bin/sh
# 中继入站规则放独立 nft 表：fw4 reload 不会 flush，删除时整表移除。
TABLE=sdwan

apply() {
	port="${1##*:}"
	nft delete table inet "$TABLE" 2>/dev/null || true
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

clear() {
	nft delete table inet "$TABLE" 2>/dev/null || true
}

case "$1" in
apply) apply "$2" ;;
clear) clear ;;
*) echo "usage: $0 apply <listen>|clear" >&2; exit 1 ;;
esac
