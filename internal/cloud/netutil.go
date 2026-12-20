package cloud

import (
	"context"
	"net"
	"net/http"
	"sort"
	"strings"
	"time"
)

const (
	ManagedSGName        = "phantomrelay-auto-sg"
	ManagedSGDescription = "phantomrelay-local-gateway"
)

// IsPublicIP reports whether ip is a valid globally routable unicast IP (rejects loopback,
// RFC1918/ULA private ranges, link-local, multicast, and unspecified addresses).
func IsPublicIP(ip net.IP) bool {
	if ip == nil {
		return false
	}
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified() {
		return false
	}
	// Also reject CGNAT 100.64.0.0/10 for IPv4
	if ip4 := ip.To4(); ip4 != nil {
		if ip4[0] == 100 && ip4[1] >= 64 && ip4[1] <= 127 {
			return false
		}
		if ip4[0] == 0 {
			return false
		}
	}
	return true
}

// NormalizeIngressCIDR normalizes either a bare IP or a CIDR string into a canonical
// security-group ingress CIDR.
//   - Bare IPv4 -> "<ip>/32" (must be a public IP)
//   - Bare IPv6 -> "<prefix>/64" (aggregated to /64 so RFC 4941 privacy temp addresses never break connectivity)
//   - Explicit CIDR -> validated canonical network string (rejects loopback/unspecified/link-local)
func NormalizeIngressCIDR(raw string) (cidr string, isV6 bool, ok bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", false, false
	}
	if strings.Contains(s, "/") {
		ip, ipNet, err := net.ParseCIDR(s)
		if err != nil || ip == nil || ipNet == nil {
			return "", false, false
		}
		ones, bits := ipNet.Mask.Size()
		if bits == 32 {
			// Reject 127.x.x.x or unspecified non-zero masks like 0.0.0.0/32
			if ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsMulticast() {
				return "", false, false
			}
			if ip.IsUnspecified() && ones != 0 {
				return "", false, false
			}
			return ipNet.String(), false, true
		}
		if bits == 128 {
			if ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsMulticast() {
				return "", true, false
			}
			if ip.IsUnspecified() && ones != 0 {
				return "", true, false
			}
			return ipNet.String(), true, true
		}
		return "", false, false
	}

	ip := net.ParseIP(s)
	if !IsPublicIP(ip) {
		return "", false, false
	}
	if ip4 := ip.To4(); ip4 != nil {
		return ip4.String() + "/32", false, true
	}
	// Aggregate bare IPv6 to /64 subnet prefix
	ip6 := ip.To16()
	mask := net.CIDRMask(64, 128)
	netIP := ip6.Mask(mask)
	return (&net.IPNet{IP: netIP, Mask: mask}).String(), true, true
}

// BuildDesiredCIDRs builds a deduplicated, deterministically sorted list of canonical
// security-group ingress CIDRs from detected egress IPs and optional user extra CIDRs.
func BuildDesiredCIDRs(directIPv4, overseasIPv4, directIPv6 string, syncIPv6 bool, extraCIDRs []string) []string {
	seen := make(map[string]struct{})
	add := func(raw string) {
		if c, _, ok := NormalizeIngressCIDR(raw); ok {
			seen[c] = struct{}{}
		}
	}
	add(directIPv4)
	add(overseasIPv4)
	if syncIPv6 {
		add(directIPv6)
	}
	for _, raw := range extraCIDRs {
		for _, part := range strings.Split(raw, ",") {
			add(part)
		}
	}
	out := make([]string, 0, len(seen))
	for c := range seen {
		out = append(out, c)
	}
	sort.Strings(out)
	return out
}

// SplitCIDRsByFamily separates canonical CIDRs into IPv4 and IPv6 slices.
func SplitCIDRsByFamily(cidrs []string) (v4 []string, v6 []string) {
	seen4 := make(map[string]struct{})
	seen6 := make(map[string]struct{})
	for _, raw := range cidrs {
		c, isV6, ok := NormalizeIngressCIDR(raw)
		if !ok {
			continue
		}
		if isV6 {
			if _, exists := seen6[c]; !exists {
				seen6[c] = struct{}{}
				v6 = append(v6, c)
			}
		} else {
			if _, exists := seen4[c]; !exists {
				seen4[c] = struct{}{}
				v4 = append(v4, c)
			}
		}
	}
	sort.Strings(v4)
	sort.Strings(v6)
	return v4, v6
}

// NewFamilyHTTPClient returns an HTTP client whose dialer is strictly pinned to
// network ("tcp4" or "tcp6"), preventing Happy Eyeballs from returning IPv6 on dual-stack
// endpoints when probing IPv4 egress (or vice versa).
func NewFamilyHTTPClient(network string, timeout time.Duration) *http.Client {
	d := &net.Dialer{
		Timeout:   timeout,
		KeepAlive: 15 * time.Second,
	}
	tr := &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialContext: func(ctx context.Context, _, addr string) (net.Conn, error) {
			return d.DialContext(ctx, network, addr)
		},
		TLSHandshakeTimeout: timeout,
		DisableKeepAlives:   true,
	}
	return &http.Client{
		Timeout:   timeout,
		Transport: tr,
	}
}
