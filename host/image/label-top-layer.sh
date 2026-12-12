#!/usr/bin/env bash
# 给镜像最上面新叠的那一层按镜像自己的 file_contexts 打 SELinux 标签（setfiles），可选核对某个文件的标签。
# Docker COPY 进去的文件没有标签，强制 SELinux 下安卓读不了 / 起不来（踩坑 #150/#183/#258）。
# 只给最上层打，不碰和正式镜像共用的底层（踩坑 #144 教训）。
# 各个「往镜像里加东西」的脚本共用这一份（功能只做一份）。
# 用法：bash host/image/label-top-layer.sh <镜像> [<容器内路径> <标签里要有的字样>]...
set -euo pipefail
die() { printf '[label] 错误：%s\n' "$*" >&2; exit 1; }
img=${1:?用法：label-top-layer.sh <镜像> [路径 期望标签]...}; shift
B=${PP_BUILD:-/opt/prism-phone}
if [ "$B" = /opt/prism-phone ] && mountpoint -q /mmc 2>/dev/null; then B=/mmc/pp-build; fi
aptc="$B/kmod/aptcache"; mkdir -p "$aptc"
docker image inspect debian:12-slim >/dev/null 2>&1 || die "缺 debian:12-slim 镜像（setfiles 要用）"
W=$(mktemp -d "$B/tmp-label.XXXX"); trap 'rm -rf "$W"' EXIT
cid=$(docker create "$img" /system/bin/sh)
docker cp "$cid:/vendor/etc/selinux/precompiled_sepolicy" "$W/policy" >/dev/null || { docker rm "$cid" >/dev/null; die "没有 precompiled_sepolicy"; }
: > "$W/file_contexts"
for f in /system/etc/selinux/plat_file_contexts /system_ext/etc/selinux/system_ext_file_contexts \
         /product/etc/selinux/product_file_contexts /vendor/etc/selinux/vendor_file_contexts /odm/etc/selinux/odm_file_contexts; do
  docker cp "$cid:$f" "$W/fc.part" >/dev/null 2>&1 && cat "$W/fc.part" >> "$W/file_contexts" || true
done
rm -f "$W/fc.part"; docker rm "$cid" >/dev/null
up=$(docker image inspect -f '{{.GraphDriver.Data.UpperDir}}' "$img")
echo "$up" > "$W/layers"
DR=$(docker info -f '{{.DockerRootDir}}')
docker run --rm --privileged --platform linux/arm64 -v "$W:/w" -v "$DR:$DR" -v "$aptc:/aptc" debian:12-slim bash -ec '
  apt-get install -y -qq --no-install-recommends -o Dir::Cache::Archives=/aptc policycoreutils python3 >/dev/null 2>&1 || { apt-get update -qq >/dev/null 2>&1; apt-get install -y -qq --no-install-recommends -o Dir::Cache::Archives=/aptc policycoreutils python3 >/dev/null 2>&1; }
  mount -t selinuxfs selinuxfs /sys/fs/selinux
  python3 -c "import os; d=open(\"/w/policy\",\"rb\").read(); fd=os.open(\"/sys/fs/selinux/load\",os.O_WRONLY); assert os.write(fd,d)==len(d); os.close(fd)"
  while read -r L; do [ -d "$L" ] || continue; setfiles -F -r "$L" /w/file_contexts "$L" 2>&1 | grep -v "Could not set context\|No such file" | tail -3 || true; done < /w/layers
'
while [ $# -ge 2 ]; do
  lbl=$(python3 -c "import os,sys; print(os.getxattr(sys.argv[1],'security.selinux').rstrip(b'\x00').decode())" "$up/${1#/}" 2>/dev/null || echo "<无>")
  printf '[label] %s = %s\n' "$1" "$lbl"
  case "$lbl" in *"$2"*) : ;; *) die "$1 标签不对（$lbl，应含 $2）" ;; esac
  shift 2
done
