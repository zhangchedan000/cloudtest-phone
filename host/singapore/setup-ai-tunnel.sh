#!/bin/bash
# 新加坡服务器（instance-20260730-1622，Ubuntu 24.04 + Nginx Proxy Manager）上为「AI 控制入口」做的一次性设置。
# 用法（root，在本目录）：bash setup-ai-tunnel.sh '<板子的 id_ed25519.pub 那一行>'
# 可重复执行。只加东西、不改现有站点 / 服务，不重启任何容器：
#   1. 用户 pptunnel：只能用钥匙登录、不能开终端、不能执行命令，只能在 172.19.0.1:18099 开一个反向转发
#   2. /etc/ssh/sshd_config 末尾加 Match User pptunnel 一段（sshd -t 通过才 reload，不通过自动还原）
#   3. iptables INPUT 放行 docker 网络 172.19.0.0/16 → 172.19.0.1:18099（NPM 容器连隧道），并写进 rules.v4
#   4. NPM 手写配置 ai-mcp-custom.conf + Let's Encrypt 证书 + 每天续期的 systemd 定时器
# 撤销：见文件末尾。
set -euo pipefail
cd "$(dirname "$0")"
PUB=${1:-}
DOMAIN=ai.orenge.ccwu.cc
LISTEN=172.19.0.1:18099
NPM=/opt/nginx-proxy-manager
say() { echo "== $*"; }

case "$PUB" in ssh-ed25519\ *) ;; *) echo "用法：bash $0 'ssh-ed25519 AAAA... pp-ai-tunnel'"; exit 1 ;; esac
ip -4 addr | grep -q "inet ${LISTEN%:*}/" || { echo "本机没有 ${LISTEN%:*}（NPM 的 docker 网络变了？）"; exit 1; }

# 1. 用户
if ! id pptunnel >/dev/null 2>&1; then
  useradd --system --create-home --home-dir /var/lib/pptunnel --shell /usr/sbin/nologin pptunnel
  passwd -l pptunnel >/dev/null
  say "建了用户 pptunnel"
fi
install -d -m 700 -o pptunnel -g pptunnel /var/lib/pptunnel/.ssh
AK=/var/lib/pptunnel/.ssh/authorized_keys
# restrict 关掉一切（转发、终端、agent…），再只开 port-forwarding；监听地址由 sshd 的 PermitListen 限死
printf 'restrict,port-forwarding %s\n' "$PUB" > "$AK"
chown pptunnel:pptunnel "$AK"; chmod 600 "$AK"
say "板子公钥已写入"

# 2. sshd
CFG=/etc/ssh/sshd_config
if ! grep -q '^# >>> cloudtest pptunnel' "$CFG"; then
  cp -a "$CFG" "$CFG.bak-pptunnel"
  cat >> "$CFG" <<EOT

# >>> cloudtest pptunnel（AI 控制入口反向隧道，仓库 host/singapore/setup-ai-tunnel.sh）
Match User pptunnel
	AuthenticationMethods publickey
	PasswordAuthentication no
	KbdInteractiveAuthentication no
	AllowTcpForwarding remote
	GatewayPorts clientspecified
	PermitListen $LISTEN
	PermitOpen none
	AllowAgentForwarding no
	AllowStreamLocalForwarding no
	PermitTunnel no
	PermitTTY no
	X11Forwarding no
	ForceCommand /bin/false
	ClientAliveInterval 15
	ClientAliveCountMax 3
# <<< cloudtest pptunnel
EOT
  if sshd -t; then systemctl reload ssh; say "sshd 已加 pptunnel 规则并 reload"
  else mv "$CFG.bak-pptunnel" "$CFG"; echo "sshd 配置检查没过，已还原"; exit 1; fi
fi

# 3. iptables
RULE=(-s 172.19.0.0/16 -d "${LISTEN%:*}/32" -p tcp -m tcp --dport "${LISTEN#*:}" -j ACCEPT)
iptables -C INPUT "${RULE[@]}" 2>/dev/null || { iptables -I INPUT 1 "${RULE[@]}"; say "iptables 放行 NPM → 隧道端口"; }
R4=/etc/iptables/rules.v4
if [ -f "$R4" ] && ! grep -q -- "--dport ${LISTEN#*:} -j ACCEPT" "$R4"; then
  cp -a "$R4" "$R4.bak-pptunnel"
  sed -i "0,/^-A INPUT /s||-A INPUT ${RULE[*]}\n-A INPUT |" "$R4"
  say "rules.v4 已持久化"
fi

# 4. NPM 配置 + 证书
CONF=$NPM/data/nginx/proxy_host/ai-mcp-custom.conf
if [ ! -s "$NPM/letsencrypt/live/$DOMAIN/fullchain.pem" ]; then
  # 先只放 80 端口那段让证书验证能过
  sed -n '1,/^}/p' ai-mcp-custom.conf > "$CONF"
  docker exec nginx-proxy-manager nginx -t && docker exec nginx-proxy-manager nginx -s reload
  docker exec nginx-proxy-manager certbot certonly --non-interactive --webroot -w /data/letsencrypt-acme-challenge \
    -d "$DOMAIN" --key-type ecdsa --keep-until-expiring
fi
cp ai-mcp-custom.conf "$CONF.new"
mv "$CONF.new" "$CONF"
if docker exec nginx-proxy-manager nginx -t; then docker exec nginx-proxy-manager nginx -s reload; say "NPM 已加载 $DOMAIN"
else rm -f "$CONF"; docker exec nginx-proxy-manager nginx -s reload; echo "nginx 配置检查没过，已删掉 $CONF"; exit 1; fi
install -m 644 ai-mcp-cert-renew.service ai-mcp-cert-renew.timer /etc/systemd/system/
systemctl daemon-reload; systemctl enable --now ai-mcp-cert-renew.timer >/dev/null 2>&1
say "证书每天自动续期（ai-mcp-cert-renew.timer）"
say "完成。板子上启用 prism-phone-ai-tunnel 服务后，用 https://$DOMAIN/mcp 测试"

# ---- 撤销（手动执行）----
# rm /opt/nginx-proxy-manager/data/nginx/proxy_host/ai-mcp-custom.conf && docker exec nginx-proxy-manager nginx -s reload
# systemctl disable --now ai-mcp-cert-renew.timer; rm /etc/systemd/system/ai-mcp-cert-renew.*
# 删 /etc/ssh/sshd_config 里「>>> cloudtest pptunnel」到「<<< cloudtest pptunnel」一段 → sshd -t && systemctl reload ssh
# iptables -D INPUT -s 172.19.0.0/16 -d 172.19.0.1/32 -p tcp -m tcp --dport 18099 -j ACCEPT；rules.v4 里删同一行
# userdel -r pptunnel
