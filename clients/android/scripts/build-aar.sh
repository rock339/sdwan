#!/usr/bin/env bash
# 构建 Android 桥接层 AAR：Go 引擎 → gomobile bind → app/libs/sdwanmobile.aar
#
# 依赖：Go 1.22+、JDK 17、Android SDK（platforms;android-34、build-tools）、Android NDK、gomobile。
# 用法：
#   ANDROID_HOME=/opt/android-sdk \
#   ANDROID_NDK_HOME=/opt/android-sdk/ndk/26.1.10909125 \
#   JAVA_HOME=/path/to/jdk17 ./clients/android/scripts/build-aar.sh
set -euo pipefail

cd "$(dirname "$0")/../../.."

ANDROID_API="${ANDROID_API:-26}"
OUT="clients/android/app/libs/sdwanmobile.aar"

need() {
	if ! command -v "$1" >/dev/null 2>&1; then
		echo "缺少 $1：$2" >&2
		exit 1
	fi
}

need go "安装 Go 1.22+"
need gomobile "执行 go install golang.org/x/mobile/cmd/gomobile@v0.0.0-20241108191957-fa514ef75a0f"
need javac "安装 JDK 17 并设置 JAVA_HOME/PATH"

if [ -z "${ANDROID_HOME:-}" ] && [ -z "${ANDROID_SDK_ROOT:-}" ]; then
	echo "缺少 ANDROID_HOME/ANDROID_SDK_ROOT" >&2
	exit 1
fi
SDK="${ANDROID_HOME:-$ANDROID_SDK_ROOT}"
if [ -z "${ANDROID_NDK_HOME:-}" ]; then
	latest_ndk="$(ls -d "$SDK"/ndk/* 2>/dev/null | sort -V | tail -1 || true)"
	if [ -z "$latest_ndk" ]; then
		echo "缺少 Android NDK：sdkmanager 'ndk;26.1.10909125'" >&2
		exit 1
	fi
	export ANDROID_NDK_HOME="$latest_ndk"
fi

mkdir -p "$(dirname "$OUT")"

echo "== gomobile bind → $OUT =="
gomobile bind \
	-target=android \
	-androidapi "$ANDROID_API" \
	-javapkg com.sdwan \
	-o "$OUT" \
	./clients/bridge

echo "built: $OUT ($(du -h "$OUT" | cut -f1))"
echo "Java API: com.sdwan.sdwanmobile.Sdwanmobile"
