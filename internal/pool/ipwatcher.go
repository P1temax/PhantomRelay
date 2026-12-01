package pool

import (
	"context"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

// PublicIPWatcher detects the local host's public egress IP and triggers
// SecurityGroup /32 synchronization across enabled cloud accounts on IP change.
type PublicIPWatcher struct {
	mu       sync.RWMutex
	lastIP   string
	client   *http.Client
	onChange func(oldIP, newIP string)
}

func NewPublicIPWatcher(onChange func(oldIP, newIP string)) *PublicIPWatcher {
	return &PublicIPWatcher{
		client:   &http.Client{Timeout: 5 * time.Second},
		onChange: onChange,
	}
}

func (w *PublicIPWatcher) CurrentIP() string {
	w.mu.RLock()
	defer w.mu.RUnlock()
	if w.lastIP == "" {
		return "127.0.0.1"
	}
	return w.lastIP
}

func (w *PublicIPWatcher) Refresh(ctx context.Context) string {
	// Prioritize domestic direct endpoints so users running split-tunnel VPN/Clash
	// get their true domestic ISP egress IP (matching direct connections to China cloud CVMs).
	endpoints := []string{
		"https://myip.ipip.net/s",
		"http://ip.3322.net",
		"https://4.ipw.cn",
		"https://api.ip.sb/ip",
		"https://ifconfig.me/ip",
	}
	var detected string
	for _, ep := range endpoints {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, ep, nil)
		if err != nil {
			continue
		}
		req.Header.Set("User-Agent", "curl/8.0")
		resp, err := w.client.Do(req)
		if err != nil {
			continue
		}
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 128))
		_ = resp.Body.Close()
		candidate := strings.TrimSpace(string(raw))
		if ip := net.ParseIP(candidate); ip != nil && ip.To4() != nil {
			detected = candidate
			break
		}
	}
	if detected == "" {
		return w.CurrentIP()
	}

	w.mu.Lock()
	old := w.lastIP
	changed := old != "" && old != detected
	w.lastIP = detected
	w.mu.Unlock()

	if changed && w.onChange != nil {
		w.onChange(old, detected)
	}
	return detected
}

func (w *PublicIPWatcher) Start(ctx context.Context) {
	w.Refresh(ctx)
	ticker := time.NewTicker(2 * time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			w.Refresh(ctx)
		}
	}
}
