#!/usr/bin/env bash
# 编译「能转发声音的声卡驱动」(audio HAL, 踩坑 #225) 到 arm64，产物
#   host/audio/out/audio.primary.default.so
# 由 host/build-audio-image.sh 折进 A15/A16 镜像（替换原 AOSP 空壳 /vendor/lib64/hw/audio.primary.default.so）。
#
# 和 host/build-nfc-hal.sh 一样：用系统 clang + ld.lld（云容器不让跑下载来的 NDK 编译器），只把 NDK 当 sysroot 用。
# 源码是 AOSP hardware/libhardware/modules/audio/audio_hw.c（Apache 2.0）改的，头文件取自 AOSP android15-release
# （host/audio/include，已入库）。纯 C，只依赖 libc + liblog，接口是旧式 audio_hw_device（安卓 HIDL 7.0 音频服务加载）。
#
# 用法：bash host/build-audio-hal.sh   （PP_NDK 指定 NDK 目录，默认 ~/.cache/ndk/android-ndk-r27c；没有就下）
set -euo pipefail
HERE="$(cd "$(dirname "$0")" && pwd)"
SRC="$HERE/audio"
OUT="$SRC/out"
API="${PP_API:-35}"
NDK_VER="android-ndk-r27c"
NDK_SHA1=090e8083a715fdb1a3e402d0763c388abb03fb4e
NDK="${PP_NDK:-$HOME/.cache/ndk/$NDK_VER}"
log() { echo "[audio-hal] $*"; }
command -v clang >/dev/null || { echo "缺 clang（apt-get install -y clang lld）" >&2; exit 1; }
command -v ld.lld >/dev/null || { echo "缺 ld.lld（apt-get install -y lld）" >&2; exit 1; }
if [ ! -d "$NDK/toolchains/llvm/prebuilt/linux-x86_64/sysroot" ]; then
  log "没找到 NDK，下载 $NDK_VER（只解压 sysroot 和 clang 运行库）…"
  mkdir -p "$(dirname "$NDK")"
  tmp="$(mktemp -d)"
  curl -fsSL -o "$tmp/ndk.zip" "https://dl.google.com/android/repository/$NDK_VER-linux.zip"
  [ "$(sha1sum "$tmp/ndk.zip" | cut -d' ' -f1)" = "$NDK_SHA1" ] || { echo "NDK 校验不对" >&2; exit 1; }
  ( cd "$(dirname "$NDK")" && unzip -q "$tmp/ndk.zip" "$NDK_VER/toolchains/llvm/prebuilt/linux-x86_64/sysroot/*" "$NDK_VER/toolchains/llvm/prebuilt/linux-x86_64/lib/clang/*" )
  rm -rf "$tmp"
fi
TC="$NDK/toolchains/llvm/prebuilt/linux-x86_64"
SYS="$TC/sysroot"
RESDIR="$(ls -d "$TC"/lib/clang/*/ | sort -V | tail -1)"; RESDIR="${RESDIR%/}"
# 两份都编：镜像里的音频服务（android.hardware.audio.service）在 A15 上是 32 位进程，
# 读的是 /vendor/lib/hw/；/vendor/lib64/hw/ 那份给 64 位的用（踩坑 #225）。
build() { # $1=clang target  $2=sysroot 库目录名  $3=产物子目录
  local so="$OUT/$3/audio.primary.default.so"
  mkdir -p "$OUT/$3"
  log "编译 $so（target=$1$API）"
  clang \
    --target="$1$API" \
    --sysroot="$SYS" \
    -resource-dir "$RESDIR" \
    -rtlib=compiler-rt -unwindlib=none \
    -I "$SRC/include" \
    -O2 -std=gnu11 -fPIC -shared -fstack-protector-strong \
    -Wall -Wno-unused-parameter -Wno-unused-function \
    -L "$SYS/usr/lib/$2/$API" \
    -fuse-ld=lld -Wl,-soname,audio.primary.default.so -Wl,--gc-sections -Wl,-s -Wl,-z,defs \
    "$SRC/audio_hw.c" \
    -llog \
    -o "$so"
  log "产物：$(file -b "$so")"
  log "导出 HMI：$(readelf --dyn-syms "$so" | awk '$8=="HMI"{print "有"}')"
  log "DT_NEEDED：$(readelf -d "$so" | awk '/NEEDED/{printf " %s",$NF}')"
  log "sha256：$(sha256sum "$so" | cut -d' ' -f1)"
}
rm -f "$OUT/audio.primary.default.so"   # 旧版只编 64 位、直接放在 out/ 下
build aarch64-linux-android aarch64-linux-android lib64
build armv7a-linux-androideabi arm-linux-androideabi lib
