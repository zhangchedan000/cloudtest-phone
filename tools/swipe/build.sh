#!/usr/bin/env bash
# 编译滑动注入器 Swipe.java → pp-swipe.dex（放进 agent/internal/phones/，管家 go:embed 内嵌，编译结果提交进仓库）。
# 用法：bash tools/swipe/build.sh
# 要用安卓的接口（InputManager、MotionEvent、Context），编译时要官方 android.jar（platform-35，只当编译参照，不打进 dex）。
# injectInputEvent 是 @hide，运行时反射调；android.jar 里没有，所以编译期不引用它、只反射。
# 本机有 JDK 17+ 就直接用；没有就用临时的 eclipse-temurin 容器。d8 来自谷歌官方 Maven 的 r8（固定版本、核对 sha256）。
set -euo pipefail
HERE=$(cd "$(dirname "$0")" && pwd)
ROOT=$(cd "$HERE/../.." && pwd)
R8_VERSION=8.13.25
R8_SHA256=0d4f2f68c4fcbc9434eff122f41feb6fb1d98efd2faa530cec1abacab1cea03d
PLATFORM=platform-35_r02.zip
PLATFORM_SHA256=0988cacad01b38a18a47bac14a0695f246bc76c1b06c0eeb8eb0dc825ab0c8e0
OUT="$ROOT/agent/internal/phones/pp-swipe.dex"
CACHE=${PP_SDK_CACHE:-$HOME/.cache/prism-phone-sdk}
WORK=$(mktemp -d)
trap 'rm -rf "$WORK"' EXIT
mkdir -p "$CACHE"

fetch() { # 文件名 地址 sha256
  if [ ! -f "$CACHE/$1" ] || [ "$(sha256sum "$CACHE/$1" | cut -d' ' -f1)" != "$3" ]; then
    curl -fsSL --retry 3 -o "$CACHE/$1.part" "$2"
    got=$(sha256sum "$CACHE/$1.part" | cut -d' ' -f1)
    [ "$got" = "$3" ] || { echo "$1 的 sha256 不对：$got" >&2; exit 1; }
    mv "$CACHE/$1.part" "$CACHE/$1"
  fi
}
fetch r8.jar "https://dl.google.com/android/maven2/com/android/tools/r8/$R8_VERSION/r8-$R8_VERSION.jar" "$R8_SHA256"
fetch "$PLATFORM" "https://dl.google.com/android/repository/$PLATFORM" "$PLATFORM_SHA256"
unzip -o -q -j "$CACHE/$PLATFORM" '*/android.jar' -d "$WORK"
cp "$CACHE/r8.jar" "$HERE/Swipe.java" "$WORK/"

build='
  set -e
  javac --release 11 -encoding UTF-8 -cp android.jar -d classes Swipe.java 2>&1 | grep -v "warning: \[options\]" || true
  mkdir -p out
  java -cp r8.jar com.android.tools.r8.D8 --release --min-api 30 --lib android.jar --output out classes/*.class
'
if command -v javac >/dev/null 2>&1 && javac -version 2>&1 | grep -qE "javac (1[7-9]|[2-9][0-9])"; then
  (cd "$WORK" && sh -c "$build")
else
  docker run --rm -v "$WORK:/w" -w /w eclipse-temurin:17-jdk sh -c "$build"
fi
cp "$WORK/out/classes.dex" "$OUT"
echo "编译完成：$OUT（$(stat -c %s "$OUT") 字节）"
