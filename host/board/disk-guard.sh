#!/bin/sh
# 根分区慢性撑盘守卫（踩坑 #193/#195 收尾）。阿什本根分区只有 3.5G，容易被旧备份、临时文件、
# 漏到根盘的缓存慢慢填满——满了会连环炸（DC 存不了配置、docker 手机 Exited 255）。
# 装到 /etc/periodic/daily/（板子 crond 每天 02:00 跑一次 run-parts），只删「确定能安全删」的东西，
# 绝不碰镜像、容器、手机数据、/mmc 大盘。手动跑一次也行：sh disk-guard.sh
#
# 安装：cp host/board/disk-guard.sh /etc/periodic/daily/pp-disk-guard && chmod 755 /etc/periodic/daily/pp-disk-guard
set -u
AGENT_DIR=/opt/prism-phone
KEEP_BACKUPS=2   # 管家旧备份留最新几个（每个 ~11M，回滚用）
TMP_AGE_DAYS=3   # /tmp 里多少天没动的普通文件删掉
LOG_AGE_DAYS=7   # 旧轮转日志留几天

log() { logger -t pp-disk-guard "$*" 2>/dev/null; echo "pp-disk-guard: $*"; }

before=$(df -Pm / | awk 'NR==2{print $4}')

# 1) 管家旧备份（.bak / .bak-* / .bak.* / .prev）只留最新 KEEP_BACKUPS 个
ls -t "$AGENT_DIR"/prism-phone-agent.bak* "$AGENT_DIR"/prism-phone-agent.prev 2>/dev/null \
  | tail -n +$((KEEP_BACKUPS + 1)) | while IFS= read -r f; do
      [ -n "$f" ] && rm -f "$f" && log "删旧管家备份 $(basename "$f")"
    done

# 2) /tmp 里超过 TMP_AGE_DAYS 天没动的普通文件（不碰目录、不碰别人正用的）
find /tmp -maxdepth 1 -type f -mtime +"$TMP_AGE_DAYS" -delete 2>/dev/null || true

# 3) DC puppeteer 缓存若又漏到根盘（#193 本应是指向 /mmc 的软链；万一变回实体目录就清空）
d=/root/.claude-server-commander/puppeteer-cache
if [ -d "$d" ] && [ ! -L "$d" ]; then
  rm -rf "${d:?}/"* 2>/dev/null && log "清掉漏在根盘的 puppeteer 缓存（应在 /mmc，见 #193）"
fi

# 4) /var/log 里超过 LOG_AGE_DAYS 天的轮转日志（logrotate 偶尔留着没删的大文件）
find /var/log -maxdepth 1 -type f \( -name '*.log-*' -o -name '*.gz' -o -name '*.old' \) \
  -mtime +"$LOG_AGE_DAYS" -delete 2>/dev/null || true

# 5) 真紧张了（<350M）才清 docker 悬空层（无引用的中间层，安全；不碰有标签的镜像）
avail=$(df -Pm / | awk 'NR==2{print $4}')
if [ "${avail:-9999}" -lt 350 ]; then
  log "⚠ 根分区告急：剩 ${avail}M，清 docker 悬空层"
  docker image prune -f >/dev/null 2>&1 || true
  avail=$(df -Pm / | awk 'NR==2{print $4}')
fi

log "完成：根分区 $(df -h / | awk 'NR==2{print $4}') 空闲（清理前 ${before}M）"
