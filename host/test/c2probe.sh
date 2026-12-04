#!/bin/sh
# 抓「安卓 15 谷歌版开机头几分钟实时画面黑」的现场（踩坑 #203 / #215）：
# 新建一台（默认 15g、美国代理），开机后 6 分钟内每 15 秒记一次：硬件编码服务 c2 崩了几次、开 6 秒实时画面拿到多少字节。
# 最后把 c2 的崩溃记录（tombstone 栈、Abort message、崩之前谁在用编解码）存下来。手机留着（之后手动删）。
# 用法（板子上 root）：sh c2probe.sh [安卓版本，默认 15] [谷歌 true/false，默认 true] [国家，默认 US]
ver=${1:-15}; g=${2:-true}; cc=${3:-US}
. /etc/conf.d/prism-phone-agent
API=http://127.0.0.1:8099/api; H="Authorization: Bearer $PP_TOKEN"
DIR=/mmc/pp-build/c2probe-$(date +%m%d-%H%M); mkdir -p "$DIR"
log(){ echo "$(date +%T) $*" | tee -a "$DIR/report.txt"; }
# 手机开了 SELinux：命令交给手机里的小助手跑（同 multi.sh）
pex() { _c=$1; shift; _s=/mmc/pp-data/phones/${_c#pp-}/ppc/s
  if [ -S "$_s" ]; then /opt/prism-phone/prism-phone-agent pp-cmdc "$_s" -- "$@" </dev/null 2>/dev/null; else docker exec "$_c" "$@" </dev/null 2>/dev/null; fi; }

px=$(curl -s -H "$H" "$API/proxies" | python3 -c 'import sys,json
d=json.load(sys.stdin); d=d.get("proxies",d) if isinstance(d,dict) else d
for p in d:
    c=p.get("check") or {}
    if c.get("ok") and c.get("country")==sys.argv[1]: print(p["id"]); break' "$cc")
mdl=$(curl -s -H "$H" "$API/models" | python3 -c 'import sys,json
d=json.load(sys.stdin); d=d.get("models",d) if isinstance(d,dict) else d
ok=[m["id"] for m in d if int(sys.argv[1]) in (m.get("androidVersions") or [])]
print(ok[0] if ok else "")' "$ver")
id=$(curl -s -m20 -X POST -H "$H" -H 'Content-Type: application/json' \
  -d "{\"name\":\"c2probe-$ver\",\"modelId\":\"$mdl\",\"androidVersion\":$ver,\"proxyId\":\"$px\",\"gapps\":$g}" "$API/phones" |
  python3 -c 'import sys,json;print(json.load(sys.stdin).get("id",""))')
[ -n "$id" ] || { log "建手机失败"; exit 1; }
log "建了 $id（安卓 $ver 谷歌=$g 机型 $mdl）"
curl -s -m300 -X POST -H "$H" "$API/phones/$id/start" -o /dev/null &
# 等安卓开机完成
t0=$(date +%s)
until [ "$(pex "pp-$id" getprop sys.boot_completed)" = 1 ]; do
  [ $(( $(date +%s) - t0 )) -gt 400 ] && { log "开机超时"; exit 1; }
  sleep 3
done
log "开机完成（$(( $(date +%s) - t0 )) 秒）；开始每 15 秒记一次"
b0=$(date +%s)
while [ $(( $(date +%s) - b0 )) -lt 360 ]; do
  n=$(pex "pp-$id" sh -c 'logcat -d -b crash | grep -c "c2@1.1-service"')
  bytes=$(curl -s -m6 -H "$H" "$API/phones/$id/stream?w=720&h=1600" -o /dev/null -w '%{size_download}')
  pid=$(pex "pp-$id" sh -c 'pidof android.hardware.media.c2@1.1-service')
  log "开机后 $(( $(date +%s) - b0 ))s：c2 崩溃行 ${n:-?}，c2 进程 ${pid:-无}，画面 6 秒 ${bytes} 字节"
  sleep 9
done
pex "pp-$id" sh -c 'logcat -d -b crash' > "$DIR/crash.txt"
pex "pp-$id" sh -c 'for t in $(ls -t /data/tombstones/tombstone_* 2>/dev/null | grep -v pb); do grep -q c2@1.1-service $t || continue; echo "== $t"; sed -n "1,/^backtrace:/p" $t | grep -E "Timestamp|Cmdline|pid:|signal|Abort|Cause"; sed -n "/^backtrace:/,/^$/p" $t | head -30; done' > "$DIR/tombstones.txt"
# 崩之前在用编解码的是谁（MediaCodec / CCodec 的客户端进程）
pex "pp-$id" sh -c 'logcat -d -v threadtime | grep -iE "CCodec|MediaCodec|Codec2Client|c2@1.1|cfi|createComponent|createInterface|listComponents" | head -300' > "$DIR/codec-log.txt"
log "完了；现场在 $DIR（手机 $id 留着）"
echo "$id" > "$DIR/id"
