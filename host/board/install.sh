#!/bin/sh
# 板子（魔云腾 Q1 / Alpine + OpenRC）一键安装 / 更新：管家程序 + host/board 下的系统配置。
#
# 用法（板子上 root，不需要 clone 仓库）：
#   wget -qO /tmp/pp-install.sh https://raw.githubusercontent.com/zhangchedan000/cloudtest-phone/main/host/board/install.sh
#   sh /tmp/pp-install.sh            # 装 / 更新到 GitHub main 最新
#   sh /tmp/pp-install.sh 6eb3166    # 装指定提交（回到某个版本也用这个）
#   sh /tmp/pp-install.sh --check    # 只体检，不改任何东西
#
# 做的事：体检必需软件包（nftables 等，踩坑 #120）→ 备份要动的文件 → 从 GitHub 下载并校验 → 只替换有变化的文件
# → 只重启受影响的服务 → 自检；管家起不来自动用备份换回去。
# 不碰：SSH、Desktop Commander、mihomo 程序和代理配置、安卓镜像、手机数据。
# 有手机在跑时不重启 docker（会把手机全停掉），只提示；管家重启不影响正在跑的手机。
# 日志：/mmc/pp-install.log；备份：/mmc/pp-save/board-bak-时间.tgz（tar xzf 备份 -C / 即恢复）
set -u

REPO=${PP_REPO:-zhangchedan000/cloudtest-phone}
REF=main
CHECK_ONLY=0
case "${1:-}" in
  --check) CHECK_ONLY=1 ;;
  -h|--help) sed -n '2,15p' "$0"; exit 0 ;;
  "") ;;
  *) REF=$1 ;;
esac
# 分支名（如 main）先解析成具体提交号，所有文件都从同一个提交取：免得安装途中正好有新提交（或 raw CDN 缓存不齐）
# 混装新旧文件。解析不到（GitHub API 不通 / 限流）就照旧用分支名。
# 板子在国内直连时 GitHub 经常卡死（踩坑 #217）：管家的出门入口（pp-out，127.0.0.1:7897）能用就让 https 下载都走它
# （它自己先试直连，不通才挑能用的代理节点）。入口不在 / 不通就照旧直连。
if [ "$CHECK_ONLY" = 0 ] && [ -z "${https_proxy:-}" ] && curl -fsS -m 10 -x http://127.0.0.1:7897 -o /dev/null "https://raw.githubusercontent.com/$REPO/main/README.md" 2>/dev/null; then
  export https_proxy=http://127.0.0.1:7897
fi
[ -n "${PP_INSTALL_REF:-}" ] && REF=$PP_INSTALL_REF   # 自我重跑时沿用第一遍解析好的提交号
case "$CHECK_ONLY-$REF" in
  1-*) ;;
  0-[0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f]*) ;;
  *) sha=$(curl -fsS -m 15 -H 'Accept: application/vnd.github.sha' "https://api.github.com/repos/$REPO/commits/$REF" 2>/dev/null)
     case "$sha" in [0-9a-f]*) [ ${#sha} -eq 40 ] && REF=$sha ;; esac ;;
esac
RAW="https://raw.githubusercontent.com/$REPO/$REF"
LOG=/mmc/pp-install.log
DL=/mmc/pp-install-dl
BAK=/mmc/pp-save/board-bak-$(date +%Y%m%d-%H%M%S).tgz

[ "$(id -u)" = 0 ] || { echo "请用 root 运行"; exit 1; }
[ -d /mmc ] || { echo "没有 /mmc 大盘（这个脚本是给魔云腾 Q1 板子用的）"; exit 1; }
command -v rc-service >/dev/null || { echo "不是 OpenRC 系统（这个脚本只给 Alpine 板子用；Ubuntu 服务器用 host/install-agent.sh）"; exit 1; }
# 输出同时写日志（busybox sh 没有进程替换：自己再跑一遍、经 tee 输出）
if [ "$CHECK_ONLY" = 0 ] && [ -z "${PP_INSTALL_TEED:-}" ]; then
  # 管道的退出码是 tee 的：子进程的退出码写临时文件带出来（bootstrap.sh 靠它判断装没装好）
  rcf=$(mktemp)
  { PP_INSTALL_TEED=1 PP_INSTALL_REF=$REF sh "$0" "$@" 2>&1; echo $? >"$rcf"; } | tee -a "$LOG"
  rc=$(cat "$rcf" 2>/dev/null); rm -f "$rcf"
  exit "${rc:-1}"
fi
say() { echo "$(date '+%F %T') $*"; }
die() { say "✗ $*"; exit 1; }

# 仓库里的路径 → 板子上的路径 → 权限
FILES="
host/board/etc/init.d/prism-phone-agent:/etc/init.d/prism-phone-agent:755
host/board/etc/init.d/prism-phone-fan:/etc/init.d/prism-phone-fan:755
host/board/etc/init.d/prism-phone-oled:/etc/init.d/prism-phone-oled:755
host/board/etc/init.d/prism-phone-mihomo:/etc/init.d/prism-phone-mihomo:755
host/board/etc/init.d/prism-phone-ai-tunnel:/etc/init.d/prism-phone-ai-tunnel:755
host/board/etc/conf.d/docker:/etc/conf.d/docker:644
host/board/etc/conf.d/ntpd:/etc/conf.d/ntpd:644
host/board/etc/conf.d/prism-phone-agent.example:/etc/conf.d/prism-phone-agent.example:644
host/board/etc/conf.d/prism-phone-ai-tunnel.example:/etc/conf.d/prism-phone-ai-tunnel.example:644
host/board/etc/logrotate.d/prism-phone:/etc/logrotate.d/prism-phone:644
host/board/etc/sysctl.d/98-pp-scale.conf:/etc/sysctl.d/98-pp-scale.conf:644
host/board/etc/sysctl.d/99-pp-redir.conf:/etc/sysctl.d/99-pp-redir.conf:644
host/board/etc/local.d/binder-nodes.start:/etc/local.d/binder-nodes.start:755
host/board/etc/local.d/pp-redir.start:/etc/local.d/pp-redir.start:755
host/board/usr/local/bin/fan-control.sh:/usr/local/bin/fan-control.sh:755
host/board/disk-guard.sh:/etc/periodic/daily/pp-disk-guard:755
host/board/save-clock.sh:/etc/periodic/15min/pp-save-clock:755
"
AGENT=/opt/prism-phone/prism-phone-agent

# ---------- 体检 ----------
check() {
  bad=0
  for p in nftables logrotate curl; do
    apk info -e "$p" >/dev/null 2>&1 && say "✓ 软件包 $p" || { say "✗ 缺软件包 $p"; bad=1; }
  done
  nft list table ip prism_redir >/dev/null 2>&1 && say "✓ 网络规则表 prism_redir" || { say "✗ 网络规则表 prism_redir 不在（手机流量不走代理！）"; bad=1; }
  dl=$(sed -n '/^dns:/,/^[a-z]/s/^  listen: *"*\([0-9.]*:[0-9]*\)"*/\1/p' /mmc/pp-data/mihomo/config.yaml 2>/dev/null | head -1)
  if [ -n "$dl" ]; then
    netstat -lnu 2>/dev/null | grep -q " $dl " && say "✓ 手机的 DNS（$dl）在监听" || { say "✗ 手机的 DNS（$dl）没在监听（手机解析不了域名！rc-service prism-phone-mihomo restart，踩坑 #131）"; bad=1; }
  fi
  for s in docker prism-phone-agent prism-phone-mihomo prism-phone-fan; do
    rc-service "$s" status >/dev/null 2>&1 && say "✓ 服务 $s 在跑" || { say "✗ 服务 $s 没在跑"; bad=1; }
    rc-update show default 2>/dev/null | grep -q "^ *$s " || { say "✗ 服务 $s 没加开机自启"; bad=1; }
  done
  pgrep -f '^/bin/sh /usr/local/bin/fan-control.sh' >/dev/null && say "✓ 风扇脚本在跑" || { say "✗ 风扇脚本没在跑（满载会过热）"; bad=1; }
  [ -x /opt/pp-rootcanal/pp-rootcanal ] && [ -x /usr/local/bin/pp-rootcanal ] && say "✓ 蓝牙芯片模拟器" || say "· 没装蓝牙芯片模拟器（手机蓝牙关着；包放 /mmc/pp-dist/pp-rootcanal-arm64-bundle.tgz 再跑一次）"
  if [ -d /sys/module/wlan ] || [ -d /sys/module/mac80211_hwsim ]; then say "✓ 虚拟 WiFi 驱动已加载"; else say "· 虚拟 WiFi 驱动没加载（手机走有线网 eth0；只有魔云腾 Q1 这版内核有现成驱动，踩坑 #129）"; fi
  if [ -e /proc/pp_mnt ]; then say "✓ 去痕迹 / 保护模块 pp_mnt 已加载"; else say "✗ 去痕迹 / 保护模块 pp_mnt 没加载：手机里的安卓重启时能把宿主机的盘改只读 / 停掉（#136 / #137），还能看到别的手机的痕迹（#134）。内核换过的话看 /mmc/pp-build/kmod-auto.log"; bad=1; fi
  if [ -e /proc/pp_uts ]; then say "✓ 内核版本号模块 pp_uts 已加载"; else say "· 内核版本号模块 pp_uts 没加载"; fi
  if [ -d /sys/module/pp_evtime ]; then say "✓ 触摸时间模块 pp_evtime 已加载"; elif [ -f /opt/prism-phone/kmod/pp_evtime.ko ]; then say "✗ 触摸时间模块 pp_evtime 没加载：安卓 14 / 16 的右键长按、拖动会没反应（踩坑 #209），试 rc-service prism-phone-agent kmods"; bad=1; fi
  if [ -f /etc/conf.d/prism-phone-ai-tunnel ] && ! rc-update show default 2>/dev/null | grep -q prism-phone-ai-tunnel; then
    say "· AI 外网入口已在管理页关掉（要用时到「API」页打开）"
  elif [ -f /etc/conf.d/prism-phone-ai-tunnel ]; then
    if rc-service prism-phone-ai-tunnel status >/dev/null 2>&1; then say "✓ AI 外网入口隧道在跑"; else say "✗ AI 外网入口隧道没在跑：外面的 AI 连不上（看 /var/log/pp-ai-tunnel.log）"; bad=1; fi
  fi
  case " $(sed -n 's/^PP_ARGS="\(.*\)"$/\1/p' /etc/conf.d/prism-phone-agent 2>/dev/null) " in *" -no-wifi "*) say "· 管家带着 -no-wifi（手机走有线网）";; esac
  netstat -tln 2>/dev/null | grep -q ':2375 ' && { say "✗ docker 2375 端口开着"; bad=1; } || say "✓ docker 2375 已关"
  [ -f /etc/conf.d/prism-phone-agent ] && [ "$(stat -c %a /etc/conf.d/prism-phone-agent)" = 600 ] && say "✓ 令牌文件权限 600" || { say "✗ /etc/conf.d/prism-phone-agent 不在或权限不是 600"; bad=1; }
  c=$(curl -s -m3 -o /dev/null -w '%{http_code}' 127.0.0.1:8099/api/health)
  [ "$c" = 200 ] && say "✓ 管家接口正常" || { say "✗ 管家接口不通（$c）"; bad=1; }
  free=$(df -m / | awk 'NR==2{print $4}')
  [ "$free" -gt 500 ] && say "✓ 根分区剩 ${free}M" || { say "✗ 根分区只剩 ${free}M（<500M，踩坑 #119）"; bad=1; }
  mmc_free=$(df -m /mmc | awk 'NR==2{print $4}')
  mountpoint -q /mmc && [ "$mmc_free" -gt 10240 ] && say "✓ /mmc 剩 ${mmc_free}M" || { say "✗ /mmc 未挂载或剩余不超过 10 GiB"; bad=1; }
  for mod in wlan pp_mnt pp_uts pp_binder pp_evtime; do
    [ -s "/opt/prism-phone/kmod/$mod.ko" ] && [ -d "/sys/module/$mod" ] || { say "✗ $mod 文件缺失或尚未加载"; bad=1; }
  done
  cmp -s /proc/version /opt/prism-phone/kmod/kernel.txt || { say "✗ 内核与模块完整构建版本不一致"; bad=1; }
  swap_mb=$(awk '/^SwapTotal:/{print int($2/1024)}' /proc/meminfo 2>/dev/null)
  [ "${swap_mb:-0}" -ge 39936 ] && say "✓ 待机用 swap ${swap_mb}M（≈40G）" || say "· 待机用 swap 只有 ${swap_mb:-0}M（待机容量小；都关机后重装/重启会补到 40G，踩坑 #177）"
  tz=$(cat /sys/class/thermal/thermal_zone0/temp 2>/dev/null); case "$tz" in ''|*[!0-9]*) tz=0 ;; esac
  say "温度 $(( tz / 1000 ))℃；管家版本 $($AGENT -version 2>/dev/null || echo ?)；运行中手机 $(docker ps -q 2>/dev/null | wc -l) 台"
  return $bad
}

if [ "$CHECK_ONLY" = 1 ]; then
  check || die "体检有问题，见上面 ✗"
  say "体检全部通过"
  exit 0
fi

say "===== 安装 / 更新 $REPO@$REF ====="
free=$(df -m / | awk 'NR==2{print $4}')
[ "$free" -gt 300 ] || die "根分区只剩 ${free}M，先清理（踩坑 #119）"

# ---------- 1. 必需软件包 ----------
for p in nftables logrotate; do
  apk info -e "$p" >/dev/null 2>&1 || { say "装软件包 $p"; apk add -q "$p" || die "apk add $p 失败"; }
done

# ---------- 2. 下载 + 校验 ----------
rm -rf "$DL"; mkdir -p "$DL"
fetch() { curl -fsSL --retry 3 -m 300 -o "$DL/$2" "$RAW/$1" || die "下载失败：$1"; }
for line in $FILES; do
  src=${line%%:*}; fetch "$src" "$(echo "$src" | tr / _)"
done
fetch tools/dist/prism-phone-agent-arm64.gz agent.gz
fetch tools/dist/prism-phone-agent-arm64.gz.sha256 agent.gz.sha256
want=$(awk '{print $1}' "$DL/agent.gz.sha256")
got=$(sha256sum "$DL/agent.gz" | awk '{print $1}')
[ -n "$want" ] && [ "$want" = "$got" ] || die "管家程序校验失败（下载不完整或被改过）：要 $want 实际 $got"
# 签名：用板子上正在跑的旧管家（里面编着公钥）验新包；旧管家没这个功能或没启用签名就跳过（agent/tools/ppsign）
if [ -x "$AGENT" ] && "$AGENT" -help 2>&1 | grep -q verify-update; then
  curl -fsSL --retry 3 -m 60 -o "$DL/agent.gz.sig" "$RAW/tools/dist/prism-phone-agent-arm64.gz.sig" 2>/dev/null || : >"$DL/agent.gz.sig"
  "$AGENT" -verify-update "$DL/agent.gz" -verify-sig "$DL/agent.gz.sig" || die "管家升级包签名验不过（不是持有私钥的人打的包），没装"
fi
gunzip -c "$DL/agent.gz" > "$DL/agent" && chmod 755 "$DL/agent"
"$DL/agent" -version >/dev/null 2>&1 || die "新管家程序跑不起来（-version 失败）"
for f in "$DL"/*.start "$DL"/*_init.d_* "$DL"/*fan-control.sh; do sh -n "$f" || die "脚本语法错：$f"; done
say "下载完成，新管家版本 $("$DL/agent" -version)"

check_idle() {
  if rc-service prism-phone-agent status >/dev/null 2>&1; then
    state=$(curl -fsS -m5 http://127.0.0.1:8099/api/health) || die "现有管家状态未知，暂停安装"
    printf '%s' "$state" | grep -Eq '"busy"[[:space:]]*:[[:space:]]*false[[:space:]]*[,}]' ||
      die "请等待管家完成启动、升级、回归或数据任务后重试"
  fi
}
check_idle
# ---------- 3. 备份 ----------
mkdir -p /mmc/pp-save
list=""
[ -e "$AGENT" ] && list="$AGENT"  # 新板子第一次装还没有管家程序
for line in $FILES; do dst=$(echo "$line" | cut -d: -f2); [ -e "$dst" ] && list="$list $dst"; done
[ -e /etc/conf.d/prism-phone-agent ] && list="$list /etc/conf.d/prism-phone-agent"
[ -e /etc/init.d/swap ] && list="$list /etc/init.d/swap"  # 待机用的 swap 要改厂商这个脚本（5.7），备份好能回滚
# shellcheck disable=SC2086
if [ -n "$list" ]; then
  tar czf "$BAK" $list 2>/dev/null || die "备份失败"
  say "备份：$BAK"
else
  BAK=""
  say "新板子：没有旧文件要备份"
fi

# ---------- 4. 令牌和参数（/etc/conf.d/prism-phone-agent） ----------
CONF=/etc/conf.d/prism-phone-agent
if [ ! -f "$CONF" ]; then
  old=/etc/init.d/prism-phone-agent
  tok=$(sed -n 's/^export PP_TOKEN="\(.*\)"$/\1/p' "$old" 2>/dev/null)
  args=$(sed -n 's/^command_args="\([^$].*\)"$/\1/p' "$old" 2>/dev/null)
  if [ "${#tok}" -ge 16 ] && [ "$tok" != "改成你自己的令牌" ] && [ -n "$args" ]; then
    (umask 077; printf 'PP_TOKEN="%s"\nPP_ARGS="%s"\n' "$tok" "$args" > "$CONF")
    say "令牌和参数从旧启动脚本挪到 $CONF"
  else
    (umask 077; cp "$DL/host_board_etc_conf.d_prism-phone-agent.example" "$CONF")
    die "第一次装：已生成 $CONF，请改里面的 PP_TOKEN（至少 16 位）后再运行一次"
  fi
fi
chmod 600 "$CONF"
# 内存超卖 3 → 3.6（2026-11-23）：12GB 的机型（小米 13T 一台记 11.2G）混着开时 3 倍只够 6~7 台（3.5 倍差 0.2G 装不下 3 台 13T）；
# 实测 7 台（3 台 13T）把所有 App 各开 3 遍 + 同时看画面，实际每台约 2G，板子最少还剩 7.2G、没杀进程。
# 开机前「实际剩 ≥3G」的保险不变。只改老默认值（3、3.5），自己改过的不动
conf_changed=0
if grep -qE -- '-mem-overcommit (3|3\.5) ' "$CONF"; then
  sed -i -E 's/-mem-overcommit (3|3\.5) /-mem-overcommit 3.6 /' "$CONF"; conf_changed=1; say "内存超卖倍数改成 3.6"
fi

# ---------- 5. 替换有变化的文件 ----------
changed=""
for line in $FILES; do
  src=${line%%:*}; dst=$(echo "$line" | cut -d: -f2); mode=${line##*:}
  new="$DL/$(echo "$src" | tr / _)"
  if ! cmp -s "$new" "$dst"; then
    mkdir -p "$(dirname "$dst")"; install -m "$mode" "$new" "$dst"; changed="$changed $dst"; say "更新 $dst"
  fi
done
agent_changed=0
if ! cmp -s "$DL/agent" "$AGENT"; then
  [ -f "$AGENT" ] && cp -a "$AGENT" "$AGENT.prev"
  mkdir -p "$(dirname "$AGENT")"
  install -m 755 "$DL/agent" "$AGENT" || die "装管家程序失败"
  agent_changed=1; say "更新管家程序"
fi
has() { case "$changed " in *" $1 "*) return 0 ;; esac; return 1; }

# ---------- 5.5 蓝牙芯片模拟器（踩坑 #122）：有包没装就装；没包就不装（管家会把蓝牙关着） ----------
RCB=/mmc/pp-dist/pp-rootcanal-arm64-bundle.tgz
RCB_SHA=46d384c9a2104f128c9efe354abad905072661e3729556f0991a297cdcad62c6
# 本地没有就从仓库 tools/dist 取（20M 以内的复用件放仓库，换板不怕老板子坏）
if [ ! -f "$RCB" ] && [ ! -x /opt/pp-rootcanal/pp-rootcanal ] && [ -d /mmc ]; then
  mkdir -p /mmc/pp-dist
  if curl -fsSL --retry 3 -m 300 -o "$RCB.part" "$RAW/tools/dist/pp-rootcanal-arm64-bundle.tgz" 2>/dev/null &&
     [ "$(sha256sum "$RCB.part" | cut -d' ' -f1)" = "$RCB_SHA" ]; then
    mv "$RCB.part" "$RCB" && say "从仓库取到蓝牙芯片模拟器包"
  else
    rm -f "$RCB.part"
  fi
fi
if [ -f "$RCB" ] && [ ! -x /opt/pp-rootcanal/pp-rootcanal ]; then
  tar xzf "$RCB" -C /opt && say "装蓝牙芯片模拟器（/opt/pp-rootcanal）"
fi
if [ -x /opt/pp-rootcanal/pp-rootcanal ]; then
  fetch host/board/usr/local/bin/pp-rootcanal pp-rootcanal.wrapper
  cmp -s "$DL/pp-rootcanal.wrapper" /usr/local/bin/pp-rootcanal || { install -m 755 "$DL/pp-rootcanal.wrapper" /usr/local/bin/pp-rootcanal; say "更新 /usr/local/bin/pp-rootcanal"; }
fi

# ---------- 5.6 自己编的内核模块（踩坑 #129 / #134）：只给【和编它们时一模一样的内核】装 ----------
#   wlan.ko    虚拟 WiFi 驱动（内核的 mac80211_hwsim 改了名，手机里看不出是 WiFi 模拟器）
#   pp_uts.ko  每台手机自己的内核版本号（uname）
#   pp_mnt.ko  手机里读到的挂载表 / 输入设备 / CPU 时间 / 开机时间 / 本机端口 / 模块列表 / 网卡名去痕迹
#   pp_binder.ko 运行时多建 binder 设备（binder37…117），突破魔云腾写死的 36 个（12 台待机上限 → 39 台，踩坑 #178）
#   pp_evtime.ko 手机读触摸事件时换成手机自己的时钟（安卓 14/16 不再把小助手的触摸当过期丢掉，踩坑 #209）
# 魔云腾内核没带这些；仓库里的 .ko 是按 Q1 这版内核自带的头文件编的，换了内核（哪怕版本号一样）结构可能不同，不能装。
have_modules() {
  for mod in wlan pp_mnt pp_uts pp_binder pp_evtime; do
    [ -s "/opt/prism-phone/kmod/$mod.ko" ] || return 1
  done
}
KMOD_DIR=tools/dist/kmod/mytos-q1-6.1.141
KMOD_KERNEL="Linux version 6.1.141 (root@SWDM8607) (clang version 10.0.6 for Android NDK) #278 SMP PREEMPT Mon Oct 19 06:29:17 UTC 2026"
if [ "$(cat /proc/version 2>/dev/null)" = "$KMOD_KERNEL" ]; then
  mkdir -p /opt/prism-phone/kmod
  printf '%s\n' "$KMOD_KERNEL" > /opt/prism-phone/kmod/kernel.txt   # 管家 init.d 开机加载前按它核对内核
  for m in wlan pp_uts pp_mnt pp_binder pp_evtime; do
    fetch "$KMOD_DIR/$m.ko" "$m.ko"
    fetch "$KMOD_DIR/$m.ko.sha256" "$m.ko.sha256"
    if [ "$(sha256sum "$DL/$m.ko" | cut -d' ' -f1)" != "$(cut -d' ' -f1 "$DL/$m.ko.sha256")" ]; then
      say "· 内核模块 $m 校验不对，没装"; continue
    fi
    if ! cmp -s "$DL/$m.ko" "/opt/prism-phone/kmod/$m.ko"; then
      install -m 644 "$DL/$m.ko" "/opt/prism-phone/kmod/$m.ko"; say "装内核模块 /opt/prism-phone/kmod/$m.ko"
      # 新版本：没手机在跑时换上（有手机在跑就等下次开机）
      if [ -d "/sys/module/$m" ] && [ "$(docker ps -q 2>/dev/null | wc -l)" = 0 ]; then rmmod "$m" 2>/dev/null && say "卸下旧的 $m"; fi
    fi
  done
  # 以前用的原名驱动：没手机在跑时换成 wlan
  if [ -d /sys/module/mac80211_hwsim ] && [ "$(docker ps -q 2>/dev/null | wc -l)" = 0 ]; then rmmod mac80211_hwsim && say "卸下原名的 mac80211_hwsim（换成 wlan）"; fi
  rm -f /opt/prism-phone/kmod/mac80211_hwsim.ko
  rc-service prism-phone-agent kmods >/dev/null 2>&1 || true
  apk info -e hostapd >/dev/null 2>&1 && apk info -e iw >/dev/null 2>&1 && apk info -e dnsmasq >/dev/null 2>&1 && apk info -e iproute2 >/dev/null 2>&1 || { apk add -q iw hostapd dnsmasq iproute2 && say "装 WiFi 用的 iw / hostapd / dnsmasq / iproute2"; }
elif [ "$(cat /opt/prism-phone/kmod/kernel.txt 2>/dev/null)" = "$(cat /proc/version)" ] && have_modules; then
  # 内核换过、之前已经在这块板子上现编好了（auto-build.sh 写的 kernel.txt）
  rc-service prism-phone-agent kmods >/dev/null 2>&1 || true
  say "内核模块：用这块板子上现编的（内核和仓库里预编译的不一样）"
elif [ "$CHECK_ONLY" = 0 ]; then
  # 内核和预编译的对不上（魔云腾升级了固件）：后台照正在跑的内核现编、核对、装上（几十分钟，要联网）。
  # 编好之前手机照样能开，但没有 pp_mnt 的保护（容器写 sysrq、停用宿主机的盘挡不住）和去痕迹、虚拟 WiFi
  if ! pgrep -f 'kmod-auto-build' >/dev/null; then
    fetch host/kmod/board/auto-build.sh kmod-auto-build.sh
    nohup sh "$DL/kmod-auto-build.sh" "$REF" > /mmc/pp-build/kmod-auto.log 2>&1 &
  fi
  say "⚠ 内核和仓库里预编译的内核模块不一样：已在后台现编（几十分钟），进度看 /mmc/pp-build/kmod-auto.log；编好之前先别开手机"
fi

# ---------- 5.7 待机用的大 swap（踩坑 #177）----------
# 「待机」把手机内存换到 swap，腾出物理内存轮流多开几十台。魔云腾厂商的 /etc/init.d/swap 管着
# /mmc/data/swapfile（在 NVMe 大盘上，换进换出都快），但默认才几 G，挂不了几台。这里固化成 40G：
#   ① 把厂商脚本里的 SWAPSIZE 改成 40960（万一 swapfile 被删，开机它也按 40G 重建）；
#   ② 当前 swap 不够 40G 就立刻补到 40G（不用等重启）。
# 幂等：已经 ≥40G 就只认一下脚本、不动文件；有手机在跑（含待机）时不重建（swapoff 会把换出的页全读回来，
# 容易卡/爆内存），只改脚本下次重启生效。换新板 / 扩容板子跑一遍 install.sh 自动就位，不用再手改（踩坑 #177 续）。
SWAP_MB=40960
SWAPFILE=/mmc/data/swapfile
if [ "$CHECK_ONLY" = 0 ] && [ -d /mmc ] && [ -e /dev/nvme0n1p1 ]; then
  # ① 厂商脚本定成 40G（只改 SWAPSIZE=数字 那行，后面的注释不动；已是 40960 就跳过）
  if [ -f /etc/init.d/swap ] && grep -qE '^[[:space:]]*SWAPSIZE=[0-9]+' /etc/init.d/swap && ! grep -qE '^[[:space:]]*SWAPSIZE=40960([[:space:]]|#|$)' /etc/init.d/swap; then
    sed -i -E 's/^([[:space:]]*)SWAPSIZE=[0-9]+/\1SWAPSIZE=40960/' /etc/init.d/swap && say "厂商 swap 脚本 SWAPSIZE 改成 40960（40G）"
  fi
  # ② 现在的 swap 不足 40G 就补（留 1G 判断余量）；有手机在跑就不动文件
  # awk 没匹配到时输出空（且退出码 0，|| 兜不住）→ 先取值再兜成 0，否则 $(( / 1024 )) 语法错、脚本中途退出
  cur_kb=$(awk 'NR>1 && $1=="'"$SWAPFILE"'"{print $3}' /proc/swaps 2>/dev/null)
  case "$cur_kb" in ''|*[!0-9]*) cur_kb=0 ;; esac
  cur_mb=$(( cur_kb / 1024 ))
  if [ "$cur_mb" -lt $((SWAP_MB - 1024)) ]; then
    if [ "$(docker ps -q 2>/dev/null | wc -l)" != 0 ]; then
      say "· swap 现 ${cur_mb}M 不足 40G，但有手机在跑，先不重建（都关了重启板子，厂商脚本会按 40G 建）"
    else
      mkdir -p /mmc/data
      curfile_mb=0; [ -f "$SWAPFILE" ] && curfile_mb=$(( $(stat -c %s "$SWAPFILE" 2>/dev/null || echo 0) / 1048576 ))
      free_mb=$(df -m /mmc/data 2>/dev/null | tail -n1 | awk '{print $4}')
      if [ $(( ${free_mb:-0} + curfile_mb )) -gt $((SWAP_MB + 2048)) ]; then
        say "把待机用的 swap 补到 40G（现 ${cur_mb}M）"
        if [ -f "$SWAPFILE" ] && grep -q "^$SWAPFILE " /proc/swaps 2>/dev/null && ! swapoff "$SWAPFILE" 2>/dev/null; then
          say "· swapoff 失败（内存不够换回？），这次不重建 swap"
        else
        rm -f "$SWAPFILE"
        # fallocate 瞬间建（不写 40G 零）；个别内核 swapon 嫌它有洞，不认就退回 dd 实写
        made=0
        if fallocate -l ${SWAP_MB}M "$SWAPFILE" 2>/dev/null; then
          chmod 600 "$SWAPFILE"; mkswap "$SWAPFILE" >/dev/null 2>&1 && swapon "$SWAPFILE" 2>/dev/null && made=1
        fi
        if [ "$made" != 1 ]; then
          rm -f "$SWAPFILE"; dd if=/dev/zero of="$SWAPFILE" bs=1M count=$SWAP_MB 2>/dev/null
          chmod 600 "$SWAPFILE"; mkswap "$SWAPFILE" >/dev/null 2>&1 && swapon "$SWAPFILE" 2>/dev/null && made=1
        fi
        [ "$made" = 1 ] && say "40G swap 已就位" || say "· swap 没能建起来（看 /mmc 空间），待机容量会小"
        fi
      else
        say "· /mmc/data 空间不够建 40G swap（剩 ${free_mb}M），待机容量会小"
      fi
    fi
  fi
fi

# ---------- 6. 生效 ----------
check_idle
sysctl -q -p /etc/sysctl.d/98-pp-scale.conf; sysctl -q -p /etc/sysctl.d/99-pp-redir.conf
[ -e /dev/vndbinder ] || sh /etc/local.d/binder-nodes.start
if has /etc/local.d/pp-redir.start || ! nft list table ip prism_redir >/dev/null 2>&1; then
  sh /etc/local.d/pp-redir.start && say "网络规则已加载" || die "网络规则加载失败"
fi
for s in docker prism-phone-fan prism-phone-mihomo prism-phone-agent prism-phone-oled; do
  [ -f "/etc/init.d/$s" ] && { rc-update show default | grep -q "^ *$s " || rc-update add "$s" default; }
done
if has /etc/init.d/prism-phone-fan || has /usr/local/bin/fan-control.sh; then
  rc-service prism-phone-fan stop >/dev/null 2>&1; pkill -f '^/bin/sh /usr/local/bin/fan-control.sh'; sleep 1
  rc-service prism-phone-fan start
fi
running=$(docker ps -q | wc -l)
if has /etc/conf.d/docker; then
  if [ "$running" = 0 ]; then rc-service docker restart; sleep 3
  else say "⚠ docker 配置改了，但有 $running 台手机在跑，没重启 docker；手机都关了以后执行 rc-service docker restart"; fi
fi
has /etc/conf.d/ntpd && rc-service ntpd restart
has /etc/init.d/prism-phone-mihomo && rc-service prism-phone-mihomo restart
if [ "$agent_changed" = 1 ] || [ "$conf_changed" = 1 ] || has /etc/init.d/prism-phone-agent; then
  rc-service prism-phone-agent restart >/dev/null 2>&1 || rc-service prism-phone-agent start
fi
rc-service prism-phone-agent status >/dev/null 2>&1 || rc-service prism-phone-agent start
has /etc/init.d/prism-phone-oled && rc-service prism-phone-oled restart
# AI 控制公网隧道：只有配过（/etc/conf.d/prism-phone-ai-tunnel 存在）才管，脚本变了重启一下
# 在管理页「API」页关掉了外网入口（不在开机自启里）就别给它开回来
if [ -f /etc/conf.d/prism-phone-ai-tunnel ] && has /etc/init.d/prism-phone-ai-tunnel && rc-update show default 2>/dev/null | grep -q prism-phone-ai-tunnel; then
  rc-service prism-phone-ai-tunnel restart >/dev/null 2>&1 || say "⚠ AI 隧道重启失败，看 /var/log/pp-ai-tunnel.log"
fi

# ---------- 7. 管家起没起来，起不来就回滚 ----------
ok=0; i=0
while [ $i -lt 40 ]; do
  # 503 仅代表可达，继续等待依赖就绪。
  case "$(curl -s -m2 -o /dev/null -w '%{http_code}' 127.0.0.1:8099/api/health)" in 200) ok=1; break ;; 503) say "依赖尚未就绪，继续检查" ;; esac
  sleep 1; i=$((i + 1))
done
if [ "$ok" != 1 ]; then
  say "✗ 管家 40 秒内没起来，用备份换回去"
  rc-service prism-phone-agent stop >/dev/null 2>&1
  if [ -n "$BAK" ]; then
    tar xzf "$BAK" -C / && rc-service prism-phone-agent start
    die "已回滚到 $BAK（注意：mihomo、docker 配置、内核模块等已重启的服务没有跟着回退）；看 /var/log/pp-agent.log 找原因"
  fi
  die "新板子第一次装，没有旧版本可回滚；看 /var/log/pp-agent.log 找原因"
fi
say "管家已起来：$($AGENT -version)"
check || die "安装后体检有问题，见上面 ✗"
say "===== 完成，体检全部通过 ====="
