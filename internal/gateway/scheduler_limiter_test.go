package gateway

import (
	"testing"
	"time"

	"phantomrelay/internal/model"
)

func makeTestSlot(id, name string, provider model.ProviderType, region string, prio int, latencyMs int64, maxActive int) *OutboundSlot {
	s := &OutboundSlot{
		Node: model.Node{
			ID:       id,
			Name:     name,
			Provider: provider,
			Region:   region,
			Priority: prio,
		},
		Limiter: NewNodeLimiter(maxActive, 1000, 1000),
	}
	s.SetLatencyMs(latencyMs)
	s.maxActive.Store(int64(maxActive))
	return s
}

func TestParseRouteDirectiveAllModes(t *testing.T) {
	cases := []struct {
		user       string
		defMode    model.RoutingMode
		wantMode   model.RoutingMode
		wantKey    string
		wantRegion string
		wantNode   string
	}{
		{"", model.RouteRoundRobin, model.RouteRoundRobin, "", "", ""},
		{"rr", model.RouteSticky, model.RouteRoundRobin, "", "", ""},
		{"roundrobin", model.RouteSticky, model.RouteRoundRobin, "", "", ""},
		{"hash", model.RouteRoundRobin, model.RouteDstIPHash, "", "", ""},
		{"scan", model.RouteRoundRobin, model.RouteDstIPHash, "", "", ""},
		{"priority", model.RouteRoundRobin, model.RoutePriority, "", "", ""},
		{"prio", model.RouteRoundRobin, model.RoutePriority, "", "", ""},
		{"latency", model.RouteRoundRobin, model.RouteLowestLatency, "", "", ""},
		{"fast", model.RouteRoundRobin, model.RouteLowestLatency, "", "", ""},
		{"sticky-burp1", model.RouteRoundRobin, model.RouteSticky, "burp1", "", ""},
		{"sticky:sess2", model.RouteRoundRobin, model.RouteSticky, "sess2", "", ""},
		{"region-sh", model.RouteRoundRobin, model.RouteRegion, "", "sh", ""},
		{"region:aws", model.RouteRoundRobin, model.RouteRegion, "", "aws", ""},
		{"node-nd-42", model.RouteRoundRobin, model.RouteSticky, "", "", "nd-42"},
		{"custom-user", model.RouteSticky, model.RouteSticky, "custom-user", "", ""},
		{"custom-user", model.RouteRoundRobin, model.RouteRoundRobin, "", "", ""},
	}
	for _, tc := range cases {
		got := ParseRouteDirective(tc.user, tc.defMode)
		if got.Mode != tc.wantMode || got.SessionKey != tc.wantKey || got.RegionHint != tc.wantRegion || got.NodeIDHint != tc.wantNode {
			t.Errorf("ParseRouteDirective(%q, %q) = %+v, want mode=%q key=%q region=%q node=%q",
				tc.user, tc.defMode, got, tc.wantMode, tc.wantKey, tc.wantRegion, tc.wantNode)
		}
	}
}

func TestSchedulerSelectionStrategies(t *testing.T) {
	sched := NewScheduler()
	sched.stickyTTL = 80 * time.Millisecond

	s1 := makeTestSlot("nd-1", "ali-sh-1", model.ProviderAliyun, "cn-shanghai", 0, 80, 10)
	s2 := makeTestSlot("nd-2", "aws-tyo-1", model.ProviderAWS, "ap-northeast-1", 1, 25, 10)
	s3 := makeTestSlot("nd-3", "tx-bj-1", model.ProviderTencent, "ap-beijing", 2, 0, 10) // 0ms = unknown latency
	all := []*OutboundSlot{s3, s1, s2}

	// 1. Direct node pin by ID & by Name
	if got := sched.Select(all, ParseRouteDirective("node-nd-2", model.RouteRoundRobin), "1.1.1.1:80"); got.Node.ID != "nd-2" {
		t.Fatalf("expected direct pin nd-2 by ID, got %s", got.Node.ID)
	}
	if got := sched.Select(all, ParseRouteDirective("node-tx-bj-1", model.RouteRoundRobin), "1.1.1.1:80"); got.Node.ID != "nd-3" {
		t.Fatalf("expected direct pin nd-3 by Name, got %s", got.Node.ID)
	}

	// 2. Lowest latency picks s2 (25ms < 80ms, and ignores 0ms unknown)
	if got := sched.Select(all, ParseRouteDirective("latency", model.RouteRoundRobin), "1.1.1.1:80"); got.Node.ID != "nd-2" {
		t.Fatalf("expected lowest-latency nd-2, got %s", got.Node.ID)
	}

	// 3. Region filter by region substring and by provider name
	if got := sched.Select(all, ParseRouteDirective("region-shanghai", model.RouteRoundRobin), "1.1.1.1:80"); got.Node.ID != "nd-1" {
		t.Fatalf("expected region-shanghai -> nd-1, got %s", got.Node.ID)
	}
	if got := sched.Select(all, ParseRouteDirective("region-aws", model.RouteRoundRobin), "1.1.1.1:80"); got.Node.ID != "nd-2" {
		t.Fatalf("expected region-aws -> nd-2, got %s", got.Node.ID)
	}

	// 4. Priority mode respects priority order and overflows at >= 80% active conns
	if got := sched.Select(all, ParseRouteDirective("priority", model.RouteRoundRobin), "1.1.1.1:80"); got.Node.ID != "nd-1" {
		t.Fatalf("expected top priority nd-1 when idle, got %s", got.Node.ID)
	}
	for i := 0; i < 9; i++ {
		s1.Limiter.TryAcquireConn()
	}
	if got := sched.Select(all, ParseRouteDirective("priority", model.RouteRoundRobin), "1.1.1.1:80"); got.Node.ID != "nd-2" {
		t.Fatalf("expected priority overflow to nd-2 when nd-1 active=9/10, got %s", got.Node.ID)
	}
	for i := 0; i < 9; i++ {
		s1.Limiter.ReleaseConn()
	}

	// 5. Sticky session pins consistently, fails over if node removed, and rotates after TTL
	first := sched.Select(all, ParseRouteDirective("sticky-burp", model.RouteRoundRobin), "1.1.1.1:80")
	for i := 0; i < 5; i++ {
		again := sched.Select(all, ParseRouteDirective("sticky-burp", model.RouteRoundRobin), "2.2.2.2:443")
		if again.Node.ID != first.Node.ID {
			t.Fatalf("sticky session drifted from %s to %s", first.Node.ID, again.Node.ID)
		}
	}
	// Remove pinned node from candidate list -> must fail over cleanly
	remaining := []*OutboundSlot{}
	for _, s := range all {
		if s.Node.ID != first.Node.ID {
			remaining = append(remaining, s)
		}
	}
	failover := sched.Select(remaining, ParseRouteDirective("sticky-burp", model.RouteRoundRobin), "1.1.1.1:80")
	if failover == nil || failover.Node.ID == first.Node.ID {
		t.Fatalf("expected sticky failover to another node, got %+v", failover)
	}
	// Wait past stickyTTL -> entry expires cleanly
	time.Sleep(100 * time.Millisecond)
	if afterExp := sched.Select(all, ParseRouteDirective("sticky-burp", model.RouteRoundRobin), "1.1.1.1:80"); afterExp == nil {
		t.Fatalf("expected valid node after sticky TTL expiration")
	}
}

func TestNodeLimiterConnsDialRateAndUDP(t *testing.T) {
	lim := NewNodeLimiter(2, 3, 2)

	// Concurrency ceiling: 2 active allowed, 3rd denied even though dial tokens remain
	if !lim.TryAcquireConn() || !lim.TryAcquireConn() {
		t.Fatalf("expected first 2 connections to succeed")
	}
	if lim.TryAcquireConn() {
		t.Fatalf("expected 3rd concurrent connection to be rejected by maxActive=2")
	}
	if lim.ActiveConns() != 2 {
		t.Fatalf("expected ActiveConns=2, got %d", lim.ActiveConns())
	}

	// Release down to 0 and verify floor at 0 (no underflow)
	lim.ReleaseConn()
	lim.ReleaseConn()
	lim.ReleaseConn()
	if lim.ActiveConns() != 0 {
		t.Fatalf("expected ActiveConns floor at 0, got %d", lim.ActiveConns())
	}

	// Dial rate bucket exhaustion (initial 3 tokens, 3 already consumed above -> next should fail immediately)
	if lim.TryAcquireConn() {
		t.Fatalf("expected dial token bucket exhaustion after 3 rapid acquires")
	}

	// UDP PPS ceiling
	if !lim.AllowUDPPacket() || !lim.AllowUDPPacket() {
		t.Fatalf("expected first 2 UDP packets allowed")
	}
	if lim.AllowUDPPacket() {
		t.Fatalf("expected 3rd immediate UDP packet denied by maxUDPPPS=2")
	}

	// UpdateLimits raises ceiling
	lim.UpdateLimits(10, 100, 100)
	time.Sleep(30 * time.Millisecond)
	if !lim.TryAcquireConn() {
		t.Fatalf("expected connection allowed after raising dial rate and waiting")
	}
	lim.ReleaseConn()
}
