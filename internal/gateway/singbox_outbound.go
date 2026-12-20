package gateway

import (
	"context"
	"fmt"
	"net"
	"sync"
	"sync/atomic"
	"time"

	box "github.com/sagernet/sing-box"
	"github.com/sagernet/sing-box/adapter"
	C "github.com/sagernet/sing-box/constant"
	"github.com/sagernet/sing-box/option"
	M "github.com/sagernet/sing/common/metadata"

	"phantomrelay/internal/model"
)

// ErrorWindow tracks a rolling 60-second window (12 x 5s buckets) of dial/relay outcomes
// for passive health checking and automatic ban/rate-limit rotation.
type ErrorWindow struct {
	mu      sync.Mutex
	buckets [12]struct {
		slot int64
		ok   int64
		fail int64
	}
}

func NewErrorWindow() *ErrorWindow {
	return &ErrorWindow{}
}

func (w *ErrorWindow) Record(success bool) {
	if w == nil {
		return
	}
	nowSlot := time.Now().Unix() / 5
	idx := int(nowSlot % 12)
	w.mu.Lock()
	if w.buckets[idx].slot != nowSlot {
		w.buckets[idx].slot = nowSlot
		w.buckets[idx].ok = 0
		w.buckets[idx].fail = 0
	}
	if success {
		w.buckets[idx].ok++
	} else {
		w.buckets[idx].fail++
	}
	w.mu.Unlock()
}

func (w *ErrorWindow) Stats() (total int64, errs int64, rate float64) {
	if w == nil {
		return 0, 0, 0
	}
	nowSlot := time.Now().Unix() / 5
	minSlot := nowSlot - 11
	w.mu.Lock()
	var okSum, failSum int64
	for i := range w.buckets {
		if w.buckets[i].slot >= minSlot && w.buckets[i].slot <= nowSlot {
			okSum += w.buckets[i].ok
			failSum += w.buckets[i].fail
		}
	}
	w.mu.Unlock()
	total = okSum + failSum
	errs = failSum
	if total > 0 {
		rate = float64(errs) / float64(total)
	}
	return total, errs, rate
}

func (w *ErrorWindow) Reset() {
	if w == nil {
		return
	}
	w.mu.Lock()
	for i := range w.buckets {
		w.buckets[i].slot = 0
		w.buckets[i].ok = 0
		w.buckets[i].fail = 0
	}
	w.mu.Unlock()
}

// OutboundSlot wraps an isolated, hot-swappable sing-box Outbound instance for one cloud node.
type OutboundSlot struct {
	Node             model.Node
	Box              *box.Box
	Outbound         adapter.Outbound
	Limiter          *NodeLimiter
	Window           *ErrorWindow
	ConsecutiveFails int

	TotalConns    atomic.Int64
	BytesTx       atomic.Int64
	BytesRx       atomic.Int64
	UDPPackets    atomic.Int64
	ErrorsCount   atomic.Int64
	ProbeRound    atomic.Int64
	LastAutoBanAt atomic.Int64
	latencyMs     atomic.Int64
	maxActive     atomic.Int64
	ready         atomic.Bool
	draining      atomic.Bool
}

func (s *OutboundSlot) RecordSuccess() {
	if s.Window != nil {
		s.Window.Record(true)
	}
}

func (s *OutboundSlot) RecordFailure() {
	s.ErrorsCount.Add(1)
	if s.Window != nil {
		s.Window.Record(false)
	}
}

func (s *OutboundSlot) LatencyMs() int64 {
	return s.latencyMs.Load()
}

func (s *OutboundSlot) SetLatencyMs(ms int64) {
	s.latencyMs.Store(ms)
}

func (s *OutboundSlot) MaxActiveConns() int64 {
	return s.maxActive.Load()
}

func (s *OutboundSlot) DialTCP(ctx context.Context, addr string) (net.Conn, error) {
	dest := M.ParseSocksaddr(addr)
	return s.Outbound.DialContext(ctx, "tcp", dest)
}

func (s *OutboundSlot) ListenUDP(ctx context.Context, addr string) (net.PacketConn, error) {
	dest := M.ParseSocksaddr(addr)
	return s.Outbound.ListenPacket(ctx, dest)
}

// ProbeHealth performs a protocol-aware liveness check and returns measured RTT in ms.
//   - Hysteria2 (UDP/QUIC): dials through the real sing-box QUIC tunnel so UDP-only nodes work cleanly.
//   - TCP protocols (SS2022/VLESS/Trojan): fast TCP handshake, plus optional end-to-end tunnel
//     verification when deepCheck is true to catch wedged sing-box daemons with open ports.
func (s *OutboundSlot) ProbeHealth(ctx context.Context, deepCheck bool) (int64, error) {
	if s.Node.Protocol == model.ProtocolHysteria2 {
		return s.probeTunnel(ctx)
	}
	rtt, err := s.ProbeTCPPort(ctx)
	if err != nil {
		return 0, err
	}
	if deepCheck && s.Node.Provider != model.ProviderLocalSim {
		if tRtt, tErr := s.probeTunnel(ctx); tErr != nil {
			return 0, fmt.Errorf("tunnel deep probe failed: %w", tErr)
		} else if tRtt > 0 {
			return tRtt, nil
		}
	}
	return rtt, nil
}

func (s *OutboundSlot) probeTunnel(ctx context.Context) (int64, error) {
	targets := []string{"223.5.5.5:53", "1.1.1.1:80"}
	if s.Node.Provider == model.ProviderLocalSim {
		// In local-sim unit tests (which may run offline), probe the local node's own loopback port
		// or a fast local listener via the tunnel so QUIC/sing-box handshake is still exercised.
		targets = append([]string{"223.5.5.5:53", "1.1.1.1:80"}, net.JoinHostPort("127.0.0.1", fmt.Sprintf("%d", s.Node.ListenPort)))
	}
	var lastErr error
	for _, target := range targets {
		pCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
		start := time.Now()
		conn, err := s.DialTCP(pCtx, target)
		cancel()
		if err == nil {
			_ = conn.Close()
			ms := time.Since(start).Milliseconds()
			if ms < 1 {
				ms = 1
			}
			return ms, nil
		}
		lastErr = err
	}
	return 0, lastErr
}

// ProbeTCPPort verifies TCP reachability of host:port and measures RTT in milliseconds.
func ProbeTCPPort(ctx context.Context, host string, port int) (int64, error) {
	if host == "" || port <= 0 {
		return 0, fmt.Errorf("invalid probe target %s:%d", host, port)
	}
	addr := net.JoinHostPort(host, fmt.Sprintf("%d", port))
	start := time.Now()
	d := net.Dialer{Timeout: 3 * time.Second}
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return 0, err
	}
	_ = conn.Close()
	ms := time.Since(start).Milliseconds()
	if ms < 1 {
		ms = 1
	}
	return ms, nil
}

// ProbeTCPPort verifies reachability of the cloud node's sing-box listener port and measures RTT.
func (s *OutboundSlot) ProbeTCPPort(ctx context.Context) (int64, error) {
	host := s.Node.DialHost
	if host == "" {
		host = s.Node.PublicIP
	}
	return ProbeTCPPort(ctx, host, s.Node.ListenPort)
}

func (s *OutboundSlot) Close() {
	if s.Box != nil {
		_ = s.Box.Close()
	}
}

// OutboundPool manages N live sing-box Outbounds in memory with zero-downtime hot-swap and draining.
type OutboundPool struct {
	mu        sync.RWMutex
	slots     map[string]*OutboundSlot
	cfg       model.PoolConfig
	bindIface string
}

func NewOutboundPool(cfg model.PoolConfig) *OutboundPool {
	return &OutboundPool{
		slots: make(map[string]*OutboundSlot),
		cfg:   cfg,
	}
}

// SetBindInterface pins newly created cloud outbound sockets to a physical NIC
// so traffic to domestic cloud nodes bypasses Clash TUN.
func (p *OutboundPool) SetBindInterface(iface string) {
	p.mu.Lock()
	p.bindIface = iface
	p.mu.Unlock()
}

func (p *OutboundPool) UpdateConfig(cfg model.PoolConfig) {
	p.mu.Lock()
	p.cfg = cfg
	for _, s := range p.slots {
		s.Limiter.UpdateLimits(cfg.MaxActiveConnPerNode, cfg.MaxDialPerSecPerNode, cfg.MaxUDPPPSPerNode)
		s.maxActive.Store(int64(maxInt(cfg.MaxActiveConnPerNode, 1)))
	}
	p.mu.Unlock()
}

func (p *OutboundPool) AddOrReplace(node model.Node) error {
	p.mu.RLock()
	cfg := p.cfg
	bindIface := p.bindIface
	p.mu.RUnlock()

	// Never bind loopback local-sim connections to a physical NIC (en0 cannot reach 127.0.0.1)
	if node.Provider == model.ProviderLocalSim || node.DialHost == "127.0.0.1" {
		bindIface = ""
	}
	slot, err := buildSingBoxSlot(node, cfg, bindIface)
	if err != nil {
		return err
	}

	p.mu.Lock()
	old := p.slots[node.ID]
	if old != nil {
		// Preserve historical counters across EIP hot swap
		slot.TotalConns.Store(old.TotalConns.Load())
		slot.BytesTx.Store(old.BytesTx.Load())
		slot.BytesRx.Store(old.BytesRx.Load())
		slot.UDPPackets.Store(old.UDPPackets.Load())
		slot.ErrorsCount.Store(old.ErrorsCount.Load())
		old.draining.Store(true)
	}
	p.slots[node.ID] = slot
	p.mu.Unlock()

	if old != nil {
		go drainAndCloseSlot(old, 5*time.Second)
	}
	return nil
}

func (p *OutboundPool) DrainAndRemove(nodeID string, drainTimeout time.Duration) {
	p.mu.Lock()
	slot, ok := p.slots[nodeID]
	if ok {
		slot.draining.Store(true)
		delete(p.slots, nodeID)
	}
	p.mu.Unlock()

	if ok {
		drainAndCloseSlot(slot, drainTimeout)
	}
}

func (p *OutboundPool) Get(nodeID string) *OutboundSlot {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.slots[nodeID]
}

func (p *OutboundPool) UpdatePriority(nodeID string, priority int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if s, ok := p.slots[nodeID]; ok {
		s.Node.Priority = priority
	}
}

func (p *OutboundPool) MarkReady(nodeID string) {
	p.mu.Lock()
	if s, ok := p.slots[nodeID]; ok {
		s.Node.Status = model.StatusActive
		s.ready.Store(true)
	}
	p.mu.Unlock()
}

func (p *OutboundPool) ActiveSlots() []*OutboundSlot {
	p.mu.RLock()
	defer p.mu.RUnlock()
	out := make([]*OutboundSlot, 0, len(p.slots))
	for _, s := range p.slots {
		if s.ready.Load() && !s.draining.Load() {
			out = append(out, s)
		}
	}
	return out
}

func (p *OutboundPool) CloseAll() {
	p.mu.Lock()
	all := make([]*OutboundSlot, 0, len(p.slots))
	for id, s := range p.slots {
		all = append(all, s)
		delete(p.slots, id)
	}
	p.mu.Unlock()
	for _, s := range all {
		s.Close()
	}
}

func drainAndCloseSlot(slot *OutboundSlot, timeout time.Duration) {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if slot.Limiter.ActiveConns() <= 0 {
			break
		}
		time.Sleep(150 * time.Millisecond)
	}
	slot.Close()
}

func buildSingBoxSlot(node model.Node, cfg model.PoolConfig, bindIface string) (*OutboundSlot, error) {
	dialHost := node.DialHost
	if dialHost == "" {
		dialHost = node.PublicIP
	}
	if dialHost == "" || node.ListenPort <= 0 {
		return nil, fmt.Errorf("invalid node dial target %s:%d", dialHost, node.ListenPort)
	}

	tag := "node-" + node.ID
	serverOpts := option.ServerOptions{
		Server:     dialHost,
		ServerPort: uint16(node.ListenPort),
	}
	dialerOpts := option.DialerOptions{
		BindInterface:  bindIface,
		ConnectTimeout: option.Duration(time.Duration(maxInt(cfg.DialTimeoutSec, 3)) * time.Second),
	}

	var muxOpts *option.OutboundMultiplexOptions
	if cfg.MultiplexEnabled {
		muxOpts = &option.OutboundMultiplexOptions{
			Enabled:        true,
			Protocol:       "smux",
			MaxConnections: maxInt(cfg.MultiplexMaxConns, 2),
			MinStreams:     maxInt(cfg.MultiplexMinStreams, 2),
			Padding:        true,
		}
	}

	var uotOpts *option.UDPOverTCPOptions
	// In sing-box, sing-mux natively multiplexes UDP over TCP; UoT is used when Multiplex is off.
	if !cfg.MultiplexEnabled && cfg.UoTEnabled {
		uotOpts = &option.UDPOverTCPOptions{
			Enabled: true,
			Version: 2,
		}
	}

	tlsOpts := &option.OutboundTLSOptions{
		Enabled:    true,
		ServerName: "phantomrelay.local",
		Insecure:   true,
	}

	var outOpt option.Outbound
	switch node.Protocol {
	case model.ProtocolSS2022:
		outOpt = option.Outbound{
			Type: C.TypeShadowsocks,
			Tag:  tag,
			ShadowsocksOptions: option.ShadowsocksOutboundOptions{
				DialerOptions: dialerOpts,
				ServerOptions: serverOpts,
				Method:        "2022-blake3-aes-128-gcm",
				Password:      node.Credential,
				Multiplex:     muxOpts,
				UDPOverTCP:    uotOpts,
			},
		}
	case model.ProtocolVLESSTLS:
		outOpt = option.Outbound{
			Type: C.TypeVLESS,
			Tag:  tag,
			VLESSOptions: option.VLESSOutboundOptions{
				DialerOptions:               dialerOpts,
				ServerOptions:               serverOpts,
				UUID:                        node.Credential,
				OutboundTLSOptionsContainer: option.OutboundTLSOptionsContainer{TLS: tlsOpts},
				Multiplex:                   muxOpts,
			},
		}
	case model.ProtocolTrojanTLS:
		outOpt = option.Outbound{
			Type: C.TypeTrojan,
			Tag:  tag,
			TrojanOptions: option.TrojanOutboundOptions{
				DialerOptions:               dialerOpts,
				ServerOptions:               serverOpts,
				Password:                    node.Credential,
				OutboundTLSOptionsContainer: option.OutboundTLSOptionsContainer{TLS: tlsOpts},
				Multiplex:                   muxOpts,
			},
		}
	case model.ProtocolHysteria2:
		outOpt = option.Outbound{
			Type: C.TypeHysteria2,
			Tag:  tag,
			Hysteria2Options: option.Hysteria2OutboundOptions{
				DialerOptions:               dialerOpts,
				ServerOptions:               serverOpts,
				Password:                    node.Credential,
				OutboundTLSOptionsContainer: option.OutboundTLSOptionsContainer{TLS: tlsOpts},
			},
		}
	default:
		return nil, fmt.Errorf("unsupported sing-box outbound protocol: %s", node.Protocol)
	}

	b, err := box.New(box.Options{
		Context: context.Background(),
		Options: option.Options{
			Log:       &option.LogOptions{Disabled: true},
			Outbounds: []option.Outbound{outOpt},
		},
	})
	if err != nil {
		return nil, fmt.Errorf("create sing-box instance: %w", err)
	}
	if err := b.Start(); err != nil {
		_ = b.Close()
		return nil, fmt.Errorf("start sing-box instance: %w", err)
	}
	ob, found := b.Router().Outbound(tag)
	if !found {
		_ = b.Close()
		return nil, fmt.Errorf("sing-box outbound tag %s not found", tag)
	}

	lim := NewNodeLimiter(cfg.MaxActiveConnPerNode, cfg.MaxDialPerSecPerNode, cfg.MaxUDPPPSPerNode)
	slot := &OutboundSlot{
		Node:     node,
		Box:      b,
		Outbound: ob,
		Limiter:  lim,
		Window:   NewErrorWindow(),
	}
	slot.ready.Store(node.Status == "" || node.Status == model.StatusActive)
	slot.maxActive.Store(int64(maxInt(cfg.MaxActiveConnPerNode, 1)))
	return slot, nil
}
