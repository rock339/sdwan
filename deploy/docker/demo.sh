#!/usr/bin/env bash
# 一键 demo：起 compose、等两端在线、A ping B、打印指标。
set -euo pipefail
cd "$(dirname "$0")"

docker compose up -d --build

echo "== 等待两节点在线 =="
for _ in $(seq 1 60); do
	n=$(curl -fsS -H 'Authorization: Bearer demo-token' http://127.0.0.1:8080/devices?net=1 2>/dev/null \
		| grep -o '"online":true' | wc -l || true)
	[ "$n" -ge 2 ] && break
	sleep 1
done
curl -sS -H 'Authorization: Bearer demo-token' http://127.0.0.1:8080/devices?net=1
echo

echo "== A ping B（虚拟地址 10.0.0.2）=="
docker compose exec -T agent-a ping -c 3 10.0.0.2

echo "== agent-a 指标 =="
docker compose exec -T agent-a curl -sS http://127.0.0.1:9101/metrics

echo "== 停止（保留卷）=="
docker compose down
