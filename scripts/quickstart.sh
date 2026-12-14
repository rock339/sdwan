#!/usr/bin/env bash
# 一键启动单机控制面：构建 control → 初始化 SQLite → 打印控制台地址。
#
# 用法：
#   ./scripts/quickstart.sh                 # 首次打开控制台完成管理员初始化
#   SDWAN_ADMIN_PASSWORD=... ./scripts/quickstart.sh   # 非交互创建管理员（CI/自动化）
#   PORT=9090 DATA_DIR=/var/lib/sdwan ./scripts/quickstart.sh
set -euo pipefail

cd "$(dirname "$0")/.."

PORT="${PORT:-8080}"
CTRL_PORT="${CTRL_PORT:-8443}"
DATA_DIR="${DATA_DIR:-./data}"
ADMIN_USER="${SDWAN_ADMIN_USER:-admin}"
ADMIN_PASSWORD="${SDWAN_ADMIN_PASSWORD:-}"

mkdir -p bin "$DATA_DIR"

echo "== build control =="
go build -trimpath -o bin/control ./cmd/control

args=(
	--listen "127.0.0.1:${CTRL_PORT}"
	--admin-listen "127.0.0.1:${PORT}"
	--storage "${DATA_DIR}/sdwan.db"
	--token-key "${DATA_DIR}/token.key"
)
if [ -n "$ADMIN_PASSWORD" ]; then
	args+=(--admin-user "$ADMIN_USER" --admin-password "$ADMIN_PASSWORD")
	echo "== 管理员将自动创建：${ADMIN_USER} =="
else
	echo "== 首次启动：打开 http://127.0.0.1:${PORT}/ 创建管理员 =="
fi

echo "== control 控制台：http://127.0.0.1:${PORT}/ =="
echo "== 控制通道（agent）：ws://127.0.0.1:${CTRL_PORT} =="
echo "== 数据目录：${DATA_DIR}（Ctrl-C 退出） =="
exec ./bin/control "${args[@]}" "$@"
