#!/bin/sh
# 手动升级管家（和 selfupdate 同一套步骤）：下载→核对 sha256→解压→看版本→后台换文件重启，失败自动回滚
set -e
D=/opt/prism-phone; B=$D/prism-phone-agent; U=https://raw.githubusercontent.com/zhangchedan000/cloudtest-phone/main/tools/dist/prism-phone-agent-arm64.gz
T=$(date +%s); cd /tmp; rm -f pp.gz pp.sha
get() { curl -fsSL --max-time 120 -o "$2" "$1?t=$T" || curl -fsSL --max-time 120 -x http://127.0.0.1:7897 -o "$2" "$1?t=$T"; }
get "$U" pp.gz; get "$U.sha256" pp.sha
want=$(cut -d' ' -f1 pp.sha); got=$(sha256sum pp.gz | cut -d' ' -f1)
[ "$want" = "$got" ] || { echo "sha 不对 $got != $want"; exit 1; }
gunzip -c pp.gz > $B.new; chmod +x $B.new; echo "新版本：$($B.new -version)"
cat > /tmp/pp-swap.sh <<'S'
D=/opt/prism-phone; B=$D/prism-phone-agent
cp $B $B.prev; mv $B.new $B; rc-service prism-phone-agent restart
for i in $(seq 1 30); do sleep 1; curl -fs http://127.0.0.1:8099/api/health >/dev/null && { echo "$(date) 升级成功 $($B -version)" >> $B.upgrade.log; exit 0; }; done
cp $B.prev $B; rc-service prism-phone-agent restart; echo "$(date) 健康检查失败，已回滚" >> $B.upgrade.log
S
setsid sh /tmp/pp-swap.sh >/dev/null 2>&1 < /dev/null &
echo 已开始换文件
