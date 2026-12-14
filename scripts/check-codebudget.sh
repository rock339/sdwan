#!/usr/bin/env bash
# 代码量预算检查：非测试、非空行、非注释的 Go 代码行数不得超过预算。
# 预算口径与理由见 docs/performance-budget.md。
set -euo pipefail

cd "$(dirname "$0")/.."

declare -A BUDGET=(
	[internal/tunnel]=1200
	[internal/control]=3000
	[internal/path]=700
	[internal/agent]=1350
	[internal/store]=1000
	[internal/platform]=500
	[internal/netmap]=260
	[internal/relay]=520
	[internal/token]=120
	# 控制台账户：密码哈希、令牌与用户名策略（新增，独立于数据面）。
	[internal/auth]=320
	[internal/proto]=80
	[internal/acl]=160
	[internal/dns]=120
	[internal/compat]=40
	[internal/control/policy]=40
	[cmd/agent]=170
	[cmd/control]=250
	[cmd/relay]=90
	# 移动端桥接层（gomobile bind 目标）：只做 TUN/状态/密钥适配，协议选路仍复用 internal/agent。
	[clients/bridge]=780
	# 密码找回邮件发送器（默认日志 / SMTP）。
	[internal/mail]=140
)
TOTAL_BUDGET=10400

count_dir() {
	local dir=$1
	[ -d "$dir" ] || {
		echo 0
		return
	}
	find "$dir" -name '*.go' ! -name '*_test.go' -print0 |
		xargs -0 -r awk '
			{ line=$0; sub(/^[ \t]+/, "", line) }
			line == "" { next }
			inblock { if (index(line, "*/") > 0) inblock = 0; next }
			substr(line, 1, 2) == "/*" { if (index(line, "*/") == 0) inblock = 1; next }
			substr(line, 1, 2) == "//" { next }
			{ n++ }
			END { print n + 0 }
		' | awk '{ s += $1 } END { print s + 0 }'
}

printf '%-24s %8s %8s %s\n' "包" "代码行" "预算" "状态"
total=0
failed=0
for dir in "${!BUDGET[@]}"; do
	n=$(count_dir "$dir")
	total=$((total + n))
	status="OK"
	if [ "$n" -gt "${BUDGET[$dir]}" ]; then
		status="超预算"
		failed=1
	fi
	printf '%-24s %8d %8d %s\n' "$dir" "$n" "${BUDGET[$dir]}" "$status"
done

status="OK"
if [ "$total" -gt "$TOTAL_BUDGET" ]; then
	status="超预算"
	failed=1
fi
printf '%-24s %8d %8d %s\n' "合计" "$total" "$TOTAL_BUDGET" "$status"

if [ "$failed" -ne 0 ]; then
	echo "代码量预算超限：请拆分/精简，或按流程上调预算并记录理由" >&2
	exit 1
fi
echo "代码量预算检查通过"
