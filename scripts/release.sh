#!/usr/bin/env bash
# 构建发布包：linux amd64/arm64（agent+control+relay）与 openwrt mips/mipsle（agent+relay）。
# 产物：dist/sdwan-<version>/<os>-<arch>/{agent,control,relay} + tar.gz + SHA256SUMS
set -euo pipefail

cd "$(dirname "$0")/.."

VERSION="${VERSION:-$(git describe --tags --always --dirty 2>/dev/null || echo dev)}"
COMMIT="${COMMIT:-$(git rev-parse --short HEAD 2>/dev/null || echo unknown)}"
DATE="${DATE:-$(date -u +%Y-%m-%dT%H:%M:%SZ)}"
DIST="dist/sdwan-${VERSION}"

rm -rf "$DIST"
mkdir -p "$DIST"

LDFLAGS="-s -w"
LDFLAGS="$LDFLAGS -X sdwan/internal/version.Version=${VERSION}"
LDFLAGS="$LDFLAGS -X sdwan/internal/version.Commit=${COMMIT}"
LDFLAGS="$LDFLAGS -X sdwan/internal/version.Date=${DATE}"

build_target() {
	local goos=$1 goarch=$2 tags=$3
	shift 3
	local out="$DIST/${goos}-${goarch}"
	mkdir -p "$out"
	for bin in "$@"; do
		GOOS="$goos" GOARCH="$goarch" CGO_ENABLED=0 \
			go build $tags -trimpath -ldflags "$LDFLAGS" -o "$out/$bin" "./cmd/$bin"
	done
	tar -C "$out" -czf "$DIST/sdwan-${goos}-${goarch}.tar.gz" .
	echo "built ${goos}/${goarch}: $*"
}

echo "release ${VERSION} (${COMMIT}, ${DATE})"
build_target linux amd64 "" agent control relay
build_target linux arm64 "" agent control relay
build_target linux mipsle "-tags openwrt" agent relay
build_target linux mips "-tags openwrt" agent relay

(
	cd "$DIST"
	sha256sum ./*.tar.gz ./*/* >SHA256SUMS
)

echo "---- artifacts ----"
ls -lh "$DIST"
echo "---- checksums ----"
cat "$DIST/SHA256SUMS"
