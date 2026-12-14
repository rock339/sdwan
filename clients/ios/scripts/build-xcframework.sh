#!/usr/bin/env bash
# 构建 iOS 桥接框架：Go 引擎 → gomobile bind → Frameworks/SdwanMobile.xcframework
#
# 前置：macOS + Xcode（含命令行工具）、Go 1.22+、gomobile。
# 说明：gomobile 的 iOS 交叉编译依赖 Xcode 的 clang/SDK，Linux 上无法生成。
# 用法：
#   ./clients/ios/scripts/build-xcframework.sh
set -euo pipefail

cd "$(dirname "$0")/../../.."

OUT="clients/ios/Frameworks/SdwanMobile.xcframework"

if [ "$(uname -s)" != "Darwin" ]; then
	echo "iOS 框架只能在 macOS 上构建（gomobile 需要 Xcode SDK）" >&2
	exit 1
fi
if ! command -v xcodebuild >/dev/null 2>&1; then
	echo "缺少 Xcode 命令行工具：xcode-select --install" >&2
	exit 1
fi
if ! command -v gomobile >/dev/null 2>&1; then
	echo "缺少 gomobile：go install golang.org/x/mobile/cmd/gomobile@v0.0.0-20241108191957-fa514ef75a0f" >&2
	exit 1
fi

mkdir -p "$(dirname "$OUT")"

echo "== gomobile bind (ios) → $OUT =="
gomobile bind \
	-target=ios \
	-o "$OUT" \
	./clients/bridge

echo "built: $OUT"
echo "下一步：cd clients/ios && xcodebuild -project SdwanApp.xcodeproj -scheme SdwanApp -destination 'generic/platform=iOS' build"
