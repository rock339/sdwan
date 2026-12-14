#!/usr/bin/env bash
# 校验内部包的依赖方向（对应《组网工具实现拆解》§2.4），违反即非零退出。
set -euo pipefail

cd "$(dirname "$0")/.."

# 每个 internal 包允许直接依赖的 sdwan 包，空格分隔。
allowed_deps() {
	case "$1" in
	sdwan/internal/proto) echo "" ;;
	sdwan/internal/metrics) echo "" ;;
	sdwan/internal/platform) echo "sdwan/internal/proto" ;;
	sdwan/internal/tunnel) echo "sdwan/internal/proto" ;;
	sdwan/internal/path) echo "sdwan/internal/proto" ;;
	sdwan/internal/netmap) echo "sdwan/internal/proto" ;;
	sdwan/internal/acl) echo "sdwan/internal/proto" ;;
	sdwan/internal/dns) echo "sdwan/internal/proto" ;;
	sdwan/internal/relay) echo "sdwan/internal/proto" ;;
	sdwan/internal/token) echo "sdwan/internal/proto" ;;
	sdwan/internal/store) echo "sdwan/internal/proto" ;;
	sdwan/internal/store/sqlite) echo "sdwan/internal/proto sdwan/internal/store" ;;
	sdwan/internal/control) echo "sdwan/internal/proto sdwan/internal/netmap sdwan/internal/store sdwan/internal/token sdwan/internal/metrics sdwan/internal/auth sdwan/internal/mail" ;;
	sdwan/internal/control/policy) echo "sdwan/internal/proto" ;;
	sdwan/internal/compat) echo "sdwan/internal/proto" ;;
	sdwan/internal/agent)
		echo "sdwan/internal/proto sdwan/internal/platform sdwan/internal/tunnel sdwan/internal/path sdwan/internal/netmap sdwan/internal/acl sdwan/internal/dns sdwan/internal/control sdwan/internal/control/policy sdwan/internal/relay sdwan/internal/token sdwan/internal/store sdwan/internal/metrics"
		;;
	*)
		# 未登记的 internal 包默认只允许依赖 proto，新增依赖前先在此登记。
		echo "sdwan/internal/proto"
		;;
	esac
}

list_file="$(mktemp)"
trap 'rm -f "$list_file"' EXIT

go list -f '{{.ImportPath}}{{range .Imports}} {{.}}{{end}}' ./... >"$list_file"

status=0
while IFS= read -r line; do
	[ -z "$line" ] && continue
	pkg="${line%% *}"
	deps=""
	[ "$pkg" != "$line" ] && deps="${line#* }"

	case "$pkg" in
	sdwan/internal/*) allowed="$(allowed_deps "$pkg")" ;;
	sdwan/cmd/*) allowed="" ;;
	*) continue ;;
	esac

	for dep in $deps; do
		case "$dep" in
		sdwan/*) ;;
		*) continue ;;
		esac

		# cmd/* 不得被任何包导入。
		if [ "${dep#sdwan/cmd/}" != "$dep" ]; then
			echo "违规: $pkg 依赖 $dep（cmd 不得被任何包导入）" >&2
			status=1
			continue
		fi

		case "$pkg" in
		sdwan/internal/*)
			# agent 只能被 cmd 导入。
			if [ "$dep" = "sdwan/internal/agent" ] && [ "$pkg" != "sdwan/internal/agent" ]; then
				echo "违规: $pkg 依赖 sdwan/internal/agent（agent 不得被任何包导入）" >&2
				status=1
				continue
			fi
			ok=0
			for a in $allowed; do
				if [ "$a" = "$dep" ]; then
					ok=1
					break
				fi
			done
			if [ "$ok" -eq 0 ]; then
				echo "违规: $pkg 依赖 $dep（允许: ${allowed:-无}）" >&2
				status=1
			fi
			;;
		sdwan/cmd/*)
			# cmd 之间不得互相依赖，也不得依赖非 internal 包；
			# sdwan/web 是只含 go:embed 的静态资源包（无逻辑、无第三方依赖），允许被 cmd 引用。
			if [ "${dep#sdwan/internal/}" = "$dep" ] && [ "$dep" != "sdwan/web" ]; then
				echo "违规: $pkg 依赖 $dep（cmd 只允许依赖 internal/* 与 sdwan/web）" >&2
				status=1
			fi
			;;
		esac
	done
done <"$list_file"

if [ "$status" -ne 0 ]; then
	echo "依赖方向检查失败" >&2
	exit 1
fi

echo "依赖方向检查通过"
