#!/bin/sh
# 验收去产品名后的生产镜像（在板子上跑，走管家 API 建真机）：
#   建 1 台测试机 → 开机 → 查 prism/pp 产品名文件消失、新文件在、相机 provider 实际加载新库、
#   NFC 服务起得来不 ANR、相机子系统能列设备、NFC HAL 进程在、WiFi 关联（时钟垫片换名后 wlan0 要连上假 AP）
#   → 删机。只读检查，不改手机、不碰在跑的手机（名字 rnchk- 前缀，只清自己建的）。
# 用法：bash host/image/verify-rename.sh [安卓版本=15] [gapps=true] [机型=xiaomi-23046pnc9c] [代理=p-261120114315-000]
set -u
. /etc/conf.d/prism-phone-agent 2>/dev/null; [ -f /etc/prism-phone/agent.env ] && . /etc/prism-phone/agent.env
API=http://127.0.0.1:8099/api
H="Authorization: Bearer $PP_TOKEN"
AG=/opt/prism-phone/prism-phone-agent
VER=${1:-15}; GAPPS=${2:-true}; MODEL=${3:-xiaomi-23046pnc9c}; PROXY=${4:-p-261120114315-000}
NAME=rnchk-$VER$([ "$GAPPS" = true ] && echo g)
pex(){ _id=$1; shift; "$AG" pp-cmdc "/mmc/pp-data/phones/$_id/ppc/s" -- "$@"; }
delphone(){ docker kill "pp-$1" >/dev/null 2>&1; curl -s -o /dev/null -X DELETE -H "$H" "$API/phones/$1"; }

curl -s -H "$H" "$API/phones" | python3 -c 'import sys,json;[print(p["id"]) for p in json.load(sys.stdin) if p.get("name","").startswith("rnchk-")]' 2>/dev/null | while read oid; do delphone "$oid"; done

echo "=== 建机 $NAME model=$MODEL ver=$VER gapps=$GAPPS ==="
body="{\"name\":\"$NAME\",\"modelId\":\"$MODEL\",\"androidVersion\":$VER,\"proxyId\":\"$PROXY\",\"gapps\":$GAPPS}"
id=$(curl -s -m20 -X POST -H "$H" -H 'Content-Type: application/json' -d "$body" "$API/phones" </dev/null | python3 -c 'import sys,json;print(json.load(sys.stdin).get("id",""))' 2>/dev/null)
[ -z "$id" ] && { echo "建机失败"; exit 1; }
echo "id=$id 开机中..."
curl -s -m300 -X POST -H "$H" "$API/phones/$id/start" </dev/null -o /dev/null
ok=0; i=0
while [ $i -lt 96 ]; do
  [ "$(pex "$id" getprop sys.boot_completed 2>/dev/null </dev/null)" = 1 ] && { ok=1; break; }
  i=$((i+1)); sleep 5
done
if [ "$ok" != 1 ]; then echo "❌ 开机超时(白障镜像没起来?)，删机退出"; delphone "$id"; exit 1; fi
echo "✅ 开机完成(白障镜像运行时正常)，等 35s 让栈起齐"; sleep 35

echo "=== 1) /vendor/etc/init 里 NFC .rc ==="
pex "$id" sh -c 'ls /vendor/etc/init/ | grep -iE "nfc|prism" || echo "(无 nfc 相关)"' </dev/null 2>&1
echo "=== 2) /vendor/lib64 里 camfeed 库 ==="
pex "$id" sh -c 'ls /vendor/lib64/ | grep -iE "camfeed|scene_ext|libpp" || echo "(无)"' </dev/null 2>&1
echo "=== 3) 相机 provider 实际加载的注入库(/proc/*/maps) ==="
pex "$id" sh -c 'hit=0; for m in /proc/[0-9]*/maps; do if grep -q "libcam_scene_ext.so" "$m" 2>/dev/null; then echo "  加载 libcam_scene_ext.so 于 $(dirname $m)/cmdline:"; cat "$(dirname $m)/cmdline" 2>/dev/null | tr "\0" " "; echo; hit=1; fi; grep -q "libpp_camfeed.so" "$m" 2>/dev/null && echo "  ❌ 仍加载 libpp_camfeed.so 于 $m"; done; [ $hit = 0 ] && echo "  (没进程加载 libcam_scene_ext.so —— 相机未启动时正常，下面看 provider 活没活)"' </dev/null 2>&1
echo "=== 4) NFC 服务注册(不 ANR) ==="
pex "$id" sh -c 'service check nfc; cmd nfc state 2>/dev/null || dumpsys nfc 2>/dev/null | head -3' </dev/null 2>&1
echo "=== 5) 相机子系统(provider 没崩、能列设备) ==="
pex "$id" sh -c 'dumpsys media.camera 2>/dev/null | grep -iE "Number of camera devices|Device [0-9]|camera provider|Backend" | head -8; pgrep -f "camera.provider" >/dev/null && echo "  camera.provider 进程在" || echo "  ❌ camera.provider 进程不在"' </dev/null 2>&1
echo "=== 6) NFC HAL 进程在不在(vendor.nfc-default) ==="
pex "$id" sh -c 'pgrep -f "nfc-service.default" >/dev/null && echo "  nfc-service.default 进程在" || echo "  nfc HAL 进程不在(看是否该机型声明了 nfc)"' </dev/null 2>&1

echo "=== 7) WiFi 关联(时钟垫片换名后 wlan0 要能连上假 AP) ==="
pex "$id" sh -c 'cmd wifi status 2>/dev/null | head -3; echo "wlan0 IP:"; ip addr show wlan0 2>/dev/null | grep -w inet || echo "  (无 inet)"; pgrep -f wpa_supplicant >/dev/null && echo "  wpa_supplicant 进程在" || echo "  wpa_supplicant 不在"' </dev/null 2>&1
echo "=== 删机 ==="
delphone "$id"
rm -rf /mmc/pp-data/trash/* 2>/dev/null
echo "根分区:"; df -h / | tail -1
echo "RNCHKDONE"
