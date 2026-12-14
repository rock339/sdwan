#!/usr/bin/env bash
# 可重复吞吐基准：密码学/帧微基准 + 单 peer 直连端到端基准。
# 用法：./scripts/bench.sh            # 打印数据与门槛对照
#       STRICT=1 ./scripts/bench.sh   # 低于门槛时非零退出
set -euo pipefail

cd "$(dirname "$0")/.."

COUNT="${COUNT:-3}"
BENCHTIME="${BENCHTIME:-2s}"

CRYPTO_FLOOR_MBPS="${CRYPTO_FLOOR_MBPS:-300}"
PIPE_FLOOR_MBPS="${PIPE_FLOOR_MBPS:-120}"

tmp="$(mktemp)"
trap 'rm -f "$tmp"' EXIT

echo "== 密码学/帧（1200B，Seal+Open） =="
go test ./internal/tunnel/ -run '^$' -bench BenchmarkSealOpen \
	-benchtime "$BENCHTIME" -count "$COUNT" -benchmem | tee "$tmp" | grep -E 'Benchmark|cpu:'
crypto_min=$(awk '
	/BenchmarkSealOpen/ {
		for (i = 1; i <= NF; i++) if ($i == "MB/s") { v = $(i-1) + 0; if (min == "" || v < min) min = v }
	}
	END { if (min == "") { print 0 } else { print min } }
' "$tmp")

echo "== 端到端直连（1200B，TUN→加密→loopback UDP→解密→TUN） =="
go test ./internal/agent/ -run '^$' -bench BenchmarkDirectPipeline \
	-benchtime "$BENCHTIME" -count "$COUNT" -benchmem | tee "$tmp" | grep -E 'Benchmark|cpu:'
pipe_min=$(awk '
	/BenchmarkDirectPipeline/ {
		for (i = 1; i <= NF; i++) if ($i == "MB/s") { v = $(i-1) + 0; if (min == "" || v < min) min = v }
	}
	END { if (min == "") { print 0 } else { print min } }
' "$tmp")

printf '\n最低吞吐: 密码学 %s MB/s（门槛 %s）; 端到端 %s MB/s（门槛 %s）\n' \
	"$crypto_min" "$CRYPTO_FLOOR_MBPS" "$pipe_min" "$PIPE_FLOOR_MBPS"

status=0
awk -v v="$crypto_min" -v f="$CRYPTO_FLOOR_MBPS" 'BEGIN { exit !(v < f) }' && status=1
awk -v v="$pipe_min" -v f="$PIPE_FLOOR_MBPS" 'BEGIN { exit !(v < f) }' && status=1

if [ "$status" -ne 0 ]; then
	if [ "${STRICT:-0}" = "1" ]; then
		echo "吞吐低于门槛（STRICT=1）" >&2
		exit 1
	fi
	echo "警告：吞吐低于门槛（非 STRICT 模式不失败）。注意共享 vCPU/负载会显著影响结果"
fi
