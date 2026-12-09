#!/usr/bin/env bash
# 编译「假 NFC 芯片」(NFC HAL stub, 踩坑 #219) 到 arm64，产物
#   host/nfc/out/android.hardware.nfc-service.default
# 配合 host/nfc/android.hardware.nfc-service.default.rc + android.hardware.nfc-service.default.xml 折进 A15/A16 镜像。
#
# 为什么这么编（重要）：
#   - 这是安卓 bionic 的 arm64 原生程序，必须用 Android NDK 的 sysroot（头文件 + libbinder_ndk 等桩 .so）。
#   - 云测机（claude.ai 云容器）有安全闸门，不让直接运行「下载来的」二进制 → NDK 自带的 clang/ld 跑不了。
#     所以这里用系统自带的 clang++/ld.lld（可信、非下载），只把 NDK 当「数据」(sysroot) 用。
#   - NDK 的 libbinder_ndk 只给 App 公开子集：AServiceManager_*/ABinderProcess_*/AIBinder_markVintfStability
#     这几个「平台」符号没有。它们的头文件我们从 AOSP 扒下来放在 host/nfc/include/android/（已入库）；
#     链接时用 --unresolved-symbols=ignore-all 放行这几个符号，运行时由真机 /system/lib64/libbinder_ndk.so
#     （DT_NEEDED libbinder_ndk.so，是 NDK 桩的超集）解析。编完会 readelf 核一遍未定义符号只有这几个。
#
# 用法：在一台 x86_64 Linux 上（装好 clang、lld）运行。NDK 没有会自动下 r27c。
#   bash host/build-nfc-hal.sh
# 可用环境变量 PP_NDK 指定已有 NDK 目录；PP_API 指定目标 API（默认 35=A15，向上兼容 A16）。
set -euo pipefail
HERE="$(cd "$(dirname "$0")" && pwd)"
SRC="$HERE/nfc"
OUT="$SRC/out"
API="${PP_API:-35}"
NDK_VER="android-ndk-r27c"
NDK="${PP_NDK:-$SRC/$NDK_VER}"
log() { echo "[nfc-hal] $*"; }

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
# 用系统 clang，但借 NDK 自带的 clang runtime（compiler-rt builtins + libunwind），
# 这样 -rtlib=compiler-rt / -unwindlib=libunwind 能在 NDK 的 resource-dir 里找到 arm64 的库，
# 不去碰系统的 libgcc。系统 clang 版本要和 NDK 的 clang 大版本一致（都用 clang 18）。
RESDIR="$(ls -d "$TC"/lib/clang/*/ 2>/dev/null | sort -V | tail -1)"
RESDIR="${RESDIR%/}"
[ -d "$RESDIR" ] || { echo "找不到 NDK clang resource-dir：$TC/lib/clang/*" >&2; exit 1; }

mkdir -p "$OUT"
BIN="$OUT/android.hardware.nfc-service.default"
log "编译 $BIN（target=aarch64-linux-android$API）"
clang++ \
  --target="aarch64-linux-android$API" \
  --sysroot="$SYS" \
  -resource-dir "$RESDIR" \
  -rtlib=compiler-rt -unwindlib=libunwind \
  -I "$SRC/include" \
  -nostdinc++ \
  -isystem "$SYS/usr/include/c++/v1" \
  -isystem "$SYS/usr/include" \
  -isystem "$SYS/usr/include/aarch64-linux-android" \
  -Oz -std=c++17 -fPIE -pie -fstack-protector-strong \
  -fno-exceptions -fno-rtti -fvisibility=hidden \
  -ffunction-sections -fdata-sections \
  -nostdlib++ \
  -L "$SYS/usr/lib/aarch64-linux-android/$API" \
  -L "$SYS/usr/lib/aarch64-linux-android" \
  -fuse-ld=lld \
  -Wl,--gc-sections -Wl,--icf=all -Wl,-s \
  -Wl,--unresolved-symbols=ignore-all \
  "$SRC/nfc_hal.cpp" \
  -lbinder_ndk -llog \
  -o "$BIN"

log "产物：$(file "$BIN")"
log "核对未定义符号（应只有平台 binder 符号 + libc）："
# 这几个是预期由真机 libbinder_ndk/ libc 运行时解析的
readelf --dyn-syms "$BIN" | awk '$7=="UND"{print $8}' | sort -u | sed 's/^/  UND /'
log "DT_NEEDED："; readelf -d "$BIN" | awk '/NEEDED/{print "  "$NF}'
log "完成。"
