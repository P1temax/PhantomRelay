package pool

import (
	"context"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"phantomrelay/internal/cloud"
)

// EgressSnapshot holds the host's detected public egress addresses across IPv4 direct,
// split-tunnel overseas IPv4 proxy (if different), and IPv6.
type EgressSnapshot struct {
	DirectIPv4   string    `json:"direct_ipv4"`
	OverseasIPv4 string    `json:"overseas_ipv4,omitempty"`
	DirectIPv6   string    `json:"direct_ipv6,omitempty"`
	UpdatedAt    time.Time `json:"updated_at,omitempty"`
}

func (s EgressSnapshot) Equal(other EgressSnapshot) bool {
	return s.DirectIPv4 == other.DirectIPv4 &&
		s.OverseasIPv4 == other.OverseasIPv4 &&
		s.DirectIPv6 == other.DirectIPv6
}

// PublicIPWatcher detects the local host's public egress IPs with strict tcp4/tcp6 family
// isolation so dual-stack IPv6 preference never masks IPv4 egress detection, and triggers
// declarative SecurityGroup synchronization across enabled cloud accounts on change.
type PublicIPWatcher struct {
	mu       sync.RWMutex
	last     EgressSnapshot
	clientV4 *http.Client
	clientV6 *http.Client
	onChange func(oldSnap, newSnap EgressSnapshot)

	directV4Endpoints   []string
	overseasV4Endpoints []string
	directV6Endpoints   []string
}

func NewPublicIPWatcher(onChange func(oldSnap, newSnap EgressSnapshot)) *PublicIPWatcher {
	return &PublicIPWatcher{
		clientV4: cloud.NewFamilyHTTPClient("tcp4", 4*time.Second),
		clientV6: cloud.NewFamilyHTTPClient("tcp6", 2500*time.Millisecond),
		onChange: onChange,
		// Prioritize domestic direct endpoints so users running split-tunnel VPN/Clash
		// get their true domestic ISP IPv4 egress (matching direct connections to China cloud CVMs).
		directV4Endpoints: []string{
			"https://myip.ipip.net/s",
			"http://ip.3322.net",
			"https://4.ipw.cn",
			"https://api-ipv4.ip.sb/ip",
			"https://api4.ipify.org",
		},
		// Overseas IPv4-only endpoints to detect split-tunnel Clash/VPN proxy egress IPv4.
		overseasV4Endpoints: []string{
			"https://api-ipv4.ip.sb/ip",
			"https://api4.ipify.org",
			"https://ipv4.icanhazip.com",
		},
		// Strict IPv6 endpoints (queried over tcp6) to observe dual-stack IPv6 egress.
		directV6Endpoints: []string{
			"https://6.ipw.cn",
			"https://api-ipv6.ip.sb/ip",
			"https://api6.ipify.org",
		},
	}
}

func (w *PublicIPWatcher) CurrentIP() string {
	w.mu.RLock()
	defer w.mu.RUnlock()
	if w.last.DirectIPv4 == "" {
		return "127.0.0.1"
	}
	return w.last.DirectIPv4
}

func (w *PublicIPWatcher) CurrentSnapshot() EgressSnapshot {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return w.last
}

func (w *PublicIPWatcher) probeFirst(ctx context.Context, client *http.Client, endpoints []string, wantV6 bool, perReqTimeout time.Duration) string {
	for _, ep := range endpoints {
		reqCtx, cancel := context.WithTimeout(ctx, perReqTimeout)
		req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, ep, nil)
		if err != nil {
			cancel()
			continue
		}
		req.Header.Set("User-Agent", "curl/8.0")
		resp, err := client.Do(req)
		if err != nil {
			cancel()
			continue
		}
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 128))
		_ = resp.Body.Close()
		cancel()
		candidate := strings.TrimSpace(string(raw))
		ip := net.ParseIP(candidate)
		if !cloud.IsPublicIP(ip) {
			continue
		}
		if wantV6 {
			if ip.To4() == nil && ip.To16() != nil {
				return ip.String()
			}
		} else {
			if ip4 := ip.To4(); ip4 != nil {
				return ip4.String()
			}
		}
	}
	return ""
}

// Refresh probes domestic IPv4, overseas IPv4, and IPv6 egress concurrently and notifies onChange
// whenever any detected address changes (including initial transition from empty to valid IP).
func (w *PublicIPWatcher) Refresh(ctx context.Context) EgressSnapshot {
	return w.refreshInternal(ctx, true)
}

// RefreshSilent updates cached egress snapshot without invoking the onChange callback
// (used by explicit manual sync endpoints that trigger SyncAllSecurityGroups directly).
func (w *PublicIPWatcher) RefreshSilent(ctx context.Context) EgressSnapshot {
	return w.refreshInternal(ctx, false)
}

func (w *PublicIPWatcher) refreshInternal(ctx context.Context, notify bool) EgressSnapshot {
	var directV4, overseasV4, directV6 string
	var wg sync.WaitGroup
	wg.Add(3)
	go func() {
		defer wg.Done()
		directV4 = w.probeFirst(ctx, w.clientV4, w.directV4Endpoints, false, 3500*time.Millisecond)
	}()
	go func() {
		defer wg.Done()
		overseasV4 = w.probeFirst(ctx, w.clientV4, w.overseasV4Endpoints, false, 3000*time.Millisecond)
	}()
	go func() {
		defer wg.Done()
		directV6 = w.probeFirst(ctx, w.clientV6, w.directV6Endpoints, true, 2200*time.Millisecond)
	}()
	wg.Wait()

	// If domestic direct endpoints all failed (e.g. running overseas or behind global VPN),
	// promote overseasV4 as primary DirectIPv4.
	if directV4 == "" && overseasV4 != "" {
		directV4 = overseasV4
		overseasV4 = ""
	}
	if overseasV4 == directV4 {
		overseasV4 = ""
	}

	w.mu.Lock()
	old := w.last
	next := old
	if directV4 != "" {
		next.DirectIPv4 = directV4
	}
	// Clear or update overseas/v6 accurately when primary detection succeeded
	if directV4 != "" || overseasV4 != "" || directV6 != "" {
		next.OverseasIPv4 = overseasV4
		next.DirectIPv6 = directV6
		next.UpdatedAt = time.Now()
	}
	changed := !old.Equal(next) && (next.DirectIPv4 != "" || next.DirectIPv6 != "")
	w.last = next
	w.mu.Unlock()

	if notify && changed && w.onChange != nil {
		w.onChange(old, next)
	}
	return next
}

func (w *PublicIPWatcher) Start(ctx context.Context) {
	// Periodic background refresh (initial synchronous probe is done by Manager.Start to avoid startup race)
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
