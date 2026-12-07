#!/usr/bin/env bash
# 编译「云手机键盘」输入法 com.prism.pcime → tools/pcime/PcIme.apk，并同步到管家内嵌位置 agent/internal/phones/pp-ime.apk
# （管家 go:embed 它，开机后和其他内置预装一起装进每台手机，再设成默认输入法）。
# 工具链和 tools/ppmsa/build.sh 一样：build-tools r34（aapt2 / d8 / zipalign / apksigner）+ android.jar + javac；
# 签名用公开的 AOSP 平台 testkey（固定不变，升级时 pm install -r 能覆盖）。用法：bash tools/pcime/build.sh
set -euo pipefail
HERE=$(cd "$(dirname "$0")" && pwd)
ROOT=$(cd "$HERE/../.." && pwd)
OUT="$HERE/PcIme.apk"
WORK=$(mktemp -d)
trap 'rm -rf "$WORK"' EXIT
log() { printf '[pcime] %s\n' "$*"; }
die() { printf '[pcime] 错误：%s\n' "$*" >&2; exit 1; }

CACHE="${PP_CACHE:-$HOME/.cache/pp-ppmsa}"; mkdir -p "$CACHE"
fetch() { # url out [sha256]
  [ -s "$2" ] && return 0
  curl -fsSL --retry 3 -o "$2.part" "$1" || die "下载失败：$1"
  if [ -n "${3:-}" ]; then
    local got; got=$(sha256sum "$2.part" | cut -d' ' -f1)
    [ "$got" = "$3" ] || die "$2 sha256 不对：$got（期望 $3）"
  fi
  mv "$2.part" "$2"
}
BT=$(dirname "$(find "$CACHE/bt" -name aapt2 2>/dev/null | head -1)" 2>/dev/null || true)
if [ ! -x "${BT:-/nonexistent}/aapt2" ]; then
  log "下载 build-tools r34"
  fetch "https://dl.google.com/android/repository/build-tools_r34-linux.zip" "$CACHE/bt.zip"
  rm -rf "$CACHE/bt"; mkdir -p "$CACHE/bt"; unzip -q "$CACHE/bt.zip" -d "$CACHE/bt"
  BT=$(dirname "$(find "$CACHE/bt" -name aapt2 | head -1)")
fi
# android.jar：用 tools/audio/build.sh 同一份官方 platform-35（核对 sha256）
PLAT="${PP_SDK_CACHE:-$HOME/.cache/prism-phone-sdk}/platform-35_r02.zip"
mkdir -p "$(dirname "$PLAT")"
fetch "https://dl.google.com/android/repository/platform-35_r02.zip" "$PLAT" 0988cacad01b38a18a47bac14a0695f246bc76c1b06c0eeb8eb0dc825ab0c8e0
unzip -o -q -j "$PLAT" '*/android.jar' -d "$WORK"
AJAR="$WORK/android.jar"
APKSIGNER="$BT/apksigner"; [ -x "$APKSIGNER" ] || APKSIGNER="java -jar $BT/lib/apksigner.jar"

KEYDIR="$CACHE/key"; mkdir -p "$KEYDIR"
if [ ! -f "$KEYDIR/platform.pk8" ]; then
  log "取 AOSP 平台 testkey"
  b=https://android.googlesource.com/platform/build/+/refs/tags/android-14.0.0_r1/target/product/security
  curl -fsSL "$b/platform.pk8?format=TEXT" | base64 -d > "$KEYDIR/platform.pk8" || die "取 platform.pk8 失败"
  curl -fsSL "$b/platform.x509.pem?format=TEXT" | base64 -d > "$KEYDIR/platform.x509.pem" || die "取 platform.x509.pem 失败"
fi

log "javac"
mkdir -p "$WORK/classes" "$WORK/dex"
find "$HERE/src" -name '*.java' > "$WORK/srcs.txt"
javac --release 11 -encoding UTF-8 -classpath "$AJAR" -d "$WORK/classes" @"$WORK/srcs.txt" 2>&1 | grep -v "warning: \[options\]" || true
[ -n "$(find "$WORK/classes" -name '*.class')" ] || die "javac 失败"
log "d8"
# build-tools r34 自带的 d8（8.2）编新版 javac 的输出会崩，用 tools/audio/build.sh 同一份固定版本 r8（核对 sha256）
R8="${PP_SDK_CACHE:-$HOME/.cache/prism-phone-sdk}/r8.jar"
fetch "https://dl.google.com/android/maven2/com/android/tools/r8/8.13.25/r8-8.13.25.jar" "$R8" 0d4f2f68c4fcbc9434eff122f41feb6fb1d98efd2faa530cec1abacab1cea03d
find "$WORK/classes" -name '*.class' > "$WORK/classes.txt"
java -cp "$R8" com.android.tools.r8.D8 --release --min-api 30 --lib "$AJAR" --output "$WORK/dex" @"$WORK/classes.txt"
log "aapt2"
"$BT/aapt2" compile --dir "$HERE/res" -o "$WORK/res.zip"
"$BT/aapt2" link -I "$AJAR" --manifest "$HERE/AndroidManifest.xml" -R "$WORK/res.zip" \
  --min-sdk-version 30 --target-sdk-version 34 -o "$WORK/base.apk"
log "装 dex + 对齐 + 签名"
(cd "$WORK/dex" && zip -q -X "$WORK/base.apk" classes.dex)
"$BT/zipalign" -p -f 4 "$WORK/base.apk" "$WORK/aligned.apk"
$APKSIGNER sign --key "$KEYDIR/platform.pk8" --cert "$KEYDIR/platform.x509.pem" --out "$OUT" "$WORK/aligned.apk"
rm -f "$OUT.idsig"
cp "$OUT" "$ROOT/agent/internal/phones/pp-ime.apk"
log "完成：$OUT（$(stat -c %s "$OUT") 字节，sha256 $(sha256sum "$OUT" | cut -d' ' -f1)）；已同步到 agent/internal/phones/pp-ime.apk"
