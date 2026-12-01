#!/usr/bin/env bash
# 编译 com.mdid.msa（MSA 统一 OAID 服务）→ tools/ppmsa/PpMsa.apk（AOSP 平台 testkey 签名，和 Redroid 镜像同签，
# 当系统应用用）。产物提交进仓库，镜像构建 host/image/add-oaid.sh 直接 COPY 进 /product/app。
#
# 工具链：aidl / aapt2 / d8 / zipalign / apksigner（安卓 build-tools）+ android.jar（API 桩）+ javac（JDK）。
# 优先用本机 pp-sdk 缓存（/root/.cache/pp-sdk，云沙箱里已有）；没有就下载 build-tools r34 + android.jar（核对 sha256）。
# 在任意 Linux 上跑：bash tools/ppmsa/build.sh
set -euo pipefail
HERE=$(cd "$(dirname "$0")" && pwd)
ROOT=$(cd "$HERE/../.." && pwd)
OUT="$HERE/PpMsa.apk"
WORK=$(mktemp -d)
trap 'rm -rf "$WORK"' EXIT

log() { printf '[ppmsa] %s\n' "$*"; }
die() { printf '[ppmsa] 错误：%s\n' "$*" >&2; exit 1; }

# ---- 工具定位 ----
SDK=/root/.cache/pp-sdk
BT=""; for d in "$SDK"/bt/*/; do [ -x "$d/aapt2" ] && BT="${d%/}" && break; done
AJAR=""; for j in "$SDK"/plat/*/android.jar; do [ -f "$j" ] && AJAR="$j" && break; done

CACHE="${PP_CACHE:-$HOME/.cache/pp-ppmsa}"; mkdir -p "$CACHE"
fetch() { # url out sha256
  [ -s "$2" ] && return 0
  curl -fsSL --retry 3 -o "$2.part" "$1" || die "下载失败：$1"
  if [ -n "${3:-}" ]; then
    local got; got=$(sha256sum "$2.part" | cut -d' ' -f1)
    [ "$got" = "$3" ] || die "$2 sha256 不对：$got（期望 $3）"
  fi
  mv "$2.part" "$2"
}

if [ -z "$BT" ]; then
  log "本机没有 build-tools，下载 r34"
  fetch "https://dl.google.com/android/repository/build-tools_r34-linux.zip" "$CACHE/bt.zip" ""
  rm -rf "$CACHE/bt"; mkdir -p "$CACHE/bt"; unzip -q "$CACHE/bt.zip" -d "$CACHE/bt"
  BT=$(dirname "$(find "$CACHE/bt" -name aapt2 | head -1)")
fi
if [ -z "$AJAR" ]; then
  log "本机没有 android.jar，下载 android-34 桩"
  fetch "https://raw.githubusercontent.com/Sable/android-platforms/master/android-34/android.jar" "$CACHE/android.jar" \
    "6cea1df3efb77103ac3e2beb9bf4718964b0e0869ab16d39d29d5cbae1c147ad"
  AJAR="$CACHE/android.jar"
fi
AAPT2="$BT/aapt2"; AIDL="$BT/aidl"; D8="$BT/d8"; ZIPALIGN="$BT/zipalign"
APKSIGNER="$BT/apksigner"; [ -x "$APKSIGNER" ] || APKSIGNER="java -jar $BT/lib/apksigner.jar"
for t in "$AAPT2" "$AIDL" "$D8" "$ZIPALIGN"; do [ -x "$t" ] || die "缺工具 $t"; done
command -v javac >/dev/null || die "缺 javac（装 JDK）"

# ---- 平台 testkey（公开的 AOSP testkey，和镜像重签用的一致）----
KEYDIR="$CACHE/key"; mkdir -p "$KEYDIR"
if [ ! -f "$KEYDIR/platform.pk8" ]; then
  log "取 AOSP 平台 testkey"
  b=https://android.googlesource.com/platform/build/+/refs/tags/android-14.0.0_r1/target/product/security
  curl -fsSL "$b/platform.pk8?format=TEXT" | base64 -d > "$KEYDIR/platform.pk8" || die "取 platform.pk8 失败"
  curl -fsSL "$b/platform.x509.pem?format=TEXT" | base64 -d > "$KEYDIR/platform.x509.pem" || die "取 platform.x509.pem 失败"
fi

# ---- 1) AIDL → Java ----
log "aidl"
mkdir -p "$WORK/gen" "$WORK/classes" "$WORK/dex"
"$AIDL" -I"$HERE/aidl" -o"$WORK/gen" "$HERE/aidl/repackage/com/bun/lib/MsaIdInterface.aidl"

# ---- 2) javac ----
log "javac"
find "$HERE/src" "$WORK/gen" -name '*.java' > "$WORK/srcs.txt"
javac --release 8 -encoding UTF-8 -classpath "$AJAR" -d "$WORK/classes" @"$WORK/srcs.txt"

# ---- 3) d8 → classes.dex ----
log "d8"
find "$WORK/classes" -name '*.class' > "$WORK/classes.txt"
"$D8" --release --min-api 21 --lib "$AJAR" --output "$WORK/dex" @"$WORK/classes.txt"

# ---- 4) aapt2 link（只有清单，无资源）→ base.apk ----
log "aapt2 link"
"$AAPT2" link -I "$AJAR" --manifest "$HERE/AndroidManifest.xml" \
  --min-sdk-version 21 --target-sdk-version 25 -o "$WORK/base.apk"

# ---- 5) 把 dex 塞进 apk、对齐、签名 ----
log "装 dex + 对齐 + 签名"
(cd "$WORK/dex" && zip -q -X "$WORK/base.apk" classes.dex)
"$ZIPALIGN" -p -f 4 "$WORK/base.apk" "$WORK/aligned.apk"
$APKSIGNER sign --key "$KEYDIR/platform.pk8" --cert "$KEYDIR/platform.x509.pem" \
  --out "$OUT" "$WORK/aligned.apk"

# 同步到管家内嵌位置（管家 go:embed 它，开机放进 preinstall 目录给每台装）
cp "$OUT" "$ROOT/agent/internal/phones/pp-msa.apk"
log "完成：$OUT（$(stat -c %s "$OUT") 字节，sha256 $(sha256sum "$OUT" | cut -d' ' -f1)）；已同步到 agent/internal/phones/pp-msa.apk"
$APKSIGNER verify --print-certs "$OUT" 2>/dev/null | head -2 || true
