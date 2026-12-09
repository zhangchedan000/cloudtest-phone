#!/usr/bin/env bash
# 给 Redroid 镜像装「摄像头喂帧注入器」，产出 <原镜像>-camfeed，带标签 prism.camfeed=1。
#
# 注入方式（踩坑：provider 是 AT_SECURE 进程，bionic 对它忽略 LD_PRELOAD，所以【不能】靠
# init setenv LD_PRELOAD）：
#   1) 把 host/camfeed/out/libcam_scene_ext.so 放进 /vendor/lib64/（编译时带 -z global = DF_1_GLOBAL，
#      这样它即便作为普通依赖被加载，符号也进「全局组」、能抢占后 dlopen 的 impl）。
#   2) 用 patchelf 把它加成 provider 启动时就加载的 libgooglecamerahal.so 的 DT_NEEDED。
#      开机 → provider 载 libgooglecamerahal.so → 连带载我们的 .so（全局）→ 抢占 EmulatedScene
#      取像素三函数（见 camfeed.cpp）。AT_SECURE 挡不住 DT_NEEDED，所以这条通。
#
# 默认行为不变：没配自定义画面（帧文件 /data/vendor/pp_camfeed/frame.ppcf 不存在）时，注入器走
# 「被动模式」dlsym 原实现、原样委托，摄像头还是原场景。管家写上帧文件才换成我们的图/视频。
# 纯色验证：PP_CAM_SOLID=ff00ff 环境变量会往 provider .rc 塞 setenv（env 不受 AT_SECURE 影响）。
#
# ★SELinux：Docker COPY 的文件没标签 → 强制模式下 linker 载不了。COPY 完用 setfiles 按镜像
#   自己的 file_contexts 给新层打标签。/vendor/lib64/*.so 命中 vendor_file，provider 域能载。
#
# 用法（root，ARM64 宿主机，有 docker + debian:12-slim + apt 缓存）：
#   bash host/build-camfeed-image.sh prism-redroid-mali:16-gms-wifi-tel-apps
#   PP_CAM_SOLID=ff00ff bash host/build-camfeed-image.sh <镜像>   # 产出的镜像纯色验证
set -euo pipefail
log() { printf '[camfeed] %s\n' "$*"; }
die() { printf '[camfeed] 错误：%s\n' "$*" >&2; exit 1; }
[ "$(id -u)" = 0 ] || die "请用 root 运行"
command -v docker >/dev/null || die "缺 docker"

base=${1:?用法：build-camfeed-image.sh <镜像>}
docker image inspect "$base" >/dev/null 2>&1 || die "基础镜像不在：$base"
here=$(cd "$(dirname "$0")" && pwd)
lib="$here/camfeed/out/libcam_scene_ext.so"
[ -s "$lib" ] || die "缺 $lib（先跑 host/build-camfeed-hal.sh）"
command -v readelf >/dev/null && { readelf -h "$lib" | grep -q 'AArch64' || die "$lib 不是 arm64 ELF"; }

B=${PP_BUILD:-/opt/prism-phone}
if [ "$B" = /opt/prism-phone ] && mountpoint -q /mmc 2>/dev/null; then B=/mmc/pp-build; fi
mkdir -p "$B"; aptc="$B/kmod/aptcache"; mkdir -p "$aptc"
docker image inspect debian:12-slim >/dev/null 2>&1 || die "缺 debian:12-slim 镜像"

W=$(mktemp -d "$B/tmp-camfeed.XXXX"); trap 'rm -rf "$W"' EXIT
ctx="$W/ctx"; mkdir -p "$ctx/vendor/lib64"
install -m 0644 "$lib" "$ctx/vendor/lib64/libcam_scene_ext.so"

# 取注入目标 libgooglecamerahal.so（provider 启动必载的直接 NEEDED）。
cid=$(docker create "$base" /system/bin/sh)
halpath=$(docker export "$cid" 2>/dev/null | tar -tf - 2>/dev/null \
  | grep -E '^vendor/lib64/libgooglecamerahal\.so$' | head -1 || true)
[ -n "$halpath" ] || { docker rm "$cid" >/dev/null; die "镜像里找不到 /vendor/lib64/libgooglecamerahal.so"; }
docker cp "$cid:/$halpath" "$ctx/$halpath" >/dev/null || { docker rm "$cid">/dev/null; die "取 libgooglecamerahal.so 失败"; }
# 可选：PP_CAM_SOLID 时往 provider .rc 塞 setenv（env 不受 AT_SECURE 影响）
rcpath=""
if [ -n "${PP_CAM_SOLID:-}" ]; then
  rcpath=$(docker export "$cid" 2>/dev/null | tar -tf - 2>/dev/null \
    | grep -E '^vendor/etc/init/android\.hardware\.camera\.provider@[0-9.]+-service\.rc$' | head -1 || true)
  if [ -n "$rcpath" ]; then
    mkdir -p "$ctx/vendor/etc/init"
    docker cp "$cid:/$rcpath" "$W/provider.rc" >/dev/null
    awk -v s="    setenv PP_CAM_SOLID ${PP_CAM_SOLID}" '
      {print} /^service .*camera\.provider/ && !done {print s; done=1}' "$W/provider.rc" > "$ctx/$rcpath"
  fi
fi
docker rm "$cid" >/dev/null
log "注入目标：$halpath"

# patchelf --add-needed（在 debian 容器里，arm64）
log "patchelf 给 libgooglecamerahal.so 加 NEEDED libcam_scene_ext.so"
docker run --rm --platform linux/arm64 -v "$W:/w" -v "$aptc:/aptc" debian:12-slim bash -ec '
  apt-get install -y -qq --no-install-recommends -o Dir::Cache::Archives=/aptc patchelf >/dev/null 2>&1 || { apt-get update -qq >/dev/null 2>&1; apt-get install -y -qq --no-install-recommends -o Dir::Cache::Archives=/aptc patchelf >/dev/null 2>&1; }
  patchelf --add-needed libcam_scene_ext.so /w/ctx/'"$halpath"'
  echo "NEEDED 校验："; patchelf --print-needed /w/ctx/'"$halpath"' | grep -n libcam_scene_ext
'

out="${base}-camfeed"
printf 'FROM %s\nLABEL prism.camfeed=1\nCOPY ctx/ /\n' "$base" > "$W/Dockerfile"
log "构建 $out（基于 $base）"
(cd "$W" && docker build -q -t "$out" .) >/dev/null

# ---- setfiles 给新层打标签 ----
cid=$(docker create "$out" /system/bin/sh)
docker cp "$cid:/vendor/etc/selinux/precompiled_sepolicy" "$W/policy" >/dev/null || { docker rm "$cid">/dev/null; die "没有 precompiled_sepolicy"; }
: > "$W/file_contexts"
for f in /system/etc/selinux/plat_file_contexts /system_ext/etc/selinux/system_ext_file_contexts \
         /product/etc/selinux/product_file_contexts /vendor/etc/selinux/vendor_file_contexts /odm/etc/selinux/odm_file_contexts; do
  docker cp "$cid:$f" "$W/fc.part" >/dev/null 2>&1 && cat "$W/fc.part" >> "$W/file_contexts" || true
done
rm -f "$W/fc.part"; docker rm "$cid" >/dev/null
docker image inspect -f '{{.GraphDriver.Data.UpperDir}}' "$out" > "$W/layers"
DR=$(docker info -f '{{.DockerRootDir}}')
log "给新层打 SELinux 标签（setfiles）"
docker run --rm --privileged --platform linux/arm64 -v "$W:/w" -v "$DR:$DR" -v "$aptc:/aptc" debian:12-slim bash -ec '
  apt-get install -y -qq --no-install-recommends -o Dir::Cache::Archives=/aptc policycoreutils python3 >/dev/null 2>&1 || { apt-get update -qq >/dev/null 2>&1; apt-get install -y -qq --no-install-recommends -o Dir::Cache::Archives=/aptc policycoreutils python3 >/dev/null 2>&1; }
  mount -t selinuxfs selinuxfs /sys/fs/selinux
  python3 -c "import os; d=open(\"/w/policy\",\"rb\").read(); fd=os.open(\"/sys/fs/selinux/load\",os.O_WRONLY); assert os.write(fd,d)==len(d); os.close(fd)"
  while read -r L; do [ -d "$L" ] || continue; setfiles -F -r "$L" /w/file_contexts "$L" 2>&1 | grep -v "Could not set context\|No such file" | tail -3 || true; done < /w/layers
'
up=$(docker image inspect -f '{{.GraphDriver.Data.UpperDir}}' "$out")
getx() { python3 -c "import os,sys; print(os.getxattr(sys.argv[1],'security.selinux').rstrip(b'\x00').decode())" "$1" 2>/dev/null || echo "<无>"; }
log "标签：camfeed.so=$(getx "$up/vendor/lib64/libcam_scene_ext.so")  hal.so=$(getx "$up/$halpath")"
case "$(getx "$up/vendor/lib64/libcam_scene_ext.so")" in *vendor_file*) : ;; *) die "camfeed.so 标签不对" ;; esac
case "$(getx "$up/$halpath")" in *vendor_file*) : ;; *) die "libgooglecamerahal.so 标签不对" ;; esac
log "完成：$out"
echo "$out"
