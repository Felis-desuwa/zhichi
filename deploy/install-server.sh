#!/usr/bin/env bash
# 在 VPS 上安装 / 升级咫尺远程服务端（Debian / Ubuntu / 其他 systemd 发行版）。
#
#   sudo bash install-server.sh <域名> [证书邮箱]
#
# 同目录下要有 zhichi-server-linux-amd64（scripts/build.ps1 生成）。
# 重复运行只升级程序，不会覆盖已有配置和口令。
set -euo pipefail

DOMAIN="${1:-}"
EMAIL="${2:-}"
HERE="$(cd "$(dirname "$0")" && pwd)"
BIN="$HERE/zhichi-server-linux-amd64"
PREFIX=/opt/zhichi
CONF_DIR=/etc/zhichi
CONF="$CONF_DIR/server.json"

[ "$(id -u)" = 0 ] || { echo "请用 root 运行"; exit 1; }
[ -f "$BIN" ] || { echo "找不到 $BIN"; exit 1; }

id zhichi >/dev/null 2>&1 || useradd --system --home-dir /var/lib/zhichi --create-home --shell /usr/sbin/nologin zhichi
install -d -o root -g root -m 755 "$PREFIX"
install -m 755 "$BIN" "$PREFIX/zhichi-server"

if [ ! -f "$CONF" ]; then
  [ -n "$DOMAIN" ] || { echo "首次安装需要域名：sudo bash install-server.sh <域名> [邮箱]"; exit 1; }
  install -d -o root -g zhichi -m 750 "$CONF_DIR"
  TOKEN="$(head -c 18 /dev/urandom | base64 | tr -d '/+=' | head -c 24)"
  SECRET="$(head -c 32 /dev/urandom | base64 | tr -d '/+=' | head -c 40)"
  cat > "$CONF" <<EOF
{
  "domain": "$DOMAIN",
  "public_ip": "",
  "tls": "acme",
  "acme_email": "$EMAIL",
  "cert_dir": "/var/lib/zhichi/certs",
  "token": "$TOKEN",
  "turn": {
    "port": 3478,
    "tls_port": 5349,
    "relay_min": 49160,
    "relay_max": 49200,
    "secret": "$SECRET",
    "ttl_hours": 12
  }
}
EOF
  chown root:zhichi "$CONF"
  chmod 640 "$CONF"
  NEW=1
fi

cat > /etc/systemd/system/zhichi.service <<EOF
[Unit]
Description=Zhichi remote desktop relay (signaling + TURN)
After=network-online.target
Wants=network-online.target

[Service]
User=zhichi
Group=zhichi
WorkingDirectory=/var/lib/zhichi
ExecStart=$PREFIX/zhichi-server -config $CONF
Restart=always
RestartSec=2
LimitNOFILE=65535
AmbientCapabilities=CAP_NET_BIND_SERVICE
CapabilityBoundingSet=CAP_NET_BIND_SERVICE
NoNewPrivileges=true
ProtectSystem=strict
ProtectHome=true
ReadWritePaths=/var/lib/zhichi
PrivateTmp=true

[Install]
WantedBy=multi-user.target
EOF

# 防火墙：有 ufw 且已启用才动它；云厂商的安全组需要你在控制台另外放行同样的端口
if command -v ufw >/dev/null && ufw status | grep -q "Status: active"; then
  ufw allow 80/tcp
  ufw allow 443/tcp
  ufw allow 3478
  ufw allow 5349/tcp
  ufw allow 49160:49200/udp
fi

systemctl daemon-reload
systemctl enable zhichi >/dev/null
systemctl restart zhichi
sleep 2
systemctl --no-pager --lines=8 status zhichi || true

echo
echo "需要放行的端口：TCP 80, 443, 3478, 5349；UDP 3478, 49160-49200"
if [ "${NEW:-0}" = 1 ]; then
  echo "服务器口令（手机和电脑都要填）：$TOKEN"
  echo "配置文件：$CONF"
fi
echo "网页版：https://$(grep -o '"domain": *"[^"]*"' "$CONF" | cut -d'"' -f4)/"
