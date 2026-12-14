#!/usr/bin/env bash
# 真实链路验证（需要 root + /dev/net/tun）：两个 netns 各跑一个 agent，
# 依次验证：直连 → 阻断 UDP 后走中继 → 归属中继全挂后跨区切换。
set -euo pipefail

cd "$(dirname "$0")/.."

if [ "$(id -u)" -ne 0 ]; then
	echo "需要 root 运行：sudo $0" >&2
	exit 1
fi
if [ ! -c /dev/net/tun ]; then
	echo "缺少 /dev/net/tun，请先加载 tun 模块" >&2
	exit 1
fi

WORK="${WORK:-/tmp/sdwan-e2e}"
LOG="$WORK/logs"
NS_A=sdwan-a
NS_B=sdwan-b
HOST_IP=10.200.0.1
A_IP=10.200.0.2
B_IP=10.200.0.3
VNET=10.0.0.0/24

rm -rf "$WORK"
mkdir -p "$LOG" bin
go build -trimpath -o bin/ ./cmd/...

cleanup() {
	kill $(jobs -p) 2>/dev/null || true
	ip netns del "$NS_A" 2>/dev/null || true
	ip netns del "$NS_B" 2>/dev/null || true
	iptables -D FORWARD -j SDWAN_E2E 2>/dev/null || true
	iptables -F SDWAN_E2E 2>/dev/null || true
	iptables -X SDWAN_E2E 2>/dev/null || true
}
trap cleanup EXIT

echo "== 拓扑：A($A_IP) --- veth --- host($HOST_IP) --- veth --- B($B_IP)"
ip netns add "$NS_A"
ip netns add "$NS_B"
ip link add va type veth peer name va-h
ip link set va netns "$NS_A"
ip link add vb type veth peer name vb-h
ip link set vb netns "$NS_B"
ip addr add "$HOST_IP/24" dev va-h
ip addr add "$HOST_IP/24" dev vb-h 2>/dev/null || true
ip link set va-h up
ip link set vb-h up
ip netns exec "$NS_A" ip addr add "$A_IP/24" dev va
ip netns exec "$NS_A" ip link set va up
ip netns exec "$NS_A" ip link set lo up
ip netns exec "$NS_B" ip addr add "$B_IP/24" dev vb
ip netns exec "$NS_B" ip link set vb up
ip netns exec "$NS_B" ip link set lo up

# 允许 veth 转发，并准备用于阻断 UDP 的链。
iptables -N SDWAN_E2E 2>/dev/null || true
iptables -I FORWARD -j SDWAN_E2E

echo "== control"
./bin/control --listen "0.0.0.0:8443" --admin-listen "127.0.0.1:8080" \
	--storage "$WORK/sdwan.db" --token-key "$WORK/token.key" >"$LOG/control.log" 2>&1 &
for _ in $(seq 1 50); do
	curl --noproxy '*' -fsS http://127.0.0.1:8080/relay-regions >/dev/null 2>&1 && break
	sleep 0.1
done
curl --noproxy '*' -sS -X PUT -d '{"id":1,"name":"home","hosts":["'"$HOST_IP"':9443"]}' \
	http://127.0.0.1:8080/relay-regions >/dev/null
curl --noproxy '*' -sS -X PUT -d '{"id":2,"name":"backup","hosts":["'"$HOST_IP"':9444"]}' \
	http://127.0.0.1:8080/relay-regions >/dev/null

echo "== relay 1 (region 1)"
./bin/relay --listen "0.0.0.0:9443" --region 1 --token-pub "$WORK/token.key.pub" >"$LOG/relay1.log" 2>&1 &

echo "== agents"
ip netns exec "$NS_A" ./bin/agent --listen "$A_IP:41641" --control ws://"$HOST_IP":8443 \
	--network 1 --machine-key "$WORK/a-machine.key" --node-key "$WORK/a-node.key" \
	--tun sdwan0 --relay-region 1 >"$LOG/agent-a.log" 2>&1 &
ip netns exec "$NS_B" ./bin/agent --listen "$B_IP:41641" --control ws://"$HOST_IP":8443 \
	--network 1 --machine-key "$WORK/b-machine.key" --node-key "$WORK/b-node.key" \
	--tun sdwan0 --relay-region 1 >"$LOG/agent-b.log" 2>&1 &

ping_via_tunnel() {
	ip netns exec "$NS_A" ping -c 3 -W 1 10.0.0.2 >/dev/null 2>&1
}
wait_ping() {
	for _ in $(seq 1 60); do
		ping_via_tunnel && return 0
		sleep 0.5
	done
	return 1
}

echo "== 场景 1：直连"
if wait_ping; then
	echo "PASS direct"
	ip netns exec "$NS_A" ip route show dev sdwan0 | tee "$LOG/route-a.txt"
else
	echo "FAIL direct: 3s 内无法 ping 通" >&2
	tail -20 "$LOG"/agent-*.log >&2
	exit 1
fi

echo "== 场景 2：阻断 UDP，走中继"
iptables -A SDWAN_E2E -p udp --dport 41641 -j DROP
iptables -A SDWAN_E2E -p udp --sport 41641 -j DROP
# 等探测判失败并切中继（3 次失败 + 一个探测周期 + PING 采样）。
sleep 6
if ping_via_tunnel; then
	echo "PASS relay-fallback"
else
	echo "FAIL relay-fallback" >&2
	tail -20 "$LOG"/agent-*.log >&2
	exit 1
fi

echo "== 场景 3：关闭归属中继，跨区切换"
./bin/relay --listen "0.0.0.0:9444" --region 2 --token-pub "$WORK/token.key.pub" >"$LOG/relay2.log" 2>&1 &
sleep 0.5
pkill -f "bin/relay --listen 0.0.0.0:9443" || true
# 等连接断开 + 选优切换到 region 2。
for _ in $(seq 1 40); do
	grep -q "relay region switch" "$LOG/agent-a.log" && break
	sleep 0.5
done
if ping_via_tunnel; then
	echo "PASS cross-region"
else
	echo "FAIL cross-region" >&2
	tail -20 "$LOG/agent-a.log" >&2
	exit 1
fi

echo "== 日志摘要"
grep -h "relay region switch" "$LOG"/agent-*.log || echo "(未捕获到切换日志，请检查探测节奏)"
echo "E2E_OK (logs: $LOG)"
