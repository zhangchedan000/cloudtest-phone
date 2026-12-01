#!/usr/bin/env bash
# 给 Redroid 镜像装上 com.mdid.msa（MSA 统一 OAID 服务），让国内 App 的 OAID SDK 能读到我们按机生成的 OAID。
# 就地改镜像（docker 叠一层 COPY），打标签 prism.oaid=1。幂等：已经有标签就跳过。
#
# 用法（root，装好 docker）：bash host/image/add-oaid.sh <镜像>
# APK 来源：优先用仓库里编好的 tools/ppmsa/PpMsa.apk；没有就从 GitHub 拉（和管家 dist 一个路子）。
# APK 怎么来的、怎么编：见 tools/ppmsa/（源码 + build.sh，AOSP testkey 签名，和镜像同签，当系统应用）。
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
root=$(cd "$here/../.." && pwd)
log() { printf '[oaid] %s\n' "$*"; }
die() { printf '[oaid] 错误：%s\n' "$*" >&2; exit 1; }
[ "$(id -u)" = 0 ] || die "请用 root 运行"
command -v docker >/dev/null || die "没有 docker"

img=${1:?用法：add-oaid.sh <镜像>}
# 幂等
if docker image inspect "$img" --format '{{index .Config.Labels "prism.oaid"}}' 2>/dev/null | grep -q 1; then
  log "$img 已经装过 OAID 服务（prism.oaid=1），跳过"; echo "$img"; exit 0
fi

export TMPDIR="${TMPDIR:-${PP_BUILD:-/tmp}/tmp}"; mkdir -p "$TMPDIR"
W=$(mktemp -d "${PP_BUILD:-/tmp}/tmp-oaid.XXXX")
trap 'rm -rf "$W"' EXIT
# 放 /system/product/app（= /product/app 的真实路径，短信/浏览器等就在这，开机会被 restorecon 打成
# system_file 标签 App 才读得了）。踩坑 #191：
#   ① 直接写 /product 不行——它是指向 /system/product 的符号链接，docker COPY 报「cannot copy to non-directory」；
#   ② 写 /system/app 也不行——那目录开机不被 restorecon，docker COPY 进去的 apk 没 SELinux 标签，
#      App 进程读不了 → com.mdid.msa 一绑定就「Failed to open APK: I/O error」崩溃。
mkdir -p "$W/overlay/system/product/app/PpMsa"

APK="$root/tools/ppmsa/PpMsa.apk"
if [ ! -s "$APK" ]; then
  log "仓库里没有 PpMsa.apk，从 GitHub 拉"
  REPO=${PP_REPO:-zhangchedan000/cloudtest-phone}; REF=${PP_REF:-main}
  curl -fsSL -o "$W/PpMsa.apk" "https://raw.githubusercontent.com/$REPO/$REF/tools/ppmsa/PpMsa.apk" \
    || die "拉 PpMsa.apk 失败（也可以先在能联网的机器上 bash tools/ppmsa/build.sh 编好提交）"
  APK="$W/PpMsa.apk"
fi
cp "$APK" "$W/overlay/system/product/app/PpMsa/PpMsa.apk"
log "PpMsa.apk $(stat -c %s "$APK") 字节，sha256 $(sha256sum "$APK" | cut -d' ' -f1 | cut -c1-16)…"

printf 'FROM %s\nCOPY overlay/ /\nLABEL prism.oaid=1\n' "$img" > "$W/Dockerfile"
docker build -q -t "$img" "$W" >/dev/null
log "完成：$img（装上 com.mdid.msa）"
echo "$img"
