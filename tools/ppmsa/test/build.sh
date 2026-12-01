#!/usr/bin/env bash
# 编译 OAID 测试读端 → tools/ppmsa/test/PpMsaTest.apk（只用于验收）。复用上级目录的 AIDL 和同一套工具链。
set -euo pipefail
HERE=$(cd "$(dirname "$0")" && pwd)
AIDLDIR="$HERE/../aidl"
OUT="$HERE/PpMsaTest.apk"
WORK=$(mktemp -d); trap 'rm -rf "$WORK"' EXIT
log() { printf '[ppmsa-test] %s\n' "$*"; }
die() { printf '[ppmsa-test] 错误：%s\n' "$*" >&2; exit 1; }

SDK=/root/.cache/pp-sdk
BT=""; for d in "$SDK"/bt/*/; do [ -x "$d/aapt2" ] && BT="${d%/}" && break; done
AJAR=""; for j in "$SDK"/plat/*/android.jar; do [ -f "$j" ] && AJAR="$j" && break; done
[ -n "$BT" ] && [ -n "$AJAR" ] || die "缺 build-tools/android.jar（先跑过 tools/ppmsa/build.sh 会下好）"
AAPT2="$BT/aapt2"; AIDL="$BT/aidl"; D8="$BT/d8"; ZIPALIGN="$BT/zipalign"
APKSIGNER="$BT/apksigner"; [ -x "$APKSIGNER" ] || APKSIGNER="java -jar $BT/lib/apksigner.jar"
KEYDIR="${PP_CACHE:-$HOME/.cache/pp-ppmsa}/key"
[ -f "$KEYDIR/platform.pk8" ] || die "没有测试签名 key（先跑 tools/ppmsa/build.sh 取 testkey）"

mkdir -p "$WORK/gen" "$WORK/classes" "$WORK/dex"
"$AIDL" -I"$AIDLDIR" -o"$WORK/gen" "$AIDLDIR/repackage/com/bun/lib/MsaIdInterface.aidl"
find "$HERE/src" "$WORK/gen" -name '*.java' > "$WORK/srcs.txt"
javac --release 8 -encoding UTF-8 -classpath "$AJAR" -d "$WORK/classes" @"$WORK/srcs.txt"
find "$WORK/classes" -name '*.class' > "$WORK/classes.txt"
"$D8" --release --min-api 21 --lib "$AJAR" --output "$WORK/dex" @"$WORK/classes.txt"
"$AAPT2" link -I "$AJAR" --manifest "$HERE/AndroidManifest.xml" \
  --min-sdk-version 21 --target-sdk-version 28 -o "$WORK/base.apk"
(cd "$WORK/dex" && zip -q -X "$WORK/base.apk" classes.dex)
"$ZIPALIGN" -p -f 4 "$WORK/base.apk" "$WORK/aligned.apk"
$APKSIGNER sign --key "$KEYDIR/platform.pk8" --cert "$KEYDIR/platform.x509.pem" --out "$OUT" "$WORK/aligned.apk"
log "完成：$OUT（$(stat -c %s "$OUT") 字节）"
