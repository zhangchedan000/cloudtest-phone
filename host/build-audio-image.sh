#!/usr/bin/env bash
# 给 Redroid 镜像换上自编的主音频驱动（host/audio/audio_hw.c，踩坑 #225），产出 <原镜像>-audio。
#
# 背景：镜像原来的 /vendor/lib64/hw/audio.primary.default.so 是 AOSP 的空桩：放的声音直接丢掉、录音全是静音。
# 以前要把手机声音传到电脑、把电脑麦克风送进手机，只能靠 remote submix 转接（踩坑 #222~#224），
# 开着这两个功能时应用查路由会看到「remote submix」而不是手机自带的喇叭/麦克风。
# 换上这个驱动后：设备还是「扬声器」+「内置麦克风」，应用看到的一直是手机自带的；
# 声音经驱动自己开的本机通道（抽象 unix 套接字 @pp-audio-out / @pp-audio-in，只认 root/shell）进出，
# 没人连的时候行为和原来的空桩完全一样。
#
# 文件：
#   host/audio/out/lib{,64}/audio.primary.default.so  （host/build-audio-hal.sh 编出来，不进仓库；
#     A15 的音频服务是 32 位进程，读 /vendor/lib/hw/ 那份，所以两份都要放，踩坑 #225）
#   host/audio/primary_audio_policy_configuration.xml（同原版，只放宽采样率：输出 48000、输入常见采样率单/双声道）
# SELinux：两个文件都是替换原有路径，镜像 file_contexts 里本来就有规则（vendor_file / vendor_configs_file），
#   COPY 进来会丢标签，所以照 build-nfc-image.sh 用 setfiles 按镜像自己的规则重新打。
#
# 用法（root，ARM64 宿主机，装好 docker；板子上有 debian:12-slim 和 apt 缓存）：
#   bash host/build-audio-image.sh prism-redroid-mali:15-gms-wifi-tel-apps   # → …-audio
#   bash host/build-audio-image.sh <镜像>-preaudio <镜像>-audio              # 从备份重做
# 产出镜像带标签 prism.audio=1。不会改原镜像的名字；切换/回退由人决定（见进度记录）。
set -euo pipefail
log() { printf '[audio] %s\n' "$*"; }
die() { printf '[audio] 错误：%s\n' "$*" >&2; exit 1; }
[ "$(id -u)" = 0 ] || die "请用 root 运行"
command -v docker >/dev/null || die "缺 docker"
command -v readelf >/dev/null || die "缺 readelf（apt-get install -y binutils）"

base=${1:?用法：build-audio-image.sh <镜像>}
docker image inspect "$base" >/dev/null 2>&1 || die "基础镜像不在：$base"

here=$(cd "$(dirname "$0")" && pwd)
so64="$here/audio/out/lib64/audio.primary.default.so"
so32="$here/audio/out/lib/audio.primary.default.so"
xml="$here/audio/primary_audio_policy_configuration.xml"
for f in "$so64" "$so32" "$xml"; do [ -s "$f" ] || die "缺文件：$f（驱动跑 host/build-audio-hal.sh 生成）"; done
readelf -h "$so64" | grep -q 'AArch64' || die "$so64 不是 arm64 ELF"
readelf -h "$so32" | grep -q 'ELF32' || die "$so32 不是 32 位 ELF"

B=${PP_BUILD:-/opt/prism-phone}
if [ "$B" = /opt/prism-phone ] && mountpoint -q /mmc 2>/dev/null; then B=/mmc/pp-build; fi
mkdir -p "$B"
aptc="$B/kmod/aptcache"; mkdir -p "$aptc"
docker image inspect debian:12-slim >/dev/null 2>&1 || die "缺 debian:12-slim 镜像（打标签要用）"

W=$(mktemp -d "$B/tmp-audioimg.XXXX")
trap 'rm -rf "$W"' EXIT
ctx="$W/ctx"
mkdir -p "$ctx/vendor/lib64/hw" "$ctx/vendor/lib/hw" "$ctx/vendor/etc"
install -m 0644 "$so64" "$ctx/vendor/lib64/hw/audio.primary.default.so"
install -m 0644 "$so32" "$ctx/vendor/lib/hw/audio.primary.default.so"
install -m 0644 "$xml" "$ctx/vendor/etc/primary_audio_policy_configuration.xml"

out="${2:-${base}-audio}"   # 第二个参数可指定产出名（重做时从 -preaudio 备份出发）
# LABEL 放 COPY 前面：COPY 必须是最后一层（UpperDir 才指向带文件的那层，见 build-nfc-image.sh）。
printf 'FROM %s\nLABEL prism.audio=1\nCOPY ctx/ /\n' "$base" > "$W/Dockerfile"
log "构建 $out（基于 $base）"
(cd "$W" && docker build -q -t "$out" .) >/dev/null

# ---- 按镜像自己的 file_contexts 给新叠的这层打标签（照 add-selinux.sh 的 label_inputs + label_layers top）----
# 取 policy + 拼好的 file_contexts。docker cp 只认容器，不认镜像
# （IMAGE:path 会被当成「容器名:path」→ No such container），所以先从 $out 建一个容器再 cp。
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
# 校验：两个文件标签和原镜像一致
up=$(docker image inspect -f '{{.GraphDriver.Data.UpperDir}}' "$out")
getx() { python3 -c "import os,sys; print(os.getxattr(sys.argv[1],'security.selinux').rstrip(b'\x00').decode())" "$1" 2>/dev/null || echo "<无>"; }
slbl=$(getx "$up/vendor/lib64/hw/audio.primary.default.so")
s32=$(getx "$up/vendor/lib/hw/audio.primary.default.so")
xlbl=$(getx "$up/vendor/etc/primary_audio_policy_configuration.xml")
log "标签：驱动64=$slbl  驱动32=$s32  配置=$xlbl"
[ "$slbl" = "u:object_r:vendor_file:s0" ] || die "64 位驱动标签不对（$slbl），期望 vendor_file"
[ "$s32" = "u:object_r:vendor_file:s0" ] || die "32 位驱动标签不对（$s32），期望 vendor_file"
[ "$xlbl" = "u:object_r:vendor_configs_file:s0" ] || die "配置标签不对（$xlbl），期望 vendor_configs_file"
log "完成：$out"
echo "$out"
