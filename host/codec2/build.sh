#!/bin/bash
# 自己编瑞芯微硬件编解码服务（踩坑 #261）：android.hardware.media.c2@1.1-service + libcodec2_rk_store.so + libcodec2_rk_component.so，
# arm64、安卓 15 vendor 用，不用整套 AOSP 源码树。编译机：ARM64 Linux（阿什本 Ubuntu 24.04 实测，从空目录跑完约 2.5 分钟）。
# 产出在 /root/c2build/out/（out/unstripped/ 是带符号的；out/deps.txt 是依赖清单）。
# 拷到板子 /mmc/pp-build/c2own/ 后，host/image/add-hwcodec.sh 会用它们替换 dobox 编的那份（并统一改名 c2.rk→c2.mt）。
# 前提：/root/c2build/ndk.zip = android-ndk-r27c-linux.zip（只用里面的 sysroot 头文件、libc/libm/libdl 桩、crt；它的 x86 工具不用）。
#
# 钉死的源码版本：
#  codec2            github.com/Lineage-Rockchip/android_hardware_rockchip_codec2 lineage-23.2 @ df12a8f64f38dcffb026122b9a6b3469d2fa6529
#  librga（头文件）  github.com/Lineage-Rockchip/android_hardware_rockchip_librga lineage-23.2 @ 1a0f26b373fb95b9a01e1f05f1c09fd4a6e1597b
#  libhardware_rockchip（头文件） github.com/Lineage-Rockchip/android_hardware_rockchip_libhardware_rockchip lineage-23.2 @ ac66dee8f07a028c390b642783cad1f684fca513
#  AOSP（头文件、.hal、hidl-gen）：tag android-15.0.0_r36（gitiles 分目录打包下载）
#  libc++ 头文件 + 平台 __config_site：platform/prebuilts/clang/host/linux-x86 @ android-15.0.0_r36 clang-r522817
#  AIDL graphics.common V4 生成头：platform/prebuilts/vndk/v34 @ c8a125b446f5bb1e6a1ef0816f429f95508d74db
#  链接用的库：docker 镜像 redroid/redroid:15.0.0_64only-latest（BP1A.250505.005）的 /system/lib64 + com.android.media.swcodec apex 的 lib64
#  libmpp.so / librga.so：只做链接用的桩（导出用到的符号），运行时用手机镜像里真的那份。
# 注意：C++ 标准库用平台的 libc++.so（std::__1），不能用 NDK 的 libc++_shared（std::__ndk1）。CFI 等 sanitizer 没开。
set -e
R=/root/c2build
cd $R
mkdir -p src host
need_pkgs="bison flex libssl-dev libjsoncpp-dev g++ unzip curl e2fsprogs clang-18 lld-18 llvm-18"
dpkg -s $need_pkgs >/dev/null 2>&1 || DEBIAN_FRONTEND=noninteractive apt-get install -y -q $need_pkgs

clone() { # url dir commit
  [ -d src/$2/.git ] || git clone -q -b lineage-23.2 $1 src/$2
  git -C src/$2 checkout -q $3 || { git -C src/$2 fetch -q --unshallow || true; git -C src/$2 checkout -q $3; }
}
clone https://github.com/Lineage-Rockchip/android_hardware_rockchip_codec2 codec2 df12a8f64f38dcffb026122b9a6b3469d2fa6529
clone https://github.com/Lineage-Rockchip/android_hardware_rockchip_librga librga 1a0f26b373fb95b9a01e1f05f1c09fd4a6e1597b
clone https://github.com/Lineage-Rockchip/android_hardware_rockchip_libhardware_rockchip libhardware_rockchip ac66dee8f07a028c390b642783cad1f684fca513

[ -d sysroot/android-ndk-r27c ] || { mkdir -p sysroot; unzip -q ndk.zip -d sysroot/; }

if [ ! -d redroid/system/lib64 ]; then
  mkdir -p redroid
  cid=$(docker create redroid/redroid:15.0.0_64only-latest)
  docker cp $cid:/system redroid/ || true
  docker rm $cid >/dev/null
fi
if [ ! -d apexx/swcodec/lib64 ]; then
  mkdir -p apexx/swcodec && (cd apexx && unzip -o -q ../redroid/system/apex/com.android.media.swcodec.apex apex_payload.img && debugfs -R 'rdump /lib64 swcodec' apex_payload.img)
fi

if [ ! -f aosp/libcxx/cs/__config_site ]; then
  mkdir -p aosp/libcxx/v1 aosp/libcxx/cs
  P='https://android.googlesource.com/platform/prebuilts/clang/host/linux-x86/+archive/refs/tags/android-15.0.0_r36/clang-r522817'
  curl -sfL "$P/include/c++/v1.tar.gz" | tar xz -C aosp/libcxx/v1
  curl -sfL "$P/android_libc++/platform/aarch64/include/c++/v1.tar.gz" | tar xz -C aosp/libcxx/cs
fi
if [ ! -d aosp/vndk34gen/hardware ]; then
  mkdir -p aosp/vndk34gen
  curl -sfL 'https://android.googlesource.com/platform/prebuilts/vndk/v34/+archive/c8a125b446f5bb1e6a1ef0816f429f95508d74db/arm64/include/generated-headers.tar.gz' | tar xz -C aosp/vndk34gen
fi

# ---------- helper scripts (embedded) ----------
cat > $R/fetch_aosp.sh <<'__EOF_HELPER__'
#!/bin/bash
# fetch AOSP subtrees via gitiles archives. usage: fetch_aosp.sh
set -e
TAG=${AOSP_TAG:-android-15.0.0_r36}
B=/root/c2build/aosp
mkdir -p $B
f() { # project ref subdir
  local p=$1 ref=$2 sub=$3 d=$B/$1/$3
  [ -e "$d/.done" ] && return 0
  mkdir -p "$d"
  local url="https://android.googlesource.com/$p/+archive/$ref"
  [ -n "$sub" ] && url="$url/$sub"
  echo "fetch $p $sub"
  curl -sfL --retry 3 "$url.tar.gz" | tar xz -C "$d" && touch "$d/.done" || { echo "FAIL $p $sub"; rm -rf "$d"; }
}
T=refs/tags/$TAG
f platform/frameworks/av $T media/codec2
f platform/frameworks/av $T media/module
f platform/frameworks/av $T media/libstagefright/include
f platform/frameworks/av $T media/libmedia/include
f platform/frameworks/av $T include
f platform/frameworks/native $T libs/ui
f platform/frameworks/native $T libs/nativebase
f platform/frameworks/native $T libs/nativewindow
f platform/frameworks/native $T libs/arect
f platform/frameworks/native $T libs/binder
f platform/frameworks/native $T libs/math
f platform/frameworks/native $T libs/gui
f platform/frameworks/native $T include
f platform/frameworks/native $T headers
f platform/frameworks/native $T libs/gralloc
f platform/frameworks/av $T media/module/minijail
f platform/system/core $T ""
f platform/system/libbase $T ""
f platform/system/logging $T ""
f platform/system/libhidl $T ""
f platform/system/libhwbinder $T ""
f platform/system/libfmq $T ""
f platform/system/memory/libdmabufheap $T ""
f platform/system/memory/libion $T ""
f platform/system/libvintf $T include
f platform/hardware/libhardware $T include_all
f platform/hardware/libhardware $T include
f platform/external/libcxx $T include
f platform/external/libcxx $T ""
f platform/external/libcxxabi $T include
f platform/external/minijail $T ""
f platform/external/fmtlib $T include
f platform/system/media $T ""

for s in media/c2 media/bufferpool media/omx media/1.0 graphics/bufferqueue graphics/common graphics/mapper graphics/allocator; do f platform/hardware/interfaces $T $s; done
f platform/system/tools/hidl $T ""
f platform/system/libhidl $T ""
echo ALLDONE2
__EOF_HELPER__
cat > $R/build_hidlgen.sh <<'__EOF_HELPER__'
#!/bin/bash
# Build host hidl-gen natively (aarch64 linux) from AOSP sources
set -e
A=/root/c2build/aosp/platform
H=$A/system/tools/hidl
O=/root/c2build/host/hidlgen
mkdir -p $O/obj
[ -x $O/hidl-gen ] && exit 0
cd $O
flex -o hidl-gen_l.cpp $H/hidl-gen_l.ll
bison -Wno-other --defines=hidl-gen_y.h -o hidl-gen_y.cpp $H/hidl-gen_y.yy
INC="-I$O -I$H -I$H/utils/include -I$H/utils/include/hidl-util -I$H/host_utils/include/hidl-util -I$H/hashing/include/hidl-hash -I$H/host_utils/include -I$H/hashing/include -I$A/system/libbase/include -I$A/system/logging/liblog/include -I$A/system/libhwbinder/include -I$A/system/core/libcutils/include -I$A/system/core/libutils/include -I/usr/include/jsoncpp"
SRCS="$(ls $H/*.cpp) $H/utils/FQName.cpp $H/utils/FqInstance.cpp $H/host_utils/Formatter.cpp $H/host_utils/StringHelper.cpp $H/hashing/Hash.cpp $O/hidl-gen_l.cpp $O/hidl-gen_y.cpp"
LB=$A/system/libbase
SRCS="$SRCS $LB/logging.cpp $LB/strings.cpp $LB/stringprintf.cpp $LB/file.cpp $LB/threads.cpp $LB/posix_strerror_r.cpp $LB/errors_unix.cpp $LB/parsebool.cpp $LB/hex.cpp"
SRCS="$SRCS /root/c2build/host/logshim.cpp"
objs=""
for s in $SRCS; do
  o=$O/obj/$(basename $s .cpp).o
  [ "$(basename $s)" = posix_strerror_r.cpp ] && { gcc -x c++ -O1 -c $s -o $o $INC; objs="$objs $o"; continue; }
  clang++-18 -std=c++20 -O1 -w -D_FILE_OFFSET_BITS=64 -include cstdint -include cstring $INC -c $s -o $o &
  objs="$objs $o"
  while [ $(jobs -r | wc -l) -ge 4 ]; do sleep 0.3; done
done
wait
clang++-18 -o $O/hidl-gen $objs -ljsoncpp -lcrypto -lpthread
echo HIDLGEN_OK
__EOF_HELPER__
cat > $R/gen_hidl.sh <<'__EOF_HELPER__'
#!/bin/bash
set -e
A=/root/c2build/aosp/platform
G=/root/c2build/gen/hidl
HG=/root/c2build/host/hidlgen/hidl-gen
mkdir -p $G
cd $A
for p in android.hidl.base@1.0 android.hidl.manager@1.0 android.hidl.manager@1.1 android.hidl.manager@1.2 android.hidl.safe_union@1.0 \
  android.hardware.media.c2@1.0 android.hardware.media.c2@1.1 android.hardware.media.c2@1.2 android.hardware.media.bufferpool@2.0 \
  android.hardware.media@1.0 android.hardware.media.omx@1.0 android.hardware.graphics.bufferqueue@1.0 android.hardware.graphics.bufferqueue@2.0 \
  android.hardware.graphics.common@1.0 android.hardware.graphics.common@1.1 android.hardware.graphics.common@1.2 \
  android.hardware.graphics.mapper@4.0 android.hardware.graphics.allocator@4.0; do
  $HG -o $G -L c++-headers -r android.hardware:hardware/interfaces -r android.hidl:system/libhidl/transport $p
done
echo GENHIDL_OK
__EOF_HELPER__
cat > $R/compile.sh <<'__EOF_HELPER__'
#!/bin/bash
# Compile + link the Rockchip codec2 service, store and component for arm64 Android (vendor).
set -e
R=/root/c2build
A=$R/aosp/platform
S=$R/src/codec2
NDK=$R/sysroot/android-ndk-r27c/toolchains/llvm/prebuilt/linux-x86_64
SYS=$NDK/sysroot
API=34
NDKLIB=$SYS/usr/lib/aarch64-linux-android/$API
BUILTINS=$NDK/lib/clang/18/lib/linux/libclang_rt.builtins-aarch64-android.a
L=$R/linklibs
O=$R/obj
OUT=$R/out
mkdir -p $O $OUT/unstripped

# ---------- link library set: swcodec apex (codec2 libs) first, then system/lib64 ----------
if [ ! -e $L/.done ]; then
  rm -rf $L; mkdir -p $L
  for f in $R/apexx/swcodec/lib64/*.so; do cp --update=none "$f" $L/; done
  for f in $R/redroid/system/lib64/*.so; do b=$(basename $f); [ -e "$f" ] && [ ! -L "$f" -o -e "$(readlink -f $f)" ] && cp --update=none -L "$f" $L/ 2>/dev/null || true; done
  rm -f $L/libc.so $L/libm.so $L/libdl.so $L/libc++_shared.so
  cp $NDKLIB/libc.so $NDKLIB/libm.so $NDKLIB/libdl.so $L/
  touch $L/.done
fi

CXX="clang++-18 --target=aarch64-linux-android$API --sysroot=$SYS"
CC="clang-18 --target=aarch64-linux-android$API --sysroot=$SYS"

INC=(
 -I$S/store -I$S/component -I$S/component/osal/include -I$S/component/osal/include/mpp
 -I$S/component/base -I$S/component/base/include -I$S/component/video -I$S/component/video/yolov5 -I$S/component/video/yolov5/include/rknpu2
 -I$R/src/libhardware_rockchip/include -I$R/src/librga/include -I$R/src/librga/im2d_api
 -I$A/frameworks/av/media/codec2/core/include -I$A/frameworks/av/media/codec2/vndk/include -I$A/frameworks/av/media/codec2/vndk/internal
 -I$A/frameworks/av/media/codec2/hal/hidl/1.0/utils/include -I$A/frameworks/av/media/codec2/hal/hidl/1.1/utils/include -I$A/frameworks/av/media/codec2/hal/hidl/1.2/utils/include
 -I$A/frameworks/av/media/codec2/hal/common/include -I$A/frameworks/av/media/codec2/sfplugin/utils
 -I$A/frameworks/av/media/module/foundation/include -I$A/frameworks/av/media/libstagefright/include -I$A/frameworks/av/media/module/minijail
 -I$A/frameworks/av/media/module/bufferpool/2.0/include -I$A/frameworks/av/media/libmedia/include
 -I$R/gen/hidl -I$R/aosp/vndk34gen/hardware/interfaces/graphics/common/aidl/android.hardware.graphics.common-V4-ndk-source/gen/include
 -I$A/frameworks/native/libs/ui/include_vndk -I$A/frameworks/native/libs/ui/include -I$A/frameworks/native/libs/nativebase/include -I$A/frameworks/native/libs/nativewindow/include
 -I$A/frameworks/native/libs/arect/include -I$A/frameworks/native/libs/math/include -I$A/frameworks/native/libs/binder/include -I$A/frameworks/native/libs/gralloc/types/include
 -I$A/frameworks/native/headers/media_plugin -I$A/frameworks/native/libs/nativewindow/include-private
 -I$A/system/core/libcutils/include -I$A/system/core/libutils/include -I$A/system/core/libsystem/include -I$A/system/core/libprocessgroup/include
 -I$A/system/libbase/include -I$A/system/logging/liblog/include -I$A/system/libhidl/base/include -I$A/system/libhidl/transport/include
 -I$A/system/libhwbinder/include -I$A/system/libfmq/include -I$A/system/libfmq/base -I$A/system/memory/libdmabufheap/include -I$A/system/memory/libion/kernel-headers -I$A/system/memory/libion/include -I$A/system/libvintf/include
 -I$A/hardware/libhardware/include_all -I$A/system/media/audio/include -I$A/system/media/camera/include
 -I$A/external/minijail -I$R/aosp/platform/external/fmtlib/include
)
CFLAGS=(
 -nostdinc++ -isystem $R/aosp/libcxx/cs -isystem $R/aosp/libcxx/v1
 -fPIC -O2 -g -DNDEBUG -DANDROID -D__ANDROID_VNDK__ -D__ANDROID_VENDOR__ -D__ANDROID_VENDOR_API__=202404
 -fno-exceptions -fno-rtti -fstack-protector-strong -ffunction-sections -fdata-sections -funwind-tables -fno-short-enums
 -ftrivial-auto-var-init=zero -mbranch-protection=standard -fvisibility-inlines-hidden -fcommon
 -Wno-everything -Wno-error
)
CXXSTD=-std=gnu++17

compile() { # src obj
  local s=$1 o=$2
  [ -f "$o" -a "$o" -nt "$s" ] && return 0
  nice -n 10 $CXX $CXXSTD "${CFLAGS[@]}" "${INC[@]}" -c "$s" -o "$o" 2> "$o.log" || { echo "COMPILE FAIL $s"; head -30 "$o.log"; return 1; }
}

objs_of() { # dir files...
  local d=$1; shift; local r=""
  for f in "$@"; do r="$r $O/$(basename $f .cpp).o"; done; echo $r
}

STORE_SRC="$S/store/C2RKPlatformSupport.cpp $S/store/C2RKComponentStore.cpp"
OSAL_SRC=$(for f in C2RKChipCapDef C2RKLogger C2RKRgaDef C2RKMediaUtils C2RKGraphicBufferMapper C2RKVdecExtendFeature C2RKPropsDef C2RKDmaBufSync C2RKDumpStateService; do echo $S/component/osal/$f.cpp; done)
BASE_SRC="$S/component/base/C2RKComponent.cpp $S/component/base/C2RKInterface.cpp"
VIDEO_SRC=$(for f in C2RKMpiDec C2RKMpiEnc C2RKExtendParameters C2RKCodecMapper C2RKMlvecLegacy C2RKBitReader C2RKNaluParser C2RKTunneledSession C2RKMpiRoiUtils; do echo $S/component/video/$f.cpp; done)
YOLO_SRC="$S/component/video/yolov5/C2RKRknnWrapper.cpp $S/component/video/yolov5/C2RKPostProcess.cpp $S/component/video/yolov5/C2RKYolov5Session.cpp"
FACT_SRC="$S/component/C2RKComponentFactory.cpp"
SVC_SRC="$S/services/vendor.cpp"

ALL="$STORE_SRC $OSAL_SRC $BASE_SRC $VIDEO_SRC $YOLO_SRC $FACT_SRC $SVC_SRC"
fail=0
for s in $ALL; do
  compile $s $O/$(basename $s .cpp).o &
  while [ $(jobs -r | wc -l) -ge 4 ]; do sleep 0.5; done
done
wait
for s in $ALL; do [ -f $O/$(basename $s .cpp).o ] || { fail=1; echo "MISSING OBJ $s"; head -20 $O/$(basename $s .cpp).o.log; }; done
[ $fail = 0 ] || exit 1
echo COMPILE_OK
[ "$1" = compile ] && exit 0

# ---------- stubs for libmpp.so / librga.so (device provides the real ones) ----------
bash $R/mkstubs.sh || exit 1

LDCOMMON="-fuse-ld=lld -nostdlib -Wl,-z,noexecstack -Wl,-z,relro -Wl,-z,now -Wl,--hash-style=gnu -Wl,--build-id=sha1 -Wl,--gc-sections -Wl,-z,max-page-size=16384 -Wl,--as-needed -L$L"
TAIL="-lc++ $BUILTINS -lc -lm -ldl"

link_so() { # name soname objs... -- libs
  local out=$1; shift
  nice -n 10 $CXX $LDCOMMON -shared -Wl,-soname,$out -Wl,--no-undefined -o $OUT/unstripped/$out \
    $NDKLIB/crtbegin_so.o "$@" $TAIL $NDKLIB/crtend_so.o
}

STORE_O=$(objs_of x $STORE_SRC)
link_so libcodec2_rk_store.so $STORE_O \
  -lcodec2_hidl@1.0 -lcodec2_hidl@1.1 -lcodec2_vndk -lcodec2 -lhidlbase -lutils -lcutils -llog -lbase \
  -l:android.hardware.media.c2@1.0.so -l:android.hardware.media.c2@1.1.so -lmpp -ldmabufheap -lstagefright_foundation

COMP_O=$(objs_of x $FACT_SRC $OSAL_SRC $BASE_SRC $VIDEO_SRC $YOLO_SRC)
link_so libcodec2_rk_component.so $COMP_O -L$OUT/unstripped \
  -lcodec2_rk_store -lrga -lui -lhidlbase -lhardware -lsfplugin_ccodec_utils -lgralloctypes -l:android.hardware.graphics.mapper@4.0.so -lmpp \
  -lcodec2_vndk -lcodec2 -lcutils -llog -lbase -lutils -lstagefright_foundation -lnativewindow

nice -n 10 $CXX $LDCOMMON -pie -Wl,--no-undefined -Wl,-dynamic-linker,/system/bin/linker64 -o $OUT/unstripped/android.hardware.media.c2@1.1-service \
  $NDKLIB/crtbegin_dynamic.o $(objs_of x $SVC_SRC) -L$OUT/unstripped -lcodec2_rk_store \
  -lavservices_minijail -lbinder -lstagefright_foundation -lcodec2_hidl@1.0 -lcodec2_hidl@1.1 -lcodec2_vndk -lcodec2 \
  -l:android.hardware.media.c2@1.0.so -l:android.hardware.media.c2@1.1.so -lhidlbase -lutils -lcutils -llog -lbase \
  $TAIL $NDKLIB/crtend_android.o
echo LINK_OK
__EOF_HELPER__
cat > $R/mkstubs.sh <<'__EOF_HELPER__'
#!/bin/bash
# Create link-time stub libmpp.so / librga.so (SONAME libmpp.so / librga.so) exporting exactly the
# symbols our objects need that no real linked library provides. At runtime the device's real libs are used.
set -e
R=/root/c2build; O=$R/obj; L=$R/linklibs; NM=llvm-nm-18
W=$R/stubs; mkdir -p $W
$NM -u --format=just-symbols $O/*.o | sort -u > $W/undef.txt
$NM --defined-only --format=just-symbols $O/*.o | sort -u > $W/defobj.txt
for f in $L/*.so; do case $f in */libmpp.so|*/librga.so) continue;; esac; $NM -D --defined-only --format=just-symbols "$f" 2>/dev/null; done | sed 's/@.*//' | sort -u > $W/deflibs.txt
comm -23 $W/undef.txt $W/defobj.txt | grep -vx __dso_handle | comm -23 - $W/deflibs.txt > $W/missing.txt
# classify: MPP API vs RGA API
grep -E '^(mpp_|mpi_|vpu_|_Z.*mpp|MppEnc|mpp)' $W/missing.txt > $W/mpp.txt || true
grep -E '^(wrapbuffer|releasebuffer|importbuffer|_Z.*wrapbuffer|c_Rk|RgaInit|RgaDeInit|RgaBlit|RgaCollorFill|RgaFlush|im[A-Za-z_]+|_Z.*(Rga|im[a-z]+|rga|RockchipRga)|rga)' $W/missing.txt | grep -vxFf $W/mpp.txt > $W/rga.txt || true
cat $W/mpp.txt $W/rga.txt | sort > $W/classified.txt
comm -23 $W/missing.txt $W/classified.txt > $W/unclassified.txt
echo "mpp: $(wc -l < $W/mpp.txt)  rga: $(wc -l < $W/rga.txt)  unclassified: $(wc -l < $W/unclassified.txt)"
if [ -s $W/unclassified.txt ]; then echo "UNCLASSIFIED (unresolved) symbols:"; cat $W/unclassified.txt; exit 1; fi
mk() { # name listfile
  { echo '.text'; while read s; do echo ".globl \"$s\""; echo ".type \"$s\",%function"; echo "\"$s\": ret"; done < $2; } > $W/$1.S
  clang-18 --target=aarch64-linux-android34 -c $W/$1.S -o $W/$1.o
  ld.lld-18 -shared -soname $1.so -o $L/$1.so $W/$1.o
}
mk libmpp $W/mpp.txt
mk librga $W/rga.txt
echo STUBS_OK
__EOF_HELPER__
cat > $R/host/logshim.cpp <<'__EOF_HELPER__'
// minimal host liblog shim for building libbase/hidl-gen
#include <android/log.h>
#include <stdio.h>
#include <stdarg.h>
#include <string.h>
#include <stdlib.h>
extern "C" {
static __android_logger_function g_logger;
static __android_aborter_function g_aborter;
static int g_min = ANDROID_LOG_INFO;
void __android_log_write_log_message(struct __android_log_message* m) {
  if (g_logger) { g_logger(m); return; }
  fprintf(stderr, "%s: %s\n", m->tag ? m->tag : "", m->message);
}
void __android_log_set_logger(__android_logger_function f) { g_logger = f; }
void __android_log_logd_logger(const struct __android_log_message* m) { fprintf(stderr, "%s\n", m->message); }
void __android_log_stderr_logger(const struct __android_log_message* m) { fprintf(stderr, "%s\n", m->message); }
void __android_log_set_aborter(__android_aborter_function f) { g_aborter = f; }
void __android_log_call_aborter(const char* msg) { if (g_aborter) g_aborter(msg); else abort(); }
void __android_log_default_aborter(const char*) { abort(); }
int __android_log_is_loggable(int prio, const char*, int def) { return prio >= (def > 0 ? def : g_min); }
int __android_log_is_loggable_len(int prio, const char*, size_t, int def) { return prio >= (def > 0 ? def : g_min); }
int32_t __android_log_set_minimum_priority(int32_t p) { int o = g_min; g_min = p; return o; }
int32_t __android_log_get_minimum_priority() { return g_min; }
void __android_log_set_default_tag(const char*) {}
int __android_log_buf_print(int, int, const char*, const char* fmt, ...) { va_list a; va_start(a, fmt); vfprintf(stderr, fmt, a); va_end(a); fputc('\n', stderr); return 0; }
int __android_log_print(int, const char*, const char* fmt, ...) { va_list a; va_start(a, fmt); vfprintf(stderr, fmt, a); va_end(a); fputc('\n', stderr); return 0; }
int __android_log_write(int, const char*, const char* m) { fprintf(stderr, "%s\n", m); return 0; }
void __android_log_assert(const char*, const char*, const char* fmt, ...) { va_list a; va_start(a, fmt); if (fmt) vfprintf(stderr, fmt, a); va_end(a); abort(); }
}
__EOF_HELPER__

bash $R/fetch_aosp.sh
bash $R/build_hidlgen.sh
[ -d gen/hidl/android/hardware/media/c2/1.1 ] || bash $R/gen_hidl.sh
bash $R/compile.sh

# ---------- strip + report ----------
mkdir -p out
for f in android.hardware.media.c2@1.1-service libcodec2_rk_store.so libcodec2_rk_component.so; do
  llvm-strip-18 --strip-unneeded -o out/$f out/unstripped/$f
done
{
  for f in android.hardware.media.c2@1.1-service libcodec2_rk_store.so libcodec2_rk_component.so; do
    echo "===== $f ($(stat -c %s out/$f) bytes stripped)"
    echo "--- dynamic section"; llvm-readelf-18 -d out/$f | grep -E 'NEEDED|SONAME|RUNPATH|FLAGS'
    echo "--- undefined dynamic symbols"; llvm-readelf-18 --dyn-syms -W out/$f | awk '$7=="UND" && $8!="" {print $8}'
    echo
  done
} > out/deps.txt
echo BUILD_DONE; ls -la out
