#!/usr/bin/env bash
# 一键 demo：构建并跑两个 netns 的完整链路（需要 root）。
set -euo pipefail
cd "$(dirname "$0")/.."
exec ./scripts/e2e-netns.sh "$@"
