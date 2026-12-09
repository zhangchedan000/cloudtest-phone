#!/usr/bin/env bash
# 编译摄像头喂帧注入器 host/camfeed/camfeed.cpp 到 arm64 共享库：
#   host/camfeed/out/libcam_scene_ext.so
# 用 LD_PRELOAD 顶进摄像头 provider 进程，抢占 android::EmulatedScene 的三个取像素函数，
# 把画面换成我们指定的图/视频帧（见 camfeed.cpp 头注释、docs/踩坑记录.md「摄像头喂帧」）。
#
# 为什么这么编（同 host/build-nfc-hal.sh）：
#   - arm64 bionic，用 NDK 的 sysroot（头文件 + libc/liblog 桩）。
#   - 云容器安全闸门不让跑「下载来的」二进制 → 用系统 clang++/ld.lld（可信），NDK 只当 sysroot。
#   - 本库不碰 C++ STL/libc++（-nostdlib++），只用 libc + pthread + liblog，省得和宿主进程里的 libc++ 冲突。
#   - 【不要】加 -fvisibility=hidden：三个 EmulatedScene 符号必须是 dynsym 里的 GLOBAL DEFAULT 才抢得到。
#
# 用法：在 x86_64 Linux 上（装好 clang、lld）运行。PP_NDK 指定已有 NDK；PP_API 目标 API（默认 34，兼容 14/15/16）。
#   bash host/build-camfeed-hal.sh
set -euo pipefail
HERE="$(cd "$(dirname "$0")" && pwd)"
SRC="$HERE/camfeed"
OUT="$SRC/out"
API="${PP_API:-34}"
NDK_VER="android-ndk-r27c"
NDK="${PP_NDK:-$HERE/nfc/$NDK_VER}"   # 复用 host/nfc 下已入库的 NDK
log() { echo "[camfeed-hal] $*"; }

command -v clang++ >/dev/null || { echo "缺 clang++（apt-get install -y clang lld）" >&2; exit 1; }
command -v ld.lld  >/dev/null || { echo "缺 ld.lld（apt-get install -y lld）" >&2; exit 1; }

if [ ! -d "$NDK" ]; then
  log "没找到 NDK，下载 $NDK_VER …"
  tmp="$(mktemp -d)"
  curl -fsSL -o "$tmp/ndk.zip" "https://dl.google.com/android/repository/$NDK_VER-linux.zip"
  ( cd "$(dirname "$NDK")" && unzip -q "$tmp/ndk.zip" )
  rm -rf "$tmp"
fi
TC="$NDK/toolchains/llvm/prebuilt/linux-x86_64"
SYS="$TC/sysroot"
[ -d "$SYS" ] || { echo "NDK sysroot 不在：$SYS" >&2; exit 1; }
RESDIR="$(ls -d "$TC"/lib/clang/*/ 2>/dev/null | sort -V | tail -1)"; RESDIR="${RESDIR%/}"
[ -d "$RESDIR" ] || { echo "找不到 NDK clang resource-dir" >&2; exit 1; }

mkdir -p "$OUT"
LIB="$OUT/libcam_scene_ext.so"
log "编译 $LIB（target=aarch64-linux-android$API）"
clang++ \
  --target="aarch64-linux-android$API" \
  --sysroot="$SYS" \
  -resource-dir "$RESDIR" \
  -rtlib=compiler-rt -unwindlib=libunwind \
  -nostdinc++ \
  -isystem "$SYS/usr/include" \
  -isystem "$SYS/usr/include/aarch64-linux-android" \
  -Oz -std=c++17 -fPIC -shared \
  -fno-exceptions -fno-rtti \
  -ffunction-sections -fdata-sections \
  -DPP_HAVE_LOG \
  -nostdlib++ \
  -L "$SYS/usr/lib/aarch64-linux-android/$API" \
  -L "$SYS/usr/lib/aarch64-linux-android" \
  -fuse-ld=lld \
  -Wl,--gc-sections -Wl,-s \
  -Wl,-z,global \
  "$SRC/camfeed.cpp" \
  -llog \
  -o "$LIB"

log "产物：$(file "$LIB")"
log "核对导出的三个抢占符号（应为 GLOBAL DEFAULT FUNC）："
readelf -W --dyn-syms "$LIB" | grep -E 'EmulatedScene(15SetReadoutPixel|17GetPixelElectrons|23GetPixelElectronsColumn)' | sed 's/^/  /'
log "核对未定义符号（应只有 libc/liblog/pthread 运行时符号）："
readelf -W --dyn-syms "$LIB" | awk '$7=="UND"{print $8}' | sort -u | sed 's/^/  UND /'
log "DT_NEEDED："; readelf -d "$LIB" | awk '/NEEDED/{print "  "$NF}'
log "完成。"
