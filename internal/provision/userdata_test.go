package provision

import (
	"encoding/json"
	"os/exec"
	"strings"
	"testing"

	"phantomrelay/internal/model"
)

func TestRenderSingBoxAndCloudInitAllProtocols(t *testing.T) {
	protocols := []struct {
		proto    model.ProtocolType
		cred     string
		wantType string
		needsTLS bool
	}{
		{model.ProtocolSS2022, "AAAAAAAAAAAAAAAAAAAAAA==", "shadowsocks", false},
		{model.ProtocolVLESSTLS, "11111111-2222-3333-4444-555555555555", "vless", true},
		{model.ProtocolTrojanTLS, "trojan-pass-123", "trojan", true},
		{model.ProtocolHysteria2, "hy2-pass-456", "hysteria2", true},
	}

	bashPath, hasBash := exec.LookPath("bash")

	for _, tc := range protocols {
		t.Run(string(tc.proto), func(t *testing.T) {
			params := NodeBootstrapParams{
				NodeName:         "rp-test-01",
				Protocol:         tc.proto,
				ListenPort:       34567,
				Credential:       tc.cred,
				MultiplexEnabled: true,
				UoTEnabled:       true,
				MirrorURL:        "https://mirror.ghproxy.com/old-broken-mirror.tar.gz", // should auto-fallback
				TTLMinutes:       90,
			}

			// 1. Validate sing-box JSON structure
			cfgStr, err := RenderSingBoxServerConfig(params)
			if err != nil {
				t.Fatalf("RenderSingBoxServerConfig(%s): %v", tc.proto, err)
			}
			var parsed struct {
				Inbounds []map[string]any `json:"inbounds"`
				Outbounds []map[string]any `json:"outbounds"`
			}
			if err := json.Unmarshal([]byte(cfgStr), &parsed); err != nil {
				t.Fatalf("invalid sing-box JSON for %s: %v", tc.proto, err)
			}
			if len(parsed.Inbounds) != 1 || parsed.Inbounds[0]["type"] != tc.wantType {
				t.Fatalf("unexpected inbound for %s: %+v", tc.proto, parsed.Inbounds)
			}
			if len(parsed.Outbounds) != 1 || parsed.Outbounds[0]["type"] != "direct" {
				t.Fatalf("unexpected outbound for %s: %+v", tc.proto, parsed.Outbounds)
			}

			// 2. Validate cloud-init script content & bash syntax
			script, err := RenderCloudInit(params)
			if err != nil {
				t.Fatalf("RenderCloudInit(%s): %v", tc.proto, err)
			}
			if strings.Contains(script, "mirror.ghproxy.com") {
				t.Fatalf("deprecated mirror.ghproxy.com was not replaced")
			}
			if !strings.Contains(script, "INITIAL_TTL=5400") || !strings.Contains(script, "HARD_CAP=86400") || !strings.Contains(script, "PORT=34567") {
				t.Fatalf("expected activity-aware 90m (5400s) dead-man watchdog in cloud-init")
			}
			if tc.needsTLS && !strings.Contains(script, "openssl req -new -x509") {
				t.Fatalf("expected TLS cert generation for %s", tc.proto)
			}
			if !tc.needsTLS && strings.Contains(script, "openssl req -new -x509") {
				t.Fatalf("did not expect TLS cert generation for %s", tc.proto)
			}

			if hasBash == nil {
				cmd := exec.Command(bashPath, "-n")
				cmd.Stdin = strings.NewReader(script)
				if out, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("cloud-init bash syntax error for %s: %v\n%s", tc.proto, err, string(out))
				}
			}
		})
	}

	// Unsupported protocol must error
	if _, err := RenderSingBoxServerConfig(NodeBootstrapParams{Protocol: "unknown-proto"}); err == nil {
		t.Fatalf("expected error for unsupported protocol")
	}
}
