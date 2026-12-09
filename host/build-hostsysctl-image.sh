#!/usr/bin/env bash
# 给 Redroid 镜像「从源头堵住改宿主机内核参数」，产出 <原镜像>-hostsysctl，带标签 prism.hostsysctl=1。
#
# 背景（踩坑 #58）：云手机是特权容器，和宿主机共用内核（kernel.* / vm.* 不按容器隔离）。安卓开机脚本
#   /system/etc/init/hw/init.rc 里一堆 `write /proc/sys/kernel|vm/...` 会把宿主机全局内核参数改坏：
#   panic_on_oops=1（内核一出错整台机死机=失联！）、modprobe=""（宿主机加载不了模块、WiFi 挂）、
#   overcommit_memory=1、watermark_boost_factor=0、sysrq=0、hung_task_timeout=0、perf_event_paranoid=-1、
#   kptr_restrict=2 等。以前靠管家 hostguard「发现被改就改回」（守），有开机那几秒窗口 + 日志反复。
#
# 这个脚本从源头治：把 init.rc 里那几条 `write` 的【值】直接改成宿主机安全值（和 hostguard.Wanted 一致），
#   手机开机时写进去的就是对的，管家不用再改回、也没有窗口。不删行只改值 = 对 init 结构零破坏、最稳。
#   注：vm.watermark_scale_factor 的写入点不在文本脚本里（疑似 redroid init 二进制/内核自调），这条继续
#   交给管家 hostguard 兜底——它只是内存水位调参、无 panic/安全风险。
#
# ★SELinux：sed 改过的 init.rc 是 Docker 新层里的新文件、没标签 → 强制模式下 init 可能读不了 → 开机挂。
#   所以改完照 camfeed 的做法用 setfiles 按镜像自己的 file_contexts 给新层重打标签（init.rc 命中 system_file）。
#
# 用法（root，ARM64 宿主机，有 docker + debian:12-slim）：
#   bash host/build-hostsysctl-image.sh prism-redroid-mali:16-gms-wifi-tel-apps
set -euo pipefail
log() { printf '[hostsysctl] %s\n' "$*"; }
die() { printf '[hostsysctl] 错误：%s\n' "$*" >&2; exit 1; }
[ "$(id -u)" = 0 ] || die "请用 root 运行"
command -v docker >/dev/null || die "缺 docker"

base=${1:?用法：build-hostsysctl-image.sh <镜像>}
docker image inspect "$base" >/dev/null 2>&1 || die "基础镜像不在：$base"

B=${PP_BUILD:-/opt/prism-phone}
if [ "$B" = /opt/prism-phone ] && mountpoint -q /mmc 2>/dev/null; then B=/mmc/pp-build; fi
mkdir -p "$B"; aptc="$B/kmod/aptcache"; mkdir -p "$aptc"
docker image inspect debian:12-slim >/dev/null 2>&1 || die "缺 debian:12-slim 镜像"

W=$(mktemp -d "$B/tmp-hostsysctl.XXXX"); trap 'rm -rf "$W"' EXIT
ctx="$W/ctx"; mkdir -p "$ctx/system/etc/init/hw"

# 取 init.rc（安卓核心 init，改宿主机内核参数的主源头）
rc=system/etc/init/hw/init.rc
cid=$(docker create "$base" /system/bin/sh)
docker cp "$cid:/$rc" "$W/init.rc.orig" >/dev/null || { docker rm "$cid">/dev/null; die "镜像里找不到 /$rc"; }
docker rm "$cid" >/dev/null

# 改值：每条 `write <路径> <值>` 的值换成宿主机安全值（和 agent/internal/hostguard Wanted 对齐）。
# 用 # 当分隔符（路径里有 /）。值用 .* 兜（兼容各版本 init.rc 的不同初值）。perf_event_paranoid /
# kptr_restrict 在 init.rc 里各有多行（on-property 块），全部对齐到安全值，谁触发写进去都是对的。
sed -E \
  -e 's#(write /proc/sys/kernel/sysrq) .*#\1 176#' \
  -e 's#(write /proc/sys/kernel/modprobe) .*#\1 /sbin/modprobe#' \
  -e 's#(write /proc/sys/kernel/panic_on_oops) .*#\1 0#' \
  -e 's#(write /proc/sys/kernel/hung_task_timeout_secs) .*#\1 120#' \
  -e 's#(write /proc/sys/vm/watermark_boost_factor) .*#\1 15000#' \
  -e 's#(write /proc/sys/vm/overcommit_memory) .*#\1 0#' \
  -e 's#(write /proc/sys/kernel/perf_event_paranoid) .*#\1 4#' \
  -e 's#(write /proc/sys/kernel/kptr_restrict) .*#\1 1#' \
  "$W/init.rc.orig" > "$ctx/$rc"

# 校验：改后文件里这几条的值都对、且没把别的 write 带歪
log "改后关键行："
grep -nE 'write /proc/sys/(kernel/(sysrq|modprobe|panic_on_oops|hung_task_timeout_secs|perf_event_paranoid|kptr_restrict)|vm/(watermark_boost_factor|overcommit_memory))' "$ctx/$rc" || true
for chk in \
  'write /proc/sys/kernel/sysrq 176' \
  'write /proc/sys/kernel/modprobe /sbin/modprobe' \
  'write /proc/sys/kernel/panic_on_oops 0' \
  'write /proc/sys/kernel/hung_task_timeout_secs 120' \
  'write /proc/sys/vm/watermark_boost_factor 15000' \
  'write /proc/sys/vm/overcommit_memory 0' \
  'write /proc/sys/kernel/perf_event_paranoid 4' \
  'write /proc/sys/kernel/kptr_restrict 1'; do
  grep -qF "$chk" "$ctx/$rc" || die "改值没生效：$chk"
done
# 确认没有残留坏值（防万一 sed 没匹配）
for bad in \
  'write /proc/sys/kernel/panic_on_oops 1' \
  'write /proc/sys/kernel/modprobe \n' \
  'write /proc/sys/kernel/sysrq 0' \
  'write /proc/sys/vm/overcommit_memory 1'; do
  ! grep -qF "$bad" "$ctx/$rc" || die "还残留坏值：$bad"
done

out="${base}-hostsysctl"
printf 'FROM %s\nLABEL prism.hostsysctl=1\nCOPY ctx/ /\n' "$base" > "$W/Dockerfile"
log "构建 $out（基于 $base）"
(cd "$W" && docker build -q -t "$out" .) >/dev/null

# ---- setfiles 给新层打标签（init.rc 要 system_file，否则 init 读不了）----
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
lbl=$(getx "$up/$rc")
log "init.rc 标签：$lbl"
case "$lbl" in *system_file*) : ;; *) die "init.rc 标签不对（$lbl），init 可能读不了" ;; esac
log "完成：$out"
echo "$out"
