package gateway

import (
	"hash/fnv"
	"net"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"phantomrelay/internal/model"
)

type RouteDirective struct {
	Mode       model.RoutingMode
	SessionKey string
	RegionHint string
	NodeIDHint string
}

// ParseRouteDirective parses routing hints from proxy username.
// Examples:
//   "rr"             -> Round-Robin
//   "hash"           -> Dst-IP Consistent Hash (ideal for TCP/UDP port scan)
//   "sticky-burp1"   -> Sticky session pinned by key "burp1"
//   "region-sh"      -> Filter nodes whose region contains "sh"
//   "priority"       -> Respect UI drag-and-drop node priority order
//   "latency"        -> Lowest RTT healthy node
//   "node-nd-abc123" -> Pin to a specific node ID
func ParseRouteDirective(username string, defaultMode model.RoutingMode) RouteDirective {
	u := strings.TrimSpace(strings.ToLower(username))
	if u == "" {
		return RouteDirective{Mode: defaultMode}
	}
	switch {
	case u == "rr" || u == "roundrobin":
		return RouteDirective{Mode: model.RouteRoundRobin}
	case u == "hash" || u == "dst-ip-hash" || u == "scan":
		return RouteDirective{Mode: model.RouteDstIPHash}
	case u == "priority" || u == "prio":
		return RouteDirective{Mode: model.RoutePriority}
	case u == "latency" || u == "lowest-latency" || u == "fast":
		return RouteDirective{Mode: model.RouteLowestLatency}
	case strings.HasPrefix(u, "sticky-"):
		return RouteDirective{Mode: model.RouteSticky, SessionKey: strings.TrimPrefix(u, "sticky-")}
	case strings.HasPrefix(u, "sticky:"):
		return RouteDirective{Mode: model.RouteSticky, SessionKey: strings.TrimPrefix(u, "sticky:")}
	case strings.HasPrefix(u, "region-"):
		return RouteDirective{Mode: model.RouteRegion, RegionHint: strings.TrimPrefix(u, "region-")}
	case strings.HasPrefix(u, "region:"):
		return RouteDirective{Mode: model.RouteRegion, RegionHint: strings.TrimPrefix(u, "region:")}
	case strings.HasPrefix(u, "node-"):
		return RouteDirective{Mode: model.RouteSticky, NodeIDHint: strings.TrimPrefix(u, "node-")}
	default:
		// Treat unknown custom username as a sticky session key when default is sticky,
		// otherwise fall back to default mode.
		if defaultMode == model.RouteSticky {
			return RouteDirective{Mode: model.RouteSticky, SessionKey: u}
		}
		return RouteDirective{Mode: defaultMode}
	}
}

type stickyEntry struct {
	nodeID    string
	expiresAt time.Time
}

type Scheduler struct {
	rrCounter atomic.Uint64
	stickyMu  sync.Mutex
	stickyMap map[string]stickyEntry
	stickyTTL time.Duration
}

func NewScheduler() *Scheduler {
	return &Scheduler{
		stickyMap: make(map[string]stickyEntry),
		stickyTTL: 15 * time.Minute,
	}
}

func (s *Scheduler) Select(candidates []*OutboundSlot, directive RouteDirective, targetAddr string) *OutboundSlot {
	if len(candidates) == 0 {
		return nil
	}

	// Direct node pin
	if directive.NodeIDHint != "" {
		for _, c := range candidates {
			if strings.EqualFold(c.Node.ID, directive.NodeIDHint) || strings.EqualFold(c.Node.Name, directive.NodeIDHint) {
				return c
			}
		}
	}

	// Region filter
	filtered := candidates
	if directive.Mode == model.RouteRegion && directive.RegionHint != "" {
		var matched []*OutboundSlot
		for _, c := range candidates {
			if strings.Contains(strings.ToLower(c.Node.Region), directive.RegionHint) ||
				strings.Contains(strings.ToLower(string(c.Node.Provider)), directive.RegionHint) {
				matched = append(matched, c)
			}
		}
		if len(matched) > 0 {
			filtered = matched
		}
	}

	// Sort deterministically by Priority ASC, then ID ASC for consistent hashing & priority mode
	ordered := make([]*OutboundSlot, len(filtered))
	copy(ordered, filtered)
	sort.Slice(ordered, func(i, j int) bool {
		if ordered[i].Node.Priority != ordered[j].Node.Priority {
			return ordered[i].Node.Priority < ordered[j].Node.Priority
		}
		return ordered[i].Node.ID < ordered[j].Node.ID
	})

	switch directive.Mode {
	case model.RouteDstIPHash:
		host := targetAddr
		if h, _, err := net.SplitHostPort(targetAddr); err == nil {
			host = h
		}
		h := fnv.New32a()
		_, _ = h.Write([]byte(host))
		idx := int(h.Sum32()) % len(ordered)
		return ordered[idx]

	case model.RouteSticky:
		key := directive.SessionKey
		if key == "" {
			key = "default"
		}
		s.stickyMu.Lock()
		defer s.stickyMu.Unlock()
		now := time.Now()
		if entry, ok := s.stickyMap[key]; ok && now.Before(entry.expiresAt) {
			for _, c := range ordered {
				if c.Node.ID == entry.nodeID {
					entry.expiresAt = now.Add(s.stickyTTL)
					s.stickyMap[key] = entry
					return c
				}
			}
		}
		chosen := ordered[int(s.rrCounter.Add(1)-1)%len(ordered)]
		s.stickyMap[key] = stickyEntry{
			nodeID:    chosen.Node.ID,
			expiresAt: now.Add(s.stickyTTL),
		}
		return chosen

	case model.RouteLowestLatency:
		best := ordered[0]
		for _, c := range ordered[1:] {
			bestLat := best.LatencyMs()
			curLat := c.LatencyMs()
			if bestLat == 0 {
				bestLat = 9999
			}
			if curLat == 0 {
				curLat = 9999
			}
			if curLat < bestLat {
				best = c
			}
		}
		return best

	case model.RoutePriority:
		// Pick highest-priority node that has headroom (< 80% max active conns), else fallback to top priority
		for _, c := range ordered {
			if c.Limiter.ActiveConns() < c.MaxActiveConns()*8/10+1 {
				return c
			}
		}
		return ordered[0]

	case model.RouteRoundRobin, model.RouteRegion:
		fallthrough
	default:
		idx := int(s.rrCounter.Add(1)-1) % len(ordered)
		return ordered[idx]
	}
}
