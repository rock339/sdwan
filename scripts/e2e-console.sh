#!/usr/bin/env bash
# 真实浏览器 E2E：构建 control → 临时 SQLite 启动 → Playwright（Chromium）跑主链路与失败用例。
#
# 依赖：Node 18+、Chromium（系统包或 CHROMIUM_PATH 指定）、已完成 web/npm install。
# 用法：./scripts/e2e-console.sh [playwright 参数...]
set -euo pipefail

cd "$(dirname "$0")/.."

pick_port() {
	for _ in $(seq 1 50); do
		p=$((20000 + RANDOM % 20000))
		if ! (exec 3<>"/dev/tcp/127.0.0.1/$p") 2>/dev/null; then
			echo "$p"
			return 0
		fi
	done
	echo "无法找到空闲端口" >&2
	return 1
}

PORT="${E2E_PORT:-$(pick_port)}"
CTRL_PORT="${E2E_CTRL_PORT:-$(pick_port)}"
WORK="$(mktemp -d)"
BIN="$WORK/control"

cleanup() {
	kill "${CTRL_PID:-0}" 2>/dev/null || true
}
trap cleanup EXIT

echo "== build control =="
go build -trimpath -o "$BIN" ./cmd/control

echo "== start control (temp data=$WORK) =="
"$BIN" --listen "127.0.0.1:${CTRL_PORT}" --admin-listen "127.0.0.1:${PORT}" \
	--storage "$WORK/sdwan.db" --token-key "$WORK/token.key" >"$WORK/control.log" 2>&1 &
CTRL_PID=$!

ready=0
for _ in $(seq 1 100); do
	if curl -fsS "http://127.0.0.1:${PORT}/api/v1/setup/status" >/dev/null 2>&1; then
		ready=1
		break
	fi
	sleep 0.1
done
if [ "$ready" != "1" ]; then
	echo "control 未能就绪：" >&2
	cat "$WORK/control.log" >&2
	exit 1
fi

CHROMIUM="${CHROMIUM_PATH:-}"
if [ -z "$CHROMIUM" ]; then
	for candidate in /opt/google/chrome/chrome /usr/bin/chromium /usr/bin/chromium-browser /usr/bin/google-chrome /usr/local/bin/chromium; do
		if [ -x "$candidate" ]; then
			CHROMIUM="$candidate"
			break
		fi
	done
fi
if [ -z "$CHROMIUM" ]; then
	echo "未找到 Chromium：安装 chromium 或设置 CHROMIUM_PATH" >&2
	exit 1
fi

cd web
if [ ! -d node_modules/@playwright/test ]; then
	echo "缺少 @playwright/test：先在 web/ 执行 npm install" >&2
	exit 1
fi

echo "== playwright (chromium=$CHROMIUM, base=http://127.0.0.1:${PORT}) =="
E2E_BASE_URL="http://127.0.0.1:${PORT}" CHROMIUM_PATH="$CHROMIUM" \
	npx playwright test "$@"
