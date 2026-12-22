#!/usr/bin/env bash
# 给 Redroid 镜像加「假 NFC 芯片」HAL（踩坑 #219），产出 <原镜像>-nfc。
#
# 背景：安卓 15/16 的 NFC 栈在 com.android.nfcservices APEX 里。机型档案声明了 android.hardware.nfc
# 这个 feature（管家 features.go 按机型加），但基础镜像没有任何进程注册 android.hardware.nfc.INfc/default，
# NfcService / servicemanager 就每 ~1 秒 ctl.interface_start 重试一次拉不起来（init 日志刷屏、NfcService ANR）。
# 这里塞一个自编的 arm64 AIDL INfc/default V1 桩进 vendor，开机把它注册上去，NCI 握手给最简应答，
# NfcService 能正常初始化、不再卡死。注意：它只消 ANR / 让设备像「有 NFC 芯片」，不改任何账号安全类判定。
#
# HAL 二进制是 host/build-nfc-hal.sh 预先编好、随仓库带的 host/nfc/out/android.hardware.nfc-service.default。
# .rc 的 seclabel 直接用 hal_nfc_default（和蓝牙 bluetooth-service-default.rc 同套路）：该 SELinux 域在
# 镜像的 precompiled_sepolicy 里本来就有，不用改策略、不用动 file_contexts 的域。
#
# ★SELinux 标签（踩坑 #219，接 #135/#200）：Docker 的 COPY 进来的文件在镜像层里【没有】SELinux 标签
#   （security.selinux xattr 丢了），手机开强制模式（Enforcing）时 init 读不了 .rc、hwservicemanager 读不了
#   vintf → HAL 根本起不来、INfc 还是注册不上、照样 ANR。所以【必须】像 add-selinux.sh 的 vulkan_fix/camera_fix
#   那样，COPY 完在加载了这台镜像规则的临时容器里用 setfiles 按镜像自己的 file_contexts 给新层打标签。
#   镜像的 file_contexts 只给 HIDL 名字（nfc@1.x-service）配了 hal_nfc_default_exec，我们这个 AIDL 名字
#   （android.hardware.nfc-service.default）没有 → 先往 vendor_file_contexts 补一条，再打标签。
#
# 用法（root，ARM64 宿主机，装好 docker；板子上有 debian:12-slim 和 apt 缓存）：
#   bash host/build-nfc-image.sh prism-redroid-mali:15-gms-wifi-tel-apps      # → …-nfc
#   bash host/build-nfc-image.sh prism-redroid-mali:16-wifi-tel-apps 16       # 第二个参数=安卓版本（默认从镜像名猜）
#
# 产出镜像带标签 prism.nfc=1。A14 不要用（老 HIDL NFC 栈没硬件会崩，管家 nfc.go 走的是「清空 feature」的路子）。
set -euo pipefail
log() { printf '[nfc] %s\n' "$*"; }
die() { printf '[nfc] 错误：%s\n' "$*" >&2; exit 1; }
[ "$(id -u)" = 0 ] || die "请用 root 运行"
command -v docker >/dev/null || die "缺 docker"
command -v readelf >/dev/null || die "缺 readelf（apt-get install -y binutils）"

base=${1:?用法：build-nfc-image.sh <镜像> [安卓版本]}
ver=${2:-$(echo "$base" | grep -oE ':[0-9]+' | head -1 | tr -d ':')}
case "$ver" in
  15|16) : ;;
  14|13) die "安卓 $ver 不要用假 NFC HAL（老 NFC 栈的处理走管家 nfc.go，清空 feature）" ;;
  *) die "不认识的安卓版本 '$ver'（这套 HAL 只在 15 / 16 验证过）" ;;
esac
docker image inspect "$base" >/dev/null 2>&1 || die "基础镜像不在：$base"

here=$(cd "$(dirname "$0")" && pwd)
hal="$here/nfc/out/android.hardware.nfc-service.default"
rc="$here/nfc/android.hardware.nfc-service.default.rc"
vintf="$here/nfc/android.hardware.nfc-service.default.xml"
for f in "$hal" "$rc" "$vintf"; do [ -s "$f" ] || die "缺文件：$f（HAL 二进制跑 host/build-nfc-hal.sh 生成）"; done
readelf -h "$hal" | grep -q 'AArch64' || die "$hal 不是 arm64 ELF"

B=${PP_BUILD:-/opt/prism-phone}
if [ "$B" = /opt/prism-phone ] && mountpoint -q /mmc 2>/dev/null; then B=/mmc/pp-build; fi
mkdir -p "$B"
aptc="$B/kmod/aptcache"; mkdir -p "$aptc"
docker image inspect debian:12-slim >/dev/null 2>&1 || die "缺 debian:12-slim 镜像（打标签要用）"

W=$(mktemp -d "$B/tmp-nfcimg.XXXX")
trap 'rm -rf "$W"' EXIT
ctx="$W/ctx"
mkdir -p "$ctx/vendor/bin/hw" "$ctx/vendor/etc/init" "$ctx/vendor/etc/vintf/manifest" "$ctx/vendor/etc/selinux"
install -m 0755 "$hal" "$ctx/vendor/bin/hw/android.hardware.nfc-service.default"
install -m 0644 "$rc" "$ctx/vendor/etc/init/android.hardware.nfc-service.default.rc"
install -m 0644 "$vintf" "$ctx/vendor/etc/vintf/manifest/android.hardware.nfc-service.default.xml"

# 从基础镜像取 vendor_file_contexts，补一条「我们这个 AIDL HAL 二进制 → hal_nfc_default_exec」
# （镜像里只有 HIDL 名字那几条）。这份改过的 vendor_file_contexts 也放进镜像，setfiles 和运行时都用它。
cid=$(docker create "$base" /system/bin/sh)
docker cp "$cid:/vendor/etc/selinux/vendor_file_contexts" "$ctx/vendor/etc/selinux/vendor_file_contexts" >/dev/null || { docker rm "$cid">/dev/null; die "镜像里没有 vendor_file_contexts"; }
docker rm "$cid" >/dev/null
nfcfc='/vendor/bin/hw/android\.hardware\.nfc-service\.default u:object_r:hal_nfc_default_exec:s0'
grep -qF 'android\.hardware\.nfc-service\.default u:object_r:hal_nfc_default_exec' "$ctx/vendor/etc/selinux/vendor_file_contexts" \
  || printf '%s\n' "$nfcfc" >> "$ctx/vendor/etc/selinux/vendor_file_contexts"
chmod 644 "$ctx/vendor/etc/selinux/vendor_file_contexts"

out="${base}-nfc"
# LABEL 放 COPY 前面：COPY 必须是最后一层，这样 docker image inspect 的 UpperDir 指向带
# /vendor 文件的那层，setfiles 才打得到标签（LABEL 放后面会多出一个空层顶在上面 → UpperDir 是空的）。
printf 'FROM %s\nLABEL prism.nfc=1\nCOPY ctx/ /\n' "$base" > "$W/Dockerfile"
log "构建 $out（基于 $base）"
(cd "$W" && docker build -q -t "$out" .) >/dev/null

# ---- 按镜像自己的 file_contexts 给新叠的这层打标签（照 add-selinux.sh 的 label_inputs + label_layers top）----
# 取 policy + 拼好的 file_contexts（含上面补的那条）。docker cp 只认容器，不认镜像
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
# 本机有装好工具的 pp-setfiles:12 就用它，不用每次联网装（踩坑 #281）
tool=debian:12-slim; docker image inspect pp-setfiles:12 >/dev/null 2>&1 && tool=pp-setfiles:12
docker run --rm --privileged --platform linux/arm64 -v "$W:/w" -v "$DR:$DR" -v "$aptc:/aptc" "$tool" bash -ec '
  command -v setfiles >/dev/null && command -v python3 >/dev/null || { apt-get update -qq >/dev/null 2>&1; apt-get install -y -qq --no-install-recommends -o Dir::Cache::Archives=/aptc policycoreutils python3 >/dev/null 2>&1; }
  mount -t selinuxfs selinuxfs /sys/fs/selinux
  python3 -c "import os; d=open(\"/w/policy\",\"rb\").read(); fd=os.open(\"/sys/fs/selinux/load\",os.O_WRONLY); assert os.write(fd,d)==len(d); os.close(fd)"
  while read -r L; do [ -d "$L" ] || continue; setfiles -F -r "$L" /w/file_contexts "$L" 2>&1 | grep -v "Could not set context\|No such file" | tail -3 || true; done < /w/layers
'
# 校验：HAL 二进制标成 hal_nfc_default_exec，.rc / vintf 有了标签（非空）
up=$(docker image inspect -f '{{.GraphDriver.Data.UpperDir}}' "$out")
getx() { python3 -c "import os,sys; print(os.getxattr(sys.argv[1],'security.selinux').rstrip(b'\x00').decode())" "$1" 2>/dev/null || echo "<无>"; }
hlbl=$(getx "$up/vendor/bin/hw/android.hardware.nfc-service.default")
rlbl=$(getx "$up/vendor/etc/init/android.hardware.nfc-service.default.rc")
vlbl=$(getx "$up/vendor/etc/vintf/manifest/android.hardware.nfc-service.default.xml")
log "标签：HAL=$hlbl  rc=$rlbl  vintf=$vlbl"
[ "$hlbl" = "u:object_r:hal_nfc_default_exec:s0" ] || die "HAL 二进制标签不对（$hlbl），期望 hal_nfc_default_exec"
case "$rlbl" in "<无>"|"") die "android.hardware.nfc-service.default.rc 没打上标签" ;; esac
case "$vlbl" in "<无>"|"") die "vintf 片段没打上标签" ;; esac
log "完成：$out"
echo "$out"
