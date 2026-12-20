#!/usr/bin/env bash
# 仅用于隔离构建机。输入为已包含 Google Play 的候选底包，换板使用 host/board/export-dist.sh。
# 历史版本的签名和底包流程可从 Git 历史查阅。
set -euo pipefail
if [ "$#" -eq 0 ];then
  printf '%s\n' '15 GMS 和 16 GMS 独立构建，输入为带商店的底包及版本。' '计划：校验底包、WiFi、电话、应用、编解码、SELinux。不会修改现有镜像。'
  exit 0
fi
# 板子（有 NVMe 大盘 /mmc）上没指定就默认用大盘：eMMC 根分区只有 3.5G，解模拟器镜像几个 G 会撑满（踩坑 #110/#119）
if [ -z "${PP_BUILD:-}" ] && mountpoint -q /mmc 2>/dev/null; then
  export PP_BUILD=/mmc/pp-build PP_TOOLS="${PP_TOOLS:-/mmc/pp-build/tools}" PP_CACHE="${PP_CACHE:-/mmc/pp-build/cache}"
  mkdir -p "$PP_BUILD"
fi
here=$(cd "$(dirname "$0")" && pwd)
log(){ printf '\n\033[1m[board-image] ===== %s =====\033[0m\n' "$*"; }

if [ "$#" -ne 2 ] || { [ "$2" != 15 ] && [ "$2" != 16 ]; }; then
  echo "请指定已验证的商店版底包及 15 或 16。换板使用 host/board/export-dist.sh" >&2
  exit 2
fi
BASE=$1
VER=$2
# 镜像名是确定的（各脚本固定加后缀），直接推算，省得解析输出
WIFI="${BASE}-wifi"
TEL="${WIFI}-tel"
APPS="${TEL}-apps"
case "$BASE" in *-gms-*|*-gms) ;; *) echo "请使用单独命名的 GMS 候选底包" >&2; exit 2;; esac
docker info >/dev/null
for target in "$WIFI" "$TEL" "$APPS";do
  if docker image inspect "$target" >/dev/null 2>&1;then echo "$target 已存在，请更换候选名称" >&2; exit 2;fi
  case "$target" in prism-redroid-mali:15-gms-wifi-tel-apps|prism-redroid-mali:16-gms-wifi-tel-apps) exit 2 ;; esac
done
docker image inspect "$BASE" >/dev/null
log "1/5 WiFi/传感器/电话HAL → $WIFI"
bash "$here/build-wifi-image.sh" "$BASE" "$VER"

log "2/5 补电话应用 → $TEL"
bash "$here/build-telephony-image.sh" "$WIFI" "$VER"

log "3/5 商店版保留原有签名"
log "4/5 加拨号/短信 → $APPS"
bash "$here/build-apps-image.sh" "$TEL" "$VER"
log "5/5 检查编解码和 SELinux"
docker image inspect "$APPS" >/dev/null
sh "$here/image/add-hwcodec.sh" "$APPS" "$VER"
sh "$here/image/add-selinux.sh" "$APPS" "$VER"
echo "候选镜像 $APPS 仍需验证商店版本和实机开机"
