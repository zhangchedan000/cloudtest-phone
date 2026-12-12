#!/usr/bin/env bash
# 把「安全中心配置补丁」（host/sc-overlay，RRO 资源覆盖包）装进安卓 16 镜像的 /product/overlay，
# 产出 <base>-sco（LABEL prism.sco=1）。
#
# 为什么（踩坑 #260）：带商店的安卓 16，谷歌服务开机会往安全中心上报「高级保护」（AdvancedProtection）状态，
# 但 AOSP 自带的安全中心配置里没有这个来源 → 系统拒收、抛异常 → 谷歌服务进程整个崩（开机 4 分钟崩 3 次）。
# 修法：不关安全中心，给配置补上这一条（照抄原配置，只多一条 dynamic-safety-source，隐藏，归谷歌服务）。
# 覆盖包是静态 RRO（isStatic，预装就生效，用户关不掉），资源只放 raw-v36，别的安卓版本装了也不生效。
#
# 步骤：用 AOSP shared key 签 out/SafetyCenterConfigOverlay-unsigned.apk → COPY 到镜像 product/overlay →
#       setfiles 按镜像自己的 file_contexts 给新层打标签（校验 system_file；没标签强制 SELinux 下读不了）。
# 用法（root，ARM64 宿主机/板子，有 docker + debian:12-slim + java + keytool）：
#   bash host/build-scoverlay-image.sh prism-redroid-mali:16-gms-wifi-tel-apps
set -euo pipefail
log() { printf '[sco] %s\n' "$*"; }
die() { printf '[sco] 错误：%s\n' "$*" >&2; exit 1; }
[ "$(id -u)" = 0 ] || die "请用 root 运行"
command -v docker >/dev/null || die "缺 docker"
for c in java keytool python3; do command -v "$c" >/dev/null || die "缺必需工具 $c"; done
base=${1:?用法：build-scoverlay-image.sh <镜像>}
docker image inspect "$base" >/dev/null 2>&1 || die "基础镜像不在：$base"
here=$(cd "$(dirname "$0")" && pwd)
src="$here/sc-overlay/out/SafetyCenterConfigOverlay-unsigned.apk"
[ -f "$src" ] || die "缺 $src（先在 x86 上跑 host/sc-overlay/build-apk.sh）"
B=${PP_BUILD:-/opt/prism-phone}
if [ "$B" = /opt/prism-phone ] && mountpoint -q /mmc 2>/dev/null; then B=/mmc/pp-build; fi
TOOLS=${PP_TOOLS:-$B/tools}; aptc="$B/kmod/aptcache"; mkdir -p "$TOOLS" "$aptc"
APKSIGNER_JAR="$TOOLS/apksigner.jar"; [ -f "$APKSIGNER_JAR" ] || APKSIGNER_JAR="$TOOLS/build-tools/34.0.0/lib/apksigner.jar"
[ -f "$APKSIGNER_JAR" ] || die "缺 apksigner.jar（$TOOLS/apksigner.jar）"
[ -f "$TOOLS/shared.pk8" ] && [ -f "$TOOLS/shared.x509.pem" ] || die "缺 AOSP shared key（先跑一次 build-ime-image.sh 会取好）"
docker image inspect debian:12-slim >/dev/null 2>&1 || die "缺 debian:12-slim 镜像（setfiles 打标签要用）"

out="${base}-sco"
W=$(mktemp -d "$B/tmp-sco.XXXX"); trap 'rm -rf "$W"' EXIT

# ---- 1) 找镜像里 product/overlay 的真实路径（redroid 里 /product 可能是指向 /system/product 的链接）----
cid=$(docker create "$base" /system/bin/sh)
ovdir=$(docker export "$cid" 2>/dev/null | tar -tf - 2>/dev/null | grep -E '(^|/)product/overlay/GmsOverlay\.apk$' | head -1 | xargs -r dirname || true)
docker rm "$cid" >/dev/null
[ -n "$ovdir" ] || die "镜像里找不到 product/overlay（这不是带商店的镜像？）"
log "overlay 目录：/$ovdir"
apkpath="$ovdir/SafetyCenterConfigOverlay.apk"

# ---- 2) 签名 ----
java -jar "$APKSIGNER_JAR" sign --key "$TOOLS/shared.pk8" --cert "$TOOLS/shared.x509.pem" \
  --v1-signing-enabled true --v2-signing-enabled true --v3-signing-enabled true \
  --out "$W/signed.apk" "$src" >/dev/null 2>&1 || die "签名失败"

# ---- 3) 打进镜像 ----
mkdir -p "$W/ctx/$ovdir"; cp "$W/signed.apk" "$W/ctx/$apkpath"; chmod 644 "$W/ctx/$apkpath"
printf 'FROM %s\nLABEL prism.sco=1\nCOPY ctx/ /\n' "$base" > "$W/Dockerfile"
log "构建 $out"
(cd "$W" && docker build -q -t "$out" .) >/dev/null

# ---- 4) setfiles 给新层打 SELinux 标签（同 build-ime-image.sh）----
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
lbl=$(getx "$up/$apkpath")
log "标签：SafetyCenterConfigOverlay.apk = $lbl"
case "$lbl" in *system_file*) : ;; *) die "标签不对（$lbl），强制 SELinux 下覆盖包读不了" ;; esac
log "完成：$out"
echo "$out"
