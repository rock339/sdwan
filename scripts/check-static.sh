#!/usr/bin/env bash
# 静态校验：shell 语法 + YAML 结构（compose 与 workflow）。
# 无 PyYAML 时退回 docker compose config；两者都没有则明确 SKIP（不视为通过）。
set -euo pipefail

cd "$(dirname "$0")/.."

fail=0

echo "== shell 语法 =="
while IFS= read -r -d '' f; do
	if ! bash -n "$f"; then
		echo "FAIL bash -n: $f" >&2
		fail=1
	else
		echo "ok  $f"
	fi
done < <(find scripts deploy -name '*.sh' -print0)

# OpenWrt 脚本按 POSIX sh 校验
while IFS= read -r -d '' f; do
	if ! sh -n "$f"; then
		echo "FAIL sh -n: $f" >&2
		fail=1
	else
		echo "ok  $f"
	fi
done < <(find clients/openwrt \( -name '*.sh' -o -name 'sdwan.init' \) -print0 2>/dev/null)

echo "== YAML 结构 =="
PYTHON="${PYYAML_PY:-}"
if [ -z "$PYTHON" ]; then
	for cand in python3 python; do
		if command -v "$cand" >/dev/null 2>&1 && "$cand" -c 'import yaml' >/dev/null 2>&1; then
			PYTHON="$cand"
			break
		fi
	done
fi

if [ -n "$PYTHON" ]; then
	"$PYTHON" - <<'PY'
import sys, yaml

checks = [
    ("deploy/docker/docker-compose.yml", lambda d: {"control", "relay", "agent-a", "agent-b"} <= set(d.get("services", {}))),
    (".github/workflows/ci.yml", lambda d: bool(d.get("jobs")) and {"build", "lint", "cross"} <= set(d.get("jobs", {}))),
]
bad = 0
for path, check in checks:
    try:
        with open(path, encoding="utf-8") as fh:
            doc = yaml.safe_load(fh)
    except Exception as exc:  # noqa: BLE001
        print(f"FAIL {path}: {exc}")
        bad = 1
        continue
    if not isinstance(doc, dict) or not check(doc):
        print(f"FAIL {path}: 结构不符合预期")
        bad = 1
        continue
    print(f"ok  {path}")
sys.exit(1 if bad else 0)
PY
	if [ $? -ne 0 ]; then
		fail=1
	fi
elif command -v docker >/dev/null 2>&1 && docker compose version >/dev/null 2>&1; then
	docker compose -f deploy/docker/docker-compose.yml config -q && echo "ok  compose (docker config)"
	echo "SKIP workflow YAML（无 PyYAML）"
else
	echo "SKIP YAML 校验：既无 PyYAML 也无 docker（CI 会安装 pyyaml）"
fi

if [ "$fail" -ne 0 ]; then
	echo "静态校验失败" >&2
	exit 1
fi
echo "静态校验通过"
