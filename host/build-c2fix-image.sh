#!/usr/bin/env bash
# 瑞芯微硬件编解码服务（android.hardware.media.c2@1.1-service，dobox 移植来的闭源二进制）开机偶发崩溃的试验性修补，
# 产出 <base>-c2fix（LABEL prism.c2fix=1）。
#
# 现象（踩坑 #261）：开机头一分钟（系统忙时）服务反复 SIGSEGV：RefBase::incStrong/decStrong 空指针
# （main 里刚 new 出来的 ComponentStore 的 mRefs 就是空）、createComponent_1_1 里 CFI 校验失败——都是
# 「对象内存被别的线程改坏」的样子；开好机后单独重启 6 次 0 崩。
# 怀疑：main 一开始 ProcessState::initWithDriver("/dev/vndbinder") + startThreadPool() 起了一个 vndbinder 线程池，
# 但容器里没有 vndservicemanager（日志「vndservicemanager is not started」），这条线程池没用处还可能捣乱。
# 修补：把 main 里这一段（initWithDriver → startThreadPool → decStrong）换成一条跳转直接跳过。
# 只改 4 个字节，改前核对原指令，二进制不对就中止。
#
# 用法（root，ARM64 板子，有 docker + debian:12-slim + python3）：
#   bash host/build-c2fix-image.sh prism-redroid-mali:15-gms-wifi-tel-apps
set -euo pipefail
log() { printf '[c2fix] %s\n' "$*"; }
die() { printf '[c2fix] 错误：%s\n' "$*" >&2; exit 1; }
[ "$(id -u)" = 0 ] || die "请用 root 运行"
for c in docker python3 md5sum; do command -v "$c" >/dev/null || die "缺必需工具 $c"; done
base=${1:?用法：build-c2fix-image.sh <镜像>}
docker image inspect "$base" >/dev/null 2>&1 || die "基础镜像不在：$base"
B=${PP_BUILD:-/opt/prism-phone}
if [ "$B" = /opt/prism-phone ] && mountpoint -q /mmc 2>/dev/null; then B=/mmc/pp-build; fi
aptc="$B/kmod/aptcache"; mkdir -p "$aptc"
docker image inspect debian:12-slim >/dev/null 2>&1 || die "缺 debian:12-slim 镜像（setfiles 打标签要用）"
out="${base}-c2fix"
W=$(mktemp -d "$B/tmp-c2fix.XXXX"); trap 'rm -rf "$W"' EXIT
cd "$W"
BIN=vendor/bin/hw/android.hardware.media.c2@1.1-service
cid=$(docker create "$base" /system/bin/sh)
docker cp "$cid:/$BIN" orig.bin >/dev/null || { docker rm "$cid" >/dev/null; die "镜像里没有 /$BIN"; }
docker rm "$cid" >/dev/null
# dobox Q15/Q16 移植来的同一个二进制（A15、A16 镜像里一样）
[ "$(md5sum orig.bin | cut -c1-32)" = 5fdcd18587bcc07785ad27b05b96711e ] || die "编解码服务二进制不是认识的版本，不敢改"
mkdir -p "ctx/$(dirname "$BIN")"
python3 - orig.bin "ctx/$BIN" <<'PY'
import sys, struct
d = bytearray(open(sys.argv[1], 'rb').read())
off = 0x10ee8                       # main 里 adrp x0（"/dev/vndbinder" 字符串）那一条；代码段 vaddr == 文件偏移
assert struct.unpack('<I', d[off:off+4])[0] == 0xb0ffff80
assert struct.unpack('<I', d[0x10ef4:0x10ef8])[0] == 0x9400037b   # bl initWithDriver
assert struct.unpack('<I', d[0x10f20:0x10f24])[0] == 0x9400037c   # bl startThreadPool
assert struct.unpack('<I', d[0x10f40:0x10f44])[0] == 0x52800100   # mov w0,#8（configureRpcThreadpool 的参数）
d[off:off+4] = struct.pack('<I', 0x14000000 | ((0x10f40 - off) // 4))   # b 0x10f40
open(sys.argv[2], 'wb').write(d)
PY
chmod 755 "ctx/$BIN"
printf 'FROM %s\nLABEL prism.c2fix=1\nCOPY ctx/ /\n' "$base" > Dockerfile
(docker build -q -t "$out" .) >/dev/null
cid=$(docker create "$out" /system/bin/sh)
docker cp "$cid:/vendor/etc/selinux/precompiled_sepolicy" policy >/dev/null || { docker rm "$cid">/dev/null; die "没有 precompiled_sepolicy"; }
: > file_contexts
for f in /system/etc/selinux/plat_file_contexts /system_ext/etc/selinux/system_ext_file_contexts \
         /product/etc/selinux/product_file_contexts /vendor/etc/selinux/vendor_file_contexts /odm/etc/selinux/odm_file_contexts; do
  docker cp "$cid:$f" fc.part >/dev/null 2>&1 && cat fc.part >> file_contexts || true
done
rm -f fc.part; docker rm "$cid" >/dev/null
docker image inspect -f '{{.GraphDriver.Data.UpperDir}}' "$out" > layers
DR=$(docker info -f '{{.DockerRootDir}}')
docker run --rm --privileged --platform linux/arm64 -v "$W:/w" -v "$DR:$DR" -v "$aptc:/aptc" debian:12-slim bash -ec '
  apt-get install -y -qq --no-install-recommends -o Dir::Cache::Archives=/aptc policycoreutils python3 >/dev/null 2>&1 || { apt-get update -qq >/dev/null 2>&1; apt-get install -y -qq --no-install-recommends -o Dir::Cache::Archives=/aptc policycoreutils python3 >/dev/null 2>&1; }
  mount -t selinuxfs selinuxfs /sys/fs/selinux
  python3 -c "import os; d=open(\"/w/policy\",\"rb\").read(); fd=os.open(\"/sys/fs/selinux/load\",os.O_WRONLY); assert os.write(fd,d)==len(d); os.close(fd)"
  while read -r L; do [ -d "$L" ] || continue; setfiles -F -r "$L" /w/file_contexts "$L" 2>&1 | grep -v "Could not set context\|No such file" | tail -3 || true; done < /w/layers
'
up=$(docker image inspect -f '{{.GraphDriver.Data.UpperDir}}' "$out")
lbl=$(python3 -c "import os,sys; print(os.getxattr(sys.argv[1],'security.selinux').rstrip(b'\x00').decode())" "$up/$BIN" 2>/dev/null || echo "<无>")
log "标签：$BIN = $lbl"
case "$lbl" in *mediacodec_exec*) : ;; *) die "标签不对（$lbl），强制 SELinux 下服务起不来" ;; esac
log "完成：$out"
echo "$out"
