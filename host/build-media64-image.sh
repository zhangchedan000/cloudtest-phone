#!/usr/bin/env bash
# 给带谷歌商店的镜像换上 64 位 mediaserver，产出 <原镜像>-media64（踩坑 #288）。
#
# 背景：带商店的镜像是「64 位 + 32 位」底子（redroid_arm64，为了兼容 32 位 App），AOSP 的 mediaserver
# 在这种底子上默认编成 32 位。录像（MediaRecorder → 相机送画面给编码器）时，画面缓冲区由 mediaserver
# 这个 32 位进程去申请，而板子的 Mali 显存映射（mapper@4.0-impl-bifrost）只有 64 位一份，
# 32 位进程只能退回老的 mapper 2.0 / gralloc.default，申请不了「相机输出 + 视频编码」用的 YUV 缓冲
# （GraphicBufferAllocator: Failed to allocate (1280 x 720) format 35 usage 0x200000000070030）
# → 相机一帧也送不进去 → MediaRecorder.stop 报 -1007，录出来 0 字节。
# 不带商店的镜像是纯 64 位底子（redroid_arm64_only），mediaserver 本来就是 64 位，录像正常。
#
# 做法：从「同一安卓版本、同一次编译」的不带商店镜像里取 64 位 mediaserver 和它在带商店镜像里缺的
# 64 位库（libmediaplayerservice / libresourcemanagerservice / libstagefright_httplive），叠到带商店镜像上。
# 两个镜像的 ro.system.build.id 和 ro.build.version.incremental 必须一致，否则拒绝（库接口可能对不上）。
# 32 位那份 mediaserver 被 64 位覆盖；32 位的库留着不动（别的 32 位进程可能用）。
#
# 用法（root，ARM64 宿主机，装好 docker；板子上有 pp-setfiles:12，或 debian:12-slim + apt 缓存）：
#   bash host/build-media64-image.sh prism-redroid-mali:15-gms-wifi-tel-apps prism-redroid-mali:15-wifi-tel-apps
#   bash host/build-media64-image.sh <带商店镜像> <同版本不带商店镜像> [产出名]
# 产出镜像带标签 prism.media64=1。不会改原镜像的名字；切换/回退由人决定（见进度记录）。
set -euo pipefail
log() { printf '[media64] %s\n' "$*"; }
die() { printf '[media64] 错误：%s\n' "$*" >&2; exit 1; }
[ "$(id -u)" = 0 ] || die "请用 root 运行"
command -v docker >/dev/null || die "缺 docker"

base=${1:?用法：build-media64-image.sh <带商店镜像> <同版本不带商店镜像> [产出名]}
src=${2:?用法：build-media64-image.sh <带商店镜像> <同版本不带商店镜像> [产出名]}
out=${3:-${base}-media64}
for i in "$base" "$src"; do docker image inspect "$i" >/dev/null 2>&1 || die "镜像不在：$i"; done

B=${PP_BUILD:-/opt/prism-phone}
if [ "$B" = /opt/prism-phone ] && mountpoint -q /mmc 2>/dev/null; then B=/mmc/pp-build; fi
mkdir -p "$B"
aptc="$B/kmod/aptcache"; mkdir -p "$aptc"
# 本机有装好工具的 pp-setfiles:12 就用它，不用每次联网装（踩坑 #281）
tool=debian:12-slim; docker image inspect pp-setfiles:12 >/dev/null 2>&1 && tool=pp-setfiles:12
docker image inspect "$tool" >/dev/null 2>&1 || die "缺 $tool 镜像（打标签要用）"

W=$(mktemp -d "$B/tmp-media64.XXXX")
trap 'rm -rf "$W"' EXIT
LIBS="libmediaplayerservice.so libresourcemanagerservice.so libstagefright_httplive.so"
elfclass() { od -An -j4 -N1 -tu1 "$1" | tr -d ' '; }   # 1 = 32 位，2 = 64 位
prop() { grep -m1 "^$2=" "$1" | cut -d= -f2-; }

# ---- 取两边的文件 ----
for side in base src; do
  img=$base; [ $side = src ] && img=$src
  cid=$(docker create "$img" /system/bin/sh)
  mkdir -p "$W/$side/lib64"
  docker cp "$cid:/system/build.prop" "$W/$side/build.prop" >/dev/null
  docker cp "$cid:/system/bin/mediaserver" "$W/$side/mediaserver" >/dev/null
  for l in $LIBS; do docker cp "$cid:/system/lib64/$l" "$W/$side/lib64/$l" >/dev/null 2>&1 || true; done
  docker rm "$cid" >/dev/null
done

[ "$(elfclass "$W/base/mediaserver")" = 1 ] || die "$base 的 mediaserver 已经是 64 位，不需要换"
[ "$(elfclass "$W/src/mediaserver")" = 2 ] || die "$src 的 mediaserver 不是 64 位"
for k in ro.system.build.id ro.build.version.incremental ro.build.version.release; do
  a=$(prop "$W/base/build.prop" $k); b=$(prop "$W/src/build.prop" $k)
  [ -n "$a" ] && [ "$a" = "$b" ] || die "两个镜像不是同一次编译：$k = $a / $b"
done
for l in $LIBS; do
  [ -s "$W/src/lib64/$l" ] || die "$src 里没有 /system/lib64/$l"
  [ "$(elfclass "$W/src/lib64/$l")" = 2 ] || die "$src 的 $l 不是 64 位"
  [ -e "$W/base/lib64/$l" ] && die "$base 里已经有 64 位 $l，和预期不符，停下人工看"
done
log "版本一致：$(prop "$W/base/build.prop" ro.system.build.id) $(prop "$W/base/build.prop" ro.build.version.incremental)"

ctx="$W/ctx"
mkdir -p "$ctx/system/bin" "$ctx/system/lib64"
install -m 0755 "$W/src/mediaserver" "$ctx/system/bin/mediaserver"
for l in $LIBS; do install -m 0644 "$W/src/lib64/$l" "$ctx/system/lib64/$l"; done

# LABEL 放 COPY 前面：COPY 必须是最后一层（UpperDir 才指向带文件的那层，见 build-nfc-image.sh）。
printf 'FROM %s\nLABEL prism.media64=1\nCOPY ctx/ /\n' "$base" > "$W/Dockerfile"
log "构建 $out（基于 $base，文件取自 $src）"
(cd "$W" && docker build -q -t "$out" .) >/dev/null

# ---- 按镜像自己的 file_contexts 给新叠的这层打标签（同 build-audio-image.sh）----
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
docker run --rm --privileged --platform linux/arm64 -v "$W:/w" -v "$DR:$DR" -v "$aptc:/aptc" "$tool" bash -ec '
  command -v setfiles >/dev/null && command -v python3 >/dev/null || { apt-get update -qq >/dev/null 2>&1; apt-get install -y -qq --no-install-recommends -o Dir::Cache::Archives=/aptc policycoreutils python3 >/dev/null 2>&1; }
  mount -t selinuxfs selinuxfs /sys/fs/selinux
  python3 -c "import os; d=open(\"/w/policy\",\"rb\").read(); fd=os.open(\"/sys/fs/selinux/load\",os.O_WRONLY); assert os.write(fd,d)==len(d); os.close(fd)"
  while read -r L; do [ -d "$L" ] || continue; setfiles -F -r "$L" /w/file_contexts "$L" 2>&1 | grep -v "Could not set context\|No such file" | tail -3 || true; done < /w/layers
'
up=$(docker image inspect -f '{{.GraphDriver.Data.UpperDir}}' "$out")
getx() { python3 -c "import os,sys; print(os.getxattr(sys.argv[1],'security.selinux').rstrip(b'\x00').decode())" "$1" 2>/dev/null || echo "<无>"; }
m=$(getx "$up/system/bin/mediaserver")
log "标签：mediaserver=$m"
[ "$m" = "u:object_r:mediaserver_exec:s0" ] || die "mediaserver 标签不对（$m），期望 mediaserver_exec"
for l in $LIBS; do
  x=$(getx "$up/system/lib64/$l")
  [ "$x" = "u:object_r:system_lib_file:s0" ] || die "$l 标签不对（$x），期望 system_lib_file"
done
[ "$(elfclass "$up/system/bin/mediaserver")" = 2 ] || die "产出镜像里的 mediaserver 不是 64 位"
log "完成：$out"
echo "$out"
