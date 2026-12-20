#!/bin/sh
# 【新板子第一次装】魔云腾 Q1 / Alpine + OpenRC：刷完机、SSH 进去、把老板子的 /mmc/pp-dist 拷过来之后，跑这一个脚本。
#
#   从同一发布提交的完整仓库运行，设置 PP_REF 为发布提交，PP_DIST 指向已验证的候选包。
#   sh host/board/bootstrap.sh --check
#   sh host/board/bootstrap.sh
# 前提（脚本会先查）：root；Alpine；NVMe 大盘挂在 /mmc；内核有 binder（静态 /dev/binder1.. 或 binderfs）；
#   /mmc/pp-dist 里有老板子 export-dist.sh 导出的 android-images.tar.gz（mihomo 没有就从官方下、蓝牙包没有就从仓库下）。
# 做的事：apk 换阿里源 + 装软件包 → Docker（数据放 /mmc）→ 导入安卓镜像 → 装 mihomo / 小屏程序 →
#   生成访问口令 → 调 install.sh 装管家和全部系统配置 → 打印网页地址和口令。重复跑没关系（已做的跳过）。
# 刷机、改 root 口令、开 SSH 见 docs/上板流程.md；Desktop Commander 远程（可选）也见那里。
set -u
REPO=${PP_REPO:-zhangchedan000/cloudtest-phone}
REF=${PP_REF:-main}
RAW="https://raw.githubusercontent.com/$REPO/$REF"
D=${PP_DIST:-/mmc/pp-dist}
# mihomo：/mmc/pp-dist 里没有就从官方 GitHub 发布页下（和 Q1 上在用的是同一个文件，解压后 sha256 一致）
MIHOMO_URL=https://github.com/MetaCubeX/mihomo/releases/download/v1.19.34/mihomo-linux-arm64-v1.19.34.gz
MIHOMO_SHA=022da41e03ce70641a2f50c485b4f69ade8f1c7aeeece2cf1ec45c614a029441   # 解压后的程序
CHECK=0; [ "${1:-}" = --check ] && CHECK=1
say() { echo "$(date '+%T') $*"; }
die() { say "✗ $*"; exit 1; }
ok() { say "✓ $*"; }

# ---------- 0. 前提 ----------
bad=0
[ "$(id -u)" = 0 ] && ok "root" || { say "✗ 要 root"; bad=1; }
grep -q '^ID=alpine' /etc/os-release 2>/dev/null && ok "Alpine $(sed -n 's/^VERSION_ID=//p' /etc/os-release)" || { say "✗ 不是 Alpine（这个脚本只给 Alpine 板子用）"; bad=1; }
mountpoint -q /mmc 2>/dev/null && ok "/mmc 挂着，剩 $(df -h /mmc | awk 'NR==2{print $4}')" || { say "✗ /mmc 没挂（NVMe 大盘）"; bad=1; }
if [ -e /dev/binder1 ] || grep -q binder /proc/filesystems; then ok "内核有 binder"; else say "✗ 内核没有 binder（Redroid 跑不了）"; bad=1; fi
[ -f "$D/android-images.tar.gz" ] && ok "安卓镜像包在" || { say "✗ 没有 $D/android-images.tar.gz（从老板子拷 /mmc/pp-dist，老板子上先跑 host/board/export-dist.sh）"; bad=1; }
[ -f "$D/mihomo-arm64.gz" ] && ok "mihomo 包在" || say "· 没有 $D/mihomo-arm64.gz：装的时候从官方 GitHub 下（校验 sha256）"
[ -f "$D/pp-rootcanal-arm64-bundle.tgz" ] && ok "蓝牙芯片模拟器包在" || say "· 没有蓝牙芯片模拟器包：装的时候从仓库 tools/dist 下（没有就手机蓝牙关着，别的照常）"
[ -s "$D/store-v2.json" ] && [ -s "$D/MANIFEST.txt" ] && [ -s "$D/android-images.list" ] ||
  die "需要 V2 的双商店包。旧包仅供历史恢复，请用 PP_DIST 指向新的候选目录。"
helper=$(dirname "$0")/store_bundle.py
[ -f "$(dirname "$0")/q1_inventory.py" ] && [ -f "$helper" ] && [ -f "$(dirname "$0")/../image/add-selinux.sh" ] || die "请使用完整仓库"

if [ "$CHECK" = 1 ]; then
  python3 -B "$helper" verify "$D" || die "迁移包校验失败"
fi
[ -e /sys/class/pwm/pwmchip1 ] && ok "风扇 PWM（pwmchip1）在" || say "· 没有 pwmchip1（不是 Q1？风扇脚本要按板子改）"
[ "$bad" = 0 ] || die "前提条件不满足，见上面 ✗"
[ "$CHECK" = 1 ] && { say "检查通过（--check 只查不改）"; exit 0; }

# ---------- 1. 软件包 ----------
grep -q mirrors.aliyun.com /etc/apk/repositories 2>/dev/null || {
  v=$(sed -n 's/^VERSION_ID=\([0-9]*\.[0-9]*\).*/\1/p' /etc/os-release)
  printf 'https://mirrors.aliyun.com/alpine/v%s/main\nhttps://mirrors.aliyun.com/alpine/v%s/community\n' "$v" "$v" > /etc/apk/repositories
  say "apk 换阿里源"
}
apk update -q || die "apk update 失败（网络？）"
apk add -q docker nftables logrotate curl git python3 pigz e2fsprogs e2fsprogs-extra util-linux iw hostapd dnsmasq iproute2 || die "装软件包失败"
ok "软件包"

# ---------- 2. Docker（数据放 /mmc，根分区只有 3.5G，踩坑 #119） ----------
if [ ! -f /etc/docker/daemon.json ]; then
  mkdir -p /etc/docker
  cat > /etc/docker/daemon.json <<'EOF'
{
    "userland-proxy": false,
    "log-driver": "json-file",
    "log-opts": { "max-size": "5m", "max-file": "3" },
    "bip": "10.6.157.1/24",
    "data-root": "/mmc"
}
EOF
  say "写 /etc/docker/daemon.json（data-root=/mmc）"
fi
rc-update show default | grep -q '^ *docker ' || rc-update add docker default
rc-update show default | grep -q '^ *local ' || rc-update add local default
rc-service docker status >/dev/null 2>&1 || rc-service docker start
i=0; while ! docker info >/dev/null 2>&1 && [ $i -lt 30 ]; do sleep 1; i=$((i + 1)); done
docker info >/dev/null 2>&1 || die "docker 起不来"
ok "Docker"

# ---------- 3. 安卓镜像 ----------
scratch=$(mktemp -d /mmc/pp-build-bootstrap.XXXXXX) || die "创建迁移工作区失败"
python3 -B "$helper" load "$D" || die "装载中止，未进入后续补丁阶段"
# A V2 bundle already contains the tested components. Restore labels only.
mkdir -p /mmc/pp-build
cp "$(dirname "$0")/../image/add-selinux.sh" "$scratch/add-selinux.sh" || die "缺少 SELinux 恢复脚本"
while IFS= read -r img; do
  case "$img" in
    prism-redroid-mali:15-gms-wifi-tel-apps) v=15 ;;
    prism-redroid-mali:16-gms-wifi-tel-apps) v=16 ;;
    *) die "商店镜像清单异常" ;;
  esac
  PP_LABEL_ONLY=1 PP_BUILD=/mmc/pp-build sh "$scratch/add-selinux.sh" "$img" "$v" >> /mmc/pp-build/add-selinux.log 2>&1 ||
    die "$img 文件标签恢复失败，停止安装"
done < "$D/android-images.list"
python3 -B "$helper" installed "$D" || die "镜像与导入清单不一致"
python3 -B - "$(dirname "$0")" <<'PY' || die "编解码组件未经验证，停止自动安装"
import sys
sys.path.insert(0,sys.argv[1])
from q1_inventory import inspect_codec,inventory
for info in inventory().values():
    if inspect_codec(info['id'])['status'] != 'matched-261':
        raise SystemExit(2)
PY
ok "安卓镜像"

# ---------- 4. mihomo / 小屏程序 ----------
if [ ! -x /usr/local/bin/mihomo ]; then
  if [ ! -f "$D/mihomo-arm64.gz" ]; then
    say "从官方 GitHub 下 mihomo"
    extra=$scratch/mihomo-arm64.gz
    curl -fsSL --retry 3 -m 600 -o "$extra" "$MIHOMO_URL" || die "下载 mihomo 失败（网络？）"
    [ "$(pigz -dc "$extra" | sha256sum | cut -d' ' -f1)" = "$MIHOMO_SHA" ] || { rm -f "$extra"; die "mihomo 校验不对"; }
  else
    extra=$D/mihomo-arm64.gz
  fi
  pigz -dc "$extra" > /usr/local/bin/mihomo && chmod 755 /usr/local/bin/mihomo || die "装 mihomo 失败"
fi
/usr/local/bin/mihomo -v >/dev/null 2>&1 || die "mihomo 跑不起来"
mkdir -p /mmc/pp-data/mihomo
if [ ! -x /usr/local/bin/pp-oled ]; then
  curl -fsSL --retry 3 "$RAW/tools/dist/pp-oled-arm64.gz" | gunzip > /usr/local/bin/pp-oled && chmod 755 /usr/local/bin/pp-oled || say "· 小屏程序没装上（不影响别的）"
fi
ok "mihomo / 小屏程序"

# ---------- 5. 访问口令（第一次生成随机的） ----------
CONF=/etc/conf.d/prism-phone-agent
if [ ! -f "$CONF" ]; then
  tok=$(head -c 18 /dev/urandom | base64 | tr -d '/+=' | cut -c1-24)
  args=$(curl -fsSL --retry 3 "$RAW/host/board/etc/conf.d/prism-phone-agent.example" | sed -n 's/^PP_ARGS="\(.*\)"$/\1/p')
  [ -n "$args" ] || die "取不到默认启动参数"
  (umask 077; printf 'PP_TOKEN="%s"\nPP_ARGS="%s"\n' "$tok" "$args" > "$CONF")
  say "生成访问口令（存在 $CONF，只有 root 能读）"
fi
chmod 600 "$CONF"

# ---------- 6. 管家 + 全部系统配置 ----------
curl -fsSL --retry 3 -o /tmp/pp-install.sh "$RAW/host/board/install.sh" || die "下载 install.sh 失败"
PP_REPO=$REPO sh /tmp/pp-install.sh "$REF" || die "install.sh 失败，看 /mmc/pp-install.log"

ip=$(ip -4 route get 1.1.1.1 2>/dev/null | sed -n 's/.* src \([0-9.]*\).*/\1/p')
tok=$(sed -n 's/^PP_TOKEN="\(.*\)"$/\1/p' "$CONF")
echo
say "===== 装好了 ====="
say "管理页：http://${ip:-板子IP}:8099"
say "访问口令：$tok"
say "以后更新：sh /tmp/pp-install.sh（见 README「部署 → 板子」）"
