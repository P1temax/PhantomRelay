package provision

import (
	"encoding/json"
	"fmt"
	"strings"

	"phantomrelay/internal/model"
)

type NodeBootstrapParams struct {
	NodeID           string
	NodeName         string
	Protocol         model.ProtocolType
	ListenPort       int
	Credential       string
	MultiplexEnabled bool
	UoTEnabled       bool
	MirrorURL        string
	TTLMinutes       int
}

// RenderSingBoxServerConfig builds the exact sing-box JSON server configuration
// deployed on each ephemeral cloud host.
func RenderSingBoxServerConfig(p NodeBootstrapParams) (string, error) {
	var inbound map[string]any

	multiplex := map[string]any{
		"enabled": p.MultiplexEnabled,
		"padding": true,
	}

	switch p.Protocol {
	case model.ProtocolSS2022:
		inbound = map[string]any{
			"type":        "shadowsocks",
			"tag":         "ss-in",
			"listen":      "::",
			"listen_port": p.ListenPort,
			"method":      "2022-blake3-aes-128-gcm",
			"password":    p.Credential,
			"multiplex":   multiplex,
		}
	case model.ProtocolVLESSTLS:
		inbound = map[string]any{
			"type":        "vless",
			"tag":         "vless-in",
			"listen":      "::",
			"listen_port": p.ListenPort,
			"users": []map[string]any{
				{"name": p.NodeName, "uuid": p.Credential},
			},
			"multiplex": multiplex,
			"tls": map[string]any{
				"enabled":          true,
				"certificate_path": "/etc/sing-box/cert.pem",
				"key_path":         "/etc/sing-box/key.pem",
			},
		}
	case model.ProtocolTrojanTLS:
		inbound = map[string]any{
			"type":        "trojan",
			"tag":         "trojan-in",
			"listen":      "::",
			"listen_port": p.ListenPort,
			"users": []map[string]any{
				{"name": p.NodeName, "password": p.Credential},
			},
			"multiplex": multiplex,
			"tls": map[string]any{
				"enabled":          true,
				"certificate_path": "/etc/sing-box/cert.pem",
				"key_path":         "/etc/sing-box/key.pem",
			},
		}
	case model.ProtocolHysteria2:
		inbound = map[string]any{
			"type":        "hysteria2",
			"tag":         "hy2-in",
			"listen":      "::",
			"listen_port": p.ListenPort,
			"users": []map[string]any{
				{"name": p.NodeName, "password": p.Credential},
			},
			"tls": map[string]any{
				"enabled":          true,
				"certificate_path": "/etc/sing-box/cert.pem",
				"key_path":         "/etc/sing-box/key.pem",
			},
		}
	default:
		return "", fmt.Errorf("unsupported protocol: %s", p.Protocol)
	}

	cfg := map[string]any{
		"log": map[string]any{
			"level":     "warn",
			"timestamp": true,
		},
		"inbounds": []any{inbound},
		"outbounds": []any{
			map[string]any{
				"type": "direct",
				"tag":  "direct",
			},
		},
	}

	raw, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

// RenderCloudInit generates the full cloud-init bash UserData script that:
// 1) Tunes Linux TCP/UDP/FD kernel limits for high-concurrency port scanning.
// 2) Downloads prebuilt sing-box binary from domestic mirror.
// 3) Generates ephemeral self-signed TLS certs if TLS protocol is chosen.
// 4) Writes sing-box config and starts systemd unit + dead-man TTL watchdog.
func RenderCloudInit(p NodeBootstrapParams) (string, error) {
	sbConfig, err := RenderSingBoxServerConfig(p)
	if err != nil {
		return "", err
	}

	mirror := strings.TrimSpace(p.MirrorURL)
	if mirror == "" || strings.Contains(mirror, "mirror.ghproxy.com") {
		mirror = "https://gh-proxy.com/https://github.com/SagerNet/sing-box/releases/download/v1.9.7/sing-box-1.9.7-linux-amd64.tar.gz"
	}

	ttlSec := p.TTLMinutes * 60
	if ttlSec <= 0 {
		ttlSec = 7200
	}

	needsTLS := p.Protocol == model.ProtocolVLESSTLS || p.Protocol == model.ProtocolTrojanTLS || p.Protocol == model.ProtocolHysteria2
	tlsBlock := ""
	if needsTLS {
		tlsBlock = `
# Generate ephemeral self-signed ECDSA TLS cert for encrypted tunnel
openssl ecparam -genkey -name prime256v1 -out /etc/sing-box/key.pem
openssl req -new -x509 -days 7 -key /etc/sing-box/key.pem -out /etc/sing-box/cert.pem -subj "/CN=cdn.phantomrelay.local"
`
	}

	script := fmt.Sprintf(`#!/bin/bash
set -euo pipefail
exec > >(tee -a /var/log/phantomrelay-init.log) 2>&1

# 1. Kernel tuning for high-concurrency TCP/UDP proxy & port scanning
cat <<'EOF' > /etc/sysctl.d/99-phantomrelay.conf
fs.file-max = 2097152
net.core.somaxconn = 65535
net.core.netdev_max_backlog = 32768
net.ipv4.ip_local_port_range = 1024 65535
net.ipv4.tcp_tw_reuse = 1
net.ipv4.tcp_fin_timeout = 15
net.ipv4.tcp_max_syn_backlog = 16384
net.netfilter.nf_conntrack_max = 262144
EOF
sysctl --system || true
ulimit -n 65535 || true

# 2. Install sing-box binary with multi-mirror fallback
mkdir -p /etc/sing-box /opt/phantomrelay
cd /tmp
SB_URLS=(
  "%s"
  "https://gh-proxy.com/https://github.com/SagerNet/sing-box/releases/download/v1.9.7/sing-box-1.9.7-linux-amd64.tar.gz"
  "https://hk.gh-proxy.com/https://github.com/SagerNet/sing-box/releases/download/v1.9.7/sing-box-1.9.7-linux-amd64.tar.gz"
  "https://cdn.gh-proxy.com/https://github.com/SagerNet/sing-box/releases/download/v1.9.7/sing-box-1.9.7-linux-amd64.tar.gz"
  "https://ghfast.top/https://github.com/SagerNet/sing-box/releases/download/v1.9.7/sing-box-1.9.7-linux-amd64.tar.gz"
  "https://github.com/SagerNet/sing-box/releases/download/v1.9.7/sing-box-1.9.7-linux-amd64.tar.gz"
)
DOWNLOADED=0
for u in "${SB_URLS[@]}"; do
  if curl -fsSL --retry 2 --connect-timeout 8 --max-time 35 "$u" -o sing-box.tar.gz && tar -tzf sing-box.tar.gz >/dev/null 2>&1; then
    DOWNLOADED=1
    break
  fi
  rm -f sing-box.tar.gz
done
if [ "$DOWNLOADED" -ne 1 ]; then
  echo "failed to download sing-box from all mirrors" >&2
  exit 1
fi
tar -xzf sing-box.tar.gz
install -m 0755 sing-box-*/sing-box /usr/local/bin/sing-box
rm -rf sing-box*
%s
# 3. Write sing-box server configuration
cat <<'EOF' > /etc/sing-box/config.json
%s
EOF

# 4. Systemd unit with elevated FD limit
cat <<'EOF' > /etc/systemd/system/phantomrelay-node.service
[Unit]
Description=PhantomRelay sing-box Ephemeral Node (%s)
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
LimitNOFILE=65535
ExecStart=/usr/local/bin/sing-box run -c /etc/sing-box/config.json
Restart=on-failure
RestartSec=2s

[Install]
WantedBy=multi-user.target
EOF

systemctl daemon-reload
systemctl enable --now phantomrelay-node.service

# 5. Dead-man watchdog: stop proxy daemon after TTL if lease is not renewed
nohup bash -c "sleep %d && systemctl stop phantomrelay-node.service" >/dev/null 2>&1 &
`, mirror, tlsBlock, sbConfig, p.NodeName, ttlSec)

	return script, nil
}
