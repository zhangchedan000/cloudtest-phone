#!/usr/bin/env bash
# 给 Redroid 镜像装「摄像头喂帧注入器」，产出 <原镜像>-camfeed，带标签 prism.camfeed=1。
#
# 干了两件事：
#   1) 把 host/camfeed/out/libpp_camfeed.so 放进 /vendor/lib64/。
#   2) 在摄像头 provider 的 init .rc 的 service 段里加一行
#        setenv LD_PRELOAD /vendor/lib64/libpp_camfeed.so
#      让 provider 进程启动时预载我们的库，抢占 EmulatedScene 取像素函数（见 camfeed.cpp）。
#
# 默认行为不变：没配自定义画面（帧文件 /data/vendor/pp_camfeed/frame.ppcf 不存在）时，
# 注入器走「被动模式」原样委托给原实现，摄像头还是原来的测试场景。管家写上帧文件才切到喂帧。
# 纯色验证：provider .rc 里再加 `setenv PP_CAM_SOLID ff00ff` 就整屏品红，用来验证注入链通不通。
#
# ★SELinux（踩坑 #219 同理）：Docker COPY 进来的文件没有 SELinux 标签，强制模式下 init 读不了 .rc、
#   linker 载不了 .so。所以 COPY 完必须在加载了本镜像策略的临时容器里用 setfiles 按镜像自己的
#   file_contexts 给新层打标签。/vendor/lib64/*.so 命中通用 vendor_file 规则，provider 域能载；
#   .rc 路径本来就在 file_contexts 里，不用补 fc。
#
# 用法（root，ARM64 宿主机，有 docker + debian:12-slim + apt 缓存）：
#   bash host/build-camfeed-image.sh prism-redroid-mali:16-gms-wifi-tel-apps
#   PP_CAM_SOLID=ff00ff bash host/build-camfeed-image.sh <镜像>   # 产出的镜像直接纯色验证模式
set -euo pipefail
log() { printf '[camfeed] %s\n' "$*"; }
die() { printf '[camfeed] 错误：%s\n' "$*" >&2; exit 1; }
[ "$(id -u)" = 0 ] || die "请用 root 运行"
command -v docker >/dev/null || die "缺 docker"

base=${1:?用法：build-camfeed-image.sh <镜像>}
docker image inspect "$base" >/dev/null 2>&1 || die "基础镜像不在：$base"
here=$(cd "$(dirname "$0")" && pwd)
lib="$here/camfeed/out/libpp_camfeed.so"
[ -s "$lib" ] || die "缺 $lib（先跑 host/build-camfeed-hal.sh）"
command -v readelf >/dev/null && { readelf -h "$lib" | grep -q 'AArch64' || die "$lib 不是 arm64 ELF"; }

B=${PP_BUILD:-/opt/prism-phone}
if [ "$B" = /opt/prism-phone ] && mountpoint -q /mmc 2>/dev/null; then B=/mmc/pp-build; fi
mkdir -p "$B"; aptc="$B/kmod/aptcache"; mkdir -p "$aptc"
docker image inspect debian:12-slim >/dev/null 2>&1 || die "缺 debian:12-slim 镜像（打标签要用）"

W=$(mktemp -d "$B/tmp-camfeed.XXXX"); trap 'rm -rf "$W"' EXIT
ctx="$W/ctx"; mkdir -p "$ctx/vendor/lib64" "$ctx/vendor/etc/init"
install -m 0644 "$lib" "$ctx/vendor/lib64/libpp_camfeed.so"

# 找到摄像头 provider 的 init .rc（版本不写死：2.6/2.7 都认）。
cid=$(docker create "$base" /system/bin/sh)
rcpath=$(docker export "$cid" 2>/dev/null | tar -tf - 2>/dev/null \
  | grep -E '^vendor/etc/init/android\.hardware\.camera\.provider@[0-9.]+-service\.rc$' | head -1 || true)
[ -n "$rcpath" ] || { docker rm "$cid" >/dev/null; die "镜像里找不到摄像头 provider 的 .rc"; }
docker cp "$cid:/$rcpath" "$W/provider.rc" >/dev/null || { docker rm "$cid">/dev/null; die "取 $rcpath 失败"; }
docker rm "$cid" >/dev/null
log "provider .rc：$rcpath"

# 在 service 段头后插入 setenv 行（幂等）。service 行后紧跟缩进的 setenv，归属该服务。
python3 - "$W/provider.rc" "$W/provider.rc.new" "${PP_CAM_SOLID:-}" <<'PY'
import sys
src, dst, solid = sys.argv[1], sys.argv[2], sys.argv[3]
lines = open(src, encoding='utf-8', errors='replace').read().splitlines()
out, injected = [], False
preload = "    setenv LD_PRELOAD /vendor/lib64/libpp_camfeed.so"
solidln = f"    setenv PP_CAM_SOLID {solid}" if solid else None
# 已经有就不重复加
has_preload = any('LD_PRELOAD' in l and 'libpp_camfeed' in l for l in lines)
for l in lines:
    out.append(l)
    if not injected and l.startswith('service ') and 'camera.provider' in l:
        if not has_preload:
            out.append(preload)
        if solidln and not any('PP_CAM_SOLID' in x for x in lines):
            out.append(solidln)
        injected = True
if not injected:
    sys.exit("没找到 camera.provider 的 service 段，无法注入")
open(dst, 'w', encoding='utf-8').write("\n".join(out) + "\n")
PY
install -m 0644 "$W/provider.rc.new" "$ctx/$rcpath"
log "注入后的 .rc："; sed 's/^/    | /' "$ctx/$rcpath"

out="${base}-camfeed"
printf 'FROM %s\nLABEL prism.camfeed=1\nCOPY ctx/ /\n' "$base" > "$W/Dockerfile"
log "构建 $out（基于 $base）"
(cd "$W" && docker build -q -t "$out" .) >/dev/null

# ---- 按镜像自己的 file_contexts 给新层 setfiles 打标签（照 build-nfc-image.sh）----
cid=$(docker create "$out" /system/bin/sh)
docker cp "$cid:/vendor/etc/selinux/precompiled_sepolicy" "$W/policy" >/dev/null || { docker rm "$cid">/dev/null; die "镜像里没有 precompiled_sepolicy"; }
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
  apt-get update -qq >/dev/null 2>&1; apt-get install -y -qq --no-install-recommends -o Dir::Cache::Archives=/aptc policycoreutils python3 >/dev/null 2>&1
  mount -t selinuxfs selinuxfs /sys/fs/selinux
  python3 -c "import os; d=open(\"/w/policy\",\"rb\").read(); fd=os.open(\"/sys/fs/selinux/load\",os.O_WRONLY); assert os.write(fd,d)==len(d); os.close(fd)"
  while read -r L; do [ -d "$L" ] || continue; setfiles -F -r "$L" /w/file_contexts "$L" 2>&1 | grep -v "Could not set context\|No such file" | tail -3 || true; done < /w/layers
'
# 校验：.so 标成 vendor_file（provider 域能载），.rc 有标签
up=$(docker image inspect -f '{{.GraphDriver.Data.UpperDir}}' "$out")
getx() { python3 -c "import os,sys; print(os.getxattr(sys.argv[1],'security.selinux').rstrip(b'\x00').decode())" "$1" 2>/dev/null || echo "<无>"; }
slbl=$(getx "$up/vendor/lib64/libpp_camfeed.so")
rlbl=$(getx "$up/$rcpath")
log "标签：so=$slbl  rc=$rlbl"
case "$slbl" in *vendor_file*|*hal_camera*|*same_process*) : ;; *) die "so 标签可疑（$slbl），provider 可能载不了" ;; esac
case "$rlbl" in "<无>"|"") die ".rc 没打上标签" ;; esac
grep -q 'libpp_camfeed' "$up/$rcpath" || die ".rc 里没有 LD_PRELOAD 注入行"
log "完成：$out"
echo "$out"
