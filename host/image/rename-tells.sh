#!/usr/bin/env bash
# 把生产镜像里残留的 4 类产品名文件换成真机样式名（App/日志可见面去痕迹）：
#   /vendor/etc/init/nfc-service-prism.rc                       -> android.hardware.nfc-service.default.rc
#   /vendor/lib64/libpp_camfeed.so                              -> libcam_scene_ext.so（并重打 libgooglecamerahal.so 的 DT_NEEDED）
#   /vendor/lib64/libppclock.so                                 -> libwifi_timefix.so（并把 wifi-supplicant.rc 的 LD_PRELOAD 路径同步改）
#   /vendor/etc/vintf/manifest/android.hardware.radio.prism.xml -> android.hardware.radio.ril.xml（内容原样搬）
#
# 为什么要白障：这些文件早就烤进了生产镜像的提交层，Dockerfile 里 `RUN rm` 在这些安卓镜像上跑不起来
#   （linker/apex 没就位 → exec 失败，踩坑#206续）。所以用 overlay 白障（在顶层 UpperDir 放 mknod c 0 0
#   的字符设备）删旧文件，再 COPY 新文件 / 打补丁的 hal / 新 wifi-supplicant.rc，最后 setfiles 重打标签。
#   docker cp 和容器运行时都认白障（已实测开机正常）。原镜像备份为 <tag>-prerename（已存在则不覆盖）。
#   幂等：某类旧文件不在就跳过那类。只改镜像、不碰在跑的容器。
#
# 用法：bash host/image/rename-tells.sh <镜像tag> [--promote]
#   大临时文件放 $PPBUILD（默认 /mmc/pp-build，别用板子 3.5G 小根分区，踩坑#234）。
set -euo pipefail
log(){ printf '[rn] %s\n' "$*"; }
die(){ printf '[rn] 错误：%s\n' "$*" >&2; exit 1; }
[ "$(id -u)" = 0 ] || die "请用 root"
img=${1:?用法：rename-tells.sh <镜像tag> [--promote]}
PROMOTE=0; [ "${2:-}" = "--promote" ] && PROMOTE=1
docker image inspect "$img" >/dev/null 2>&1 || die "镜像不在：$img"

# 仓库根：本脚本在 <repo>/host/image/ 下
REPO="$(cd "$(dirname "$0")/../.." && pwd)"
NEWRC="$REPO/host/nfc/android.hardware.nfc-service.default.rc"
NEWSO="$REPO/host/camfeed/out/libcam_scene_ext.so"
NEWWIFIRC="$REPO/host/wifi/wifi-supplicant.rc"
WIFISRC="$REPO/host/wifi/ppclock.c"

B=${PPBUILD:-/mmc/pp-build}; aptc="$B/kmod/aptcache"; mkdir -p "$aptc"
docker image inspect debian:12-slim >/dev/null 2>&1 || die "缺 debian:12-slim"

W=$(mktemp -d "$B/tmp-rn.XXXX"); trap 'rm -rf "$W"' EXIT
ctx="$W/ctx"; mkdir -p "$ctx/vendor/etc/init" "$ctx/vendor/lib64" "$ctx/vendor/etc/vintf/manifest"

# ---- 探测 + 取需要的原文件 ----
cid=$(docker create "$img" /system/bin/sh)
pres(){ docker cp "$cid:$1" "$W/_p" >/dev/null 2>&1 && echo 1 || echo 0; }
has_nfc=$(pres /vendor/etc/init/nfc-service-prism.rc)
has_cam=$(pres /vendor/lib64/libpp_camfeed.so)
has_clk=$(pres /vendor/lib64/libppclock.so)
has_radio=$(pres /vendor/etc/vintf/manifest/android.hardware.radio.prism.xml)
log "$img  nfc=$has_nfc cam=$has_cam clk=$has_clk radio=$has_radio"
if [ "$has_nfc$has_cam$has_clk$has_radio" = "0000" ]; then docker rm "$cid">/dev/null; log "无旧文件，跳过"; exit 0; fi

docker cp "$cid:/vendor/etc/selinux/precompiled_sepolicy" "$W/policy" >/dev/null || { docker rm "$cid">/dev/null; die "没有 precompiled_sepolicy"; }
: > "$W/file_contexts"
for f in /system/etc/selinux/plat_file_contexts /system_ext/etc/selinux/system_ext_file_contexts \
         /product/etc/selinux/product_file_contexts /vendor/etc/selinux/vendor_file_contexts /odm/etc/selinux/odm_file_contexts; do
  docker cp "$cid:$f" "$W/fc.part" >/dev/null 2>&1 && cat "$W/fc.part" >> "$W/file_contexts" || true
done
rm -f "$W/fc.part"
[ "$has_cam" = 1 ] && { docker cp "$cid:/vendor/lib64/libgooglecamerahal.so" "$W/hal.so" >/dev/null || { docker rm "$cid">/dev/null; die "取 hal 失败"; }; }
[ "$has_radio" = 1 ] && { docker cp "$cid:/vendor/etc/vintf/manifest/android.hardware.radio.prism.xml" "$W/radio.xml" >/dev/null || { docker rm "$cid">/dev/null; die "取 radio.xml 失败"; }; }
docker rm "$cid" >/dev/null

# ---- 备新文件进 ctx ----
if [ "$has_nfc" = 1 ]; then [ -s "$NEWRC" ] || die "缺 $NEWRC"; install -m 0644 "$NEWRC" "$ctx/vendor/etc/init/android.hardware.nfc-service.default.rc"; fi
if [ "$has_radio" = 1 ]; then install -m 0644 "$W/radio.xml" "$ctx/vendor/etc/vintf/manifest/android.hardware.radio.ril.xml"; fi
if [ "$has_clk" = 1 ]; then
  [ -s "$WIFISRC" ] || die "缺 $WIFISRC"; [ -s "$NEWWIFIRC" ] || die "缺 $NEWWIFIRC"
  grep -q libwifi_timefix "$NEWWIFIRC" || die "$NEWWIFIRC 里 LD_PRELOAD 没指向新库"
  log "编译时钟垫片 libwifi_timefix.so（和 build-wifi-image.sh 同参数，带 -s 去源文件名）"
  cp "$WIFISRC" "$W/ppclock.c"
  docker run --rm --platform linux/arm64 -v "$W:/w" -v "$aptc:/aptc" debian:12-slim bash -ec '
    command -v gcc >/dev/null 2>&1 || apt-get install -y -qq --no-install-recommends -o Dir::Cache::Archives=/aptc gcc libc6-dev >/dev/null 2>&1 || { apt-get update -qq >/dev/null 2>&1; apt-get install -y -qq --no-install-recommends -o Dir::Cache::Archives=/aptc gcc libc6-dev >/dev/null 2>&1; }
    gcc -shared -fPIC -nostdlib -O2 -s -Wl,-z,max-page-size=16384 -Wl,--hash-style=both -Wl,-soname,libwifi_timefix.so -o /w/libwifi_timefix.so /w/ppclock.c'
  [ -s "$W/libwifi_timefix.so" ] || die "编译 libwifi_timefix.so 失败"
  install -m 0644 "$W/libwifi_timefix.so" "$ctx/vendor/lib64/libwifi_timefix.so"
  install -m 0644 "$NEWWIFIRC"  "$ctx/vendor/etc/init/wifi-supplicant.rc"
fi
if [ "$has_cam" = 1 ]; then
  [ -s "$NEWSO" ] || die "缺 $NEWSO"; install -m 0644 "$NEWSO" "$ctx/vendor/lib64/libcam_scene_ext.so"
  log "patchelf 重打 libgooglecamerahal.so 的 DT_NEEDED"
  docker run --rm --platform linux/arm64 -v "$W:/w" -v "$aptc:/aptc" debian:12-slim bash -ec '
    apt-get install -y -qq --no-install-recommends -o Dir::Cache::Archives=/aptc patchelf >/dev/null 2>&1 || { apt-get update -qq >/dev/null 2>&1; apt-get install -y -qq --no-install-recommends -o Dir::Cache::Archives=/aptc patchelf >/dev/null 2>&1; }
    while patchelf --print-needed /w/hal.so | grep -q "^libpp_camfeed.so$"; do patchelf --remove-needed libpp_camfeed.so /w/hal.so; done
    patchelf --print-needed /w/hal.so | grep -q "^libcam_scene_ext.so$" || patchelf --add-needed libcam_scene_ext.so /w/hal.so
  '
  install -m 0644 "$W/hal.so" "$ctx/vendor/lib64/libgooglecamerahal.so"
fi

# ---- 构建覆盖层 ----
out="$img-rn-wip"
printf 'FROM %s\nCOPY ctx/ /\n' "$img" > "$W/Dockerfile"
log "构建 $out"; (cd "$W" && docker build -q -t "$out" .) >/dev/null

# ---- setfiles 打标签 ----
docker image inspect -f '{{.GraphDriver.Data.UpperDir}}' "$out" > "$W/layers"
DR=$(docker info -f '{{.DockerRootDir}}')
log "setfiles 打标签"
docker run --rm --privileged --platform linux/arm64 -v "$W:/w" -v "$DR:$DR" -v "$aptc:/aptc" debian:12-slim bash -ec '
  apt-get install -y -qq --no-install-recommends -o Dir::Cache::Archives=/aptc policycoreutils python3 >/dev/null 2>&1 || { apt-get update -qq >/dev/null 2>&1; apt-get install -y -qq --no-install-recommends -o Dir::Cache::Archives=/aptc policycoreutils python3 >/dev/null 2>&1; }
  mount -t selinuxfs selinuxfs /sys/fs/selinux 2>/dev/null || true
  python3 -c "import os; d=open(\"/w/policy\",\"rb\").read(); fd=os.open(\"/sys/fs/selinux/load\",os.O_WRONLY); assert os.write(fd,d)==len(d); os.close(fd)"
  while read -r L; do [ -d "$L" ] || continue; setfiles -F -r "$L" /w/file_contexts "$L" 2>&1 | grep -v "Could not set context\|No such file" | tail -3 || true; done < /w/layers
'

# ---- 白障删旧文件（setfiles 之后）----
UP=$(docker image inspect -f '{{.GraphDriver.Data.UpperDir}}' "$out"); [ -d "$UP" ] || die "拿不到 upperdir"
wh(){ rm -f "$UP/$1"; mknod "$UP/$1" c 0 0; }
[ "$has_nfc" = 1 ]   && wh vendor/etc/init/nfc-service-prism.rc
[ "$has_cam" = 1 ]   && wh vendor/lib64/libpp_camfeed.so
[ "$has_clk" = 1 ]   && wh vendor/lib64/libppclock.so
[ "$has_radio" = 1 ] && wh vendor/etc/vintf/manifest/android.hardware.radio.prism.xml

# ---- 验证（docker cp 探针，不开机）----
log "验证 $out"
cid=$(docker create "$out" /system/bin/sh); fail=0
gone(){ docker cp "$cid:$1" "$W/v" >/dev/null 2>&1 && { echo "  ❌ 旧 $1 还在"; fail=1; } || echo "  ✅ 旧 $(basename $1) 已消失"; }
here_(){ docker cp "$cid:$1" "$W/v" >/dev/null 2>&1 && echo "  ✅ 新 $(basename $1) 在" || { echo "  ❌ 新 $1 不在"; fail=1; }; }
if [ "$has_nfc" = 1 ]; then gone /vendor/etc/init/nfc-service-prism.rc; here_ /vendor/etc/init/android.hardware.nfc-service.default.rc; fi
if [ "$has_radio" = 1 ]; then gone /vendor/etc/vintf/manifest/android.hardware.radio.prism.xml; here_ /vendor/etc/vintf/manifest/android.hardware.radio.ril.xml; fi
if [ "$has_clk" = 1 ]; then
  gone /vendor/lib64/libppclock.so; here_ /vendor/lib64/libwifi_timefix.so
  docker cp "$cid:/vendor/etc/init/wifi-supplicant.rc" "$W/wrc" >/dev/null 2>&1 && { grep -q libwifi_timefix "$W/wrc" && echo "  ✅ wifi-supplicant.rc LD_PRELOAD 指向新库" || { echo "  ❌ wifi-supplicant.rc 仍指向旧库"; fail=1; }; }
fi
if [ "$has_cam" = 1 ]; then
  gone /vendor/lib64/libpp_camfeed.so; here_ /vendor/lib64/libcam_scene_ext.so
  docker cp "$cid:/vendor/lib64/libgooglecamerahal.so" "$W/v5" >/dev/null 2>&1 && {
    n=$(readelf -d "$W/v5" 2>/dev/null | grep -i NEEDED)
    echo "$n" | grep -q libpp_camfeed && { echo "  ❌ hal 仍 NEEDED libpp_camfeed"; fail=1; } || echo "  ✅ hal 不再 NEEDED libpp_camfeed"
    echo "$n" | grep -q libcam_scene_ext && echo "  ✅ hal NEEDED libcam_scene_ext" || { echo "  ❌ hal 没 NEEDED libcam_scene_ext"; fail=1; }
  }
fi
docker rm "$cid" >/dev/null
[ "$fail" = 0 ] || die "验证不过，不 promote（$out 留着排查）"
log "验证通过：$out"

if [ "$PROMOTE" = 1 ]; then
  docker image inspect "$img-prerename" >/dev/null 2>&1 || { docker tag "$img" "$img-prerename"; log "备份 $img -> $img-prerename"; }
  docker tag "$out" "$img"; log "已 promote $out -> $img"
fi
log "完成 $img"
