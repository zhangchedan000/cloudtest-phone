#!/usr/bin/env bash
# 让「数字健康」第一次开机别在解锁前被拉起，产出 <镜像>-dfb（LABEL prism.deferboot=1）。
#
# 为什么（踩坑 #264）：新手机第一次开机，系统在「已开机、未解锁」阶段就按标准流程拉起数字健康（它的
# 开机广播接收器和勿扰条件服务都声明能在解锁前跑；勿扰条件服务 A16 版叫 azr.impl.AzrConditionProviderService，
# A15 版叫 dnd.impl.DndConditionProviderService，两个都写，不存在的那个系统忽略）；它自己的首次运行初始化（AfterPackageReplaced）去读
# 只有解锁后才能读的数据，比解锁早 0.2 秒就崩一次（A16 带商店几乎每台首开都崩）。
# 做法：镜像里放一份安卓标准的 sysconfig <component-override>，把这两个部件「默认关」；开机完成（已解锁）后
# 管家用 pm enable 打开（agent/internal/phones/deferboot.go），之后存在 /data 里一直开着。
# 一键新机 / 重置清了 /data 会回到默认关，开机后管家照样再打开。
#
# 用法（root，板子上）：bash host/image/add-defer-boot.sh <带商店的镜像>
set -euo pipefail
die() { printf '[dfb] 错误：%s\n' "$*" >&2; exit 1; }
[ "$(id -u)" = 0 ] || die "请用 root 运行"
base=${1:?用法：add-defer-boot.sh <镜像>}
docker image inspect "$base" >/dev/null 2>&1 || die "基础镜像不在：$base"
docker image inspect -f '{{index .Config.Labels "prism.deferboot"}}' "$base" | grep -q 1 && die "镜像已经加过了"
here=$(cd "$(dirname "$0")" && pwd)
B=${PP_BUILD:-/opt/prism-phone}
if [ "$B" = /opt/prism-phone ] && mountpoint -q /mmc 2>/dev/null; then B=/mmc/pp-build; fi
out="${base}-dfb"
W=$(mktemp -d "$B/tmp-dfb.XXXX"); trap 'rm -rf "$W"' EXIT
F=system/product/etc/sysconfig/pp-deferboot.xml
mkdir -p "$W/ctx/$(dirname "$F")"
cat > "$W/ctx/$F" <<'XML'
<?xml version="1.0" encoding="utf-8"?>
<config>
    <component-override package="com.google.android.apps.wellbeing">
        <component class=".common.receiver.coalescedreceivers.LockedBootCompletedCoalescedBroadcast_Receiver" enabled="false" />
        <component class=".azr.impl.AzrConditionProviderService" enabled="false" />
        <component class=".dnd.impl.DndConditionProviderService" enabled="false" />
    </component-override>
</config>
XML
printf 'FROM %s\nCOPY ctx/ /\nLABEL prism.deferboot=1\n' "$base" > "$W/Dockerfile"
docker build -q -t "$out" "$W" >/dev/null
bash "$here/label-top-layer.sh" "$out" "/$F" system_file
echo "[dfb] 产出 $out"
