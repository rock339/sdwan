#!/usr/bin/env bash
# 无需 root 的本地冒烟：构建 → 启动 control（含管理 REST）→ 写入区域表 → 启动 relay。
# 说明：agent 需要 TUN 设备，非 root 环境无法启动，见 scripts/e2e-netns.sh。
set -euo pipefail

cd "$(dirname "$0")/.."

work="$(mktemp -d)"
trap 'kill ${CTRL_PID:-0} ${RELAY_PID:-0} 2>/dev/null || true; rm -rf "$work"' EXIT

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

CTRL_LISTEN="127.0.0.1:$(pick_port)"
ADMIN_LISTEN="127.0.0.1:$(pick_port)"
RELAY_LISTEN="127.0.0.1:$(pick_port)"

echo "== build =="
mkdir -p bin
go build -trimpath -o bin/ ./cmd/...
echo "built: $(ls bin | tr '\n' ' ')"

cd "$work"
echo "== control =="
"$OLDPWD/bin/control" --listen "$CTRL_LISTEN" --admin-listen "$ADMIN_LISTEN" \
	--storage "$work/sdwan.db" --token-key "$work/token.key" \
	--web-root "$OLDPWD/web" >"$work/control.log" 2>&1 &
CTRL_PID=$!

for _ in $(seq 1 50); do
	curl --noproxy '*' -fsS "http://$ADMIN_LISTEN/relay-regions" >/dev/null 2>&1 && break
	sleep 0.1
done

echo "-- PUT /relay-regions"
code=$(curl --noproxy '*' -sS -o /dev/null -w '%{http_code}' -X PUT \
	-d '{"id":1,"name":"home","hosts":["'"$RELAY_LISTEN"'"]}' \
	"http://$ADMIN_LISTEN/relay-regions")
echo "HTTP $code"

echo "-- GET /relay-regions"
curl --noproxy '*' -sS "http://$ADMIN_LISTEN/relay-regions"
echo

echo "== relay =="
"$OLDPWD/bin/relay" --listen "$RELAY_LISTEN" --region 1 \
	--token-pub "$work/token.key.pub" >"$work/relay.log" 2>&1 &
RELAY_PID=$!
sleep 0.3
cat "$work/relay.log"

echo "-- relay TCP reachable"
if (exec 3<>"/dev/tcp/127.0.0.1/${RELAY_LISTEN##*:}"; exec 3<&-); then
	echo "OK"
else
	echo "FAIL: relay 未监听"
	exit 1
fi

echo "-- 控制台页面"
if curl --noproxy '*' -fsS "http://$ADMIN_LISTEN/" | grep -q "sdwan 控制台"; then
	echo "OK"
else
	echo "FAIL: 控制台静态页不可用"
	exit 1
fi

echo "-- 指标端点"
curl --noproxy '*' -fsS "http://$ADMIN_LISTEN/metrics" | head -6

echo "-- 设备接口"
curl --noproxy '*' -fsS "http://$ADMIN_LISTEN/devices?net=1"
echo

echo "-- control log"
cat "$work/control.log"
echo "SMOKE_OK"
