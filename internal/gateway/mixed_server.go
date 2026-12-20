package gateway

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	M "github.com/sagernet/sing/common/metadata"

	"phantomrelay/internal/model"
)

type connRing struct {
	mu      sync.RWMutex
	records []model.ConnectionRecord
	maxSize int
}

func newConnRing(maxSize int) *connRing {
	return &connRing{records: make([]model.ConnectionRecord, 0, maxSize), maxSize: maxSize}
}

func (r *connRing) Add(rec model.ConnectionRecord) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.records) >= r.maxSize {
		copy(r.records, r.records[1:])
		r.records[len(r.records)-1] = rec
	} else {
		r.records = append(r.records, rec)
	}
}

func (r *connRing) Update(id string, fn func(*model.ConnectionRecord)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for i := len(r.records) - 1; i >= 0; i-- {
		if r.records[i].ID == id {
			fn(&r.records[i])
			return
		}
	}
}

func (r *connRing) Clear() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.records = r.records[:0]
}

func (r *connRing) Snapshot(limit int) []model.ConnectionRecord {
	r.mu.RLock()
	defer r.mu.RUnlock()
	n := len(r.records)
	if limit <= 0 || limit > n {
		limit = n
	}
	out := make([]model.ConnectionRecord, 0, limit)
	for i := n - 1; i >= n-limit; i-- {
		out = append(out, r.records[i])
	}
	return out
}

// MixedGateway serves HTTP Proxy, HTTPS CONNECT, SOCKS5 TCP CONNECT, and
// SOCKS5 UDP ASSOCIATE on a single local address (e.g. 127.0.0.1:1080),
// dispatching traffic across the live sing-box OutboundPool.
type MixedGateway struct {
	pool       *OutboundPool
	scheduler  *Scheduler
	ring       *connRing

	cfgMu      sync.RWMutex
	cfg        model.PoolConfig

	listenerMu sync.Mutex
	listener   net.Listener
	listenAddr string
	stopCh     chan struct{}

	totalRequests    atomic.Int64
	totalUDPSessions atomic.Int64
	totalBytesTx     atomic.Int64
	totalBytesRx     atomic.Int64

	rpsMu         sync.Mutex
	lastReqCount  int64
	lastRPSTime   time.Time
	currentRPS    float64
}

func NewMixedGateway(pool *OutboundPool, cfg model.PoolConfig) *MixedGateway {
	return &MixedGateway{
		pool:        pool,
		scheduler:   NewScheduler(),
		ring:        newConnRing(500),
		cfg:         cfg,
		lastRPSTime: time.Now(),
	}
}

func (g *MixedGateway) ClearConnections() {
	g.ring.Clear()
}

func (g *MixedGateway) UpdateConfig(cfg model.PoolConfig) {
	g.cfgMu.Lock()
	g.cfg = cfg
	g.cfgMu.Unlock()
	g.pool.UpdateConfig(cfg)
}

func (g *MixedGateway) getConfig() model.PoolConfig {
	g.cfgMu.RLock()
	defer g.cfgMu.RUnlock()
	return g.cfg
}

func (g *MixedGateway) Start(addr string) error {
	g.listenerMu.Lock()
	defer g.listenerMu.Unlock()

	if addr == "" {
		addr = "127.0.0.1:1080"
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("gateway listen %s: %w", addr, err)
	}
	g.listener = ln
	g.listenAddr = ln.Addr().String()
	g.stopCh = make(chan struct{})

	go g.acceptLoop(ln, g.stopCh)
	return nil
}

// Rebind hot-switches the local mixed proxy listener to a new host:port without
// dropping existing proxied connections. If binding the new address fails (e.g.
// port already in use), the previous listener remains intact.
func (g *MixedGateway) Rebind(addr string) error {
	addr = strings.TrimSpace(addr)
	if addr == "" {
		addr = "127.0.0.1:1080"
	}
	g.listenerMu.Lock()
	defer g.listenerMu.Unlock()

	if g.listener != nil && g.listenAddr == addr {
		return nil
	}

	newLn, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("监听 %s 失败（端口可能已被占用）: %w", addr, err)
	}

	oldLn := g.listener
	oldStop := g.stopCh

	g.listener = newLn
	g.listenAddr = newLn.Addr().String()
	g.stopCh = make(chan struct{})
	go g.acceptLoop(newLn, g.stopCh)

	if oldStop != nil {
		select {
		case <-oldStop:
		default:
			close(oldStop)
		}
	}
	if oldLn != nil {
		_ = oldLn.Close()
	}
	return nil
}

func (g *MixedGateway) ListenAddr() string {
	g.listenerMu.Lock()
	defer g.listenerMu.Unlock()
	return g.listenAddr
}

func (g *MixedGateway) Close() error {
	g.listenerMu.Lock()
	defer g.listenerMu.Unlock()
	if g.stopCh != nil {
		select {
		case <-g.stopCh:
		default:
			close(g.stopCh)
		}
	}
	if g.listener != nil {
		return g.listener.Close()
	}
	return nil
}

func (g *MixedGateway) Metrics() (activeConns, totalReqs, totalUDP, bytesTx, bytesRx int64, rps float64, recent []model.ConnectionRecord) {
	slots := g.pool.ActiveSlots()
	for _, s := range slots {
		activeConns += s.Limiter.ActiveConns()
	}
	totalReqs = g.totalRequests.Load()
	totalUDP = g.totalUDPSessions.Load()
	bytesTx = g.totalBytesTx.Load()
	bytesRx = g.totalBytesRx.Load()

	g.rpsMu.Lock()
	now := time.Now()
	dt := now.Sub(g.lastRPSTime).Seconds()
	if dt >= 0.8 {
		delta := totalReqs - g.lastReqCount
		if delta < 0 {
			delta = 0
		}
		g.currentRPS = float64(delta) / dt
		g.lastReqCount = totalReqs
		g.lastRPSTime = now
	}
	rps = g.currentRPS
	g.rpsMu.Unlock()

	recent = g.ring.Snapshot(150)
	return
}

func (g *MixedGateway) acceptLoop(ln net.Listener, stopCh chan struct{}) {
	for {
		conn, err := ln.Accept()
		if err != nil {
			select {
			case <-stopCh:
				return
			default:
				if ne, ok := err.(net.Error); ok && ne.Temporary() {
					time.Sleep(10 * time.Millisecond)
					continue
				}
				return
			}
		}
		go g.handleClient(conn)
	}
}

func (g *MixedGateway) handleClient(conn net.Conn) {
	defer conn.Close()
	br := bufio.NewReaderSize(conn, 8192)
	first, err := br.Peek(1)
	if err != nil {
		return
	}
	if first[0] == 0x05 {
		g.handleSOCKS5(conn, br)
		return
	}
	g.handleHTTP(conn, br)
}

func (g *MixedGateway) selectAndAcquire(directive RouteDirective, targetAddr string) (*OutboundSlot, error) {
	return g.selectAndAcquireExcluding(directive, targetAddr, nil)
}

func (g *MixedGateway) selectAndAcquireExcluding(directive RouteDirective, targetAddr string, exclude map[string]struct{}) (*OutboundSlot, error) {
	candidates := g.pool.ActiveSlots()
	if len(candidates) == 0 {
		return nil, errors.New("no active proxy nodes in pool")
	}

	// Try up to len(candidates) slots if a node hits its per-node rate/concurrency ceiling
	tried := make(map[string]struct{}, len(candidates)+len(exclude))
	for id := range exclude {
		tried[id] = struct{}{}
	}
	for attempt := 0; attempt < len(candidates); attempt++ {
		avail := make([]*OutboundSlot, 0, len(candidates))
		for _, c := range candidates {
			if _, used := tried[c.Node.ID]; !used {
				avail = append(avail, c)
			}
		}
		if len(avail) == 0 {
			break
		}
		slot := g.scheduler.Select(avail, directive, targetAddr)
		if slot == nil {
			break
		}
		tried[slot.Node.ID] = struct{}{}
		if slot.Limiter.TryAcquireConn() {
			return slot, nil
		}
	}
	return nil, errors.New("all active nodes reached per-node concurrency/rate ceiling")
}

// dialTCPWithFailover selects a healthy slot, dials targetAddr (and flushes any
// lazy sing-box/sing-mux handshake so dead nodes are detected before returning),
// and if dial or handshake fails (e.g. during a node rotation boundary) retries
// once on a different active slot.
// When err == nil, caller owns slot.Limiter.ReleaseConn() and remote.Close().
// When err != nil, no limiter slot is held; the returned slot (if non-nil) is the last attempted slot for audit logging.
func (g *MixedGateway) dialTCPWithFailover(parentCtx context.Context, directive RouteDirective, targetAddr string, timeout time.Duration) (*OutboundSlot, net.Conn, error) {
	exclude := make(map[string]struct{}, 2)
	var lastSlot *OutboundSlot
	var lastErr error

	for attempt := 0; attempt < 2; attempt++ {
		slot, selErr := g.selectAndAcquireExcluding(directive, targetAddr, exclude)
		if selErr != nil {
			if attempt == 0 {
				return nil, nil, selErr
			}
			// No alternative node available for retry; return the first dial error.
			return lastSlot, nil, lastErr
		}
		slot.TotalConns.Add(1)

		dialCtx, cancel := context.WithTimeout(parentCtx, timeout)
		remote, dialErr := slot.DialTCP(dialCtx, targetAddr)
		cancel()
		if dialErr == nil {
			// Flush sing-box/sing-mux early-data StreamRequest immediately so:
			// 1. Dead/rotating nodes fail here and trigger failover instead of failing on first client Write;
			// 2. Server-first banner protocols (SSH/SMTP/MySQL) and TCP port scanners never stall.
			if hs, ok := remote.(interface{ NeedHandshake() bool }); ok && hs.NeedHandshake() {
				_ = remote.SetWriteDeadline(time.Now().Add(timeout))
				_, dialErr = remote.Write(nil)
				_ = remote.SetWriteDeadline(time.Time{})
				if dialErr != nil {
					_ = remote.Close()
					remote = nil
				}
			}
		}
		if dialErr == nil {
			slot.RecordSuccess()
			return slot, remote, nil
		}

		slot.RecordFailure()
		slot.Limiter.ReleaseConn()
		exclude[slot.Node.ID] = struct{}{}
		lastSlot = slot
		lastErr = dialErr

		// Do not retry if the parent context itself was cancelled.
		if parentCtx.Err() != nil {
			break
		}
	}
	return lastSlot, nil, lastErr
}

// listenUDPWithFailover selects a healthy slot, opens a UDP PacketConn, and if
// it fails (e.g. during a node rotation boundary) retries once on a different active slot.
// When err == nil, caller owns slot.Limiter.ReleaseConn() and pconn.Close().
func (g *MixedGateway) listenUDPWithFailover(parentCtx context.Context, directive RouteDirective, targetAddr string, timeout time.Duration) (*OutboundSlot, net.PacketConn, error) {
	exclude := make(map[string]struct{}, 2)
	var lastSlot *OutboundSlot
	var lastErr error

	for attempt := 0; attempt < 2; attempt++ {
		slot, selErr := g.selectAndAcquireExcluding(directive, targetAddr, exclude)
		if selErr != nil {
			if attempt == 0 {
				return nil, nil, selErr
			}
			return lastSlot, nil, lastErr
		}

		dialCtx, cancel := context.WithTimeout(parentCtx, timeout)
		pconn, listenErr := slot.ListenUDP(dialCtx, targetAddr)
		cancel()
		if listenErr == nil {
			slot.RecordSuccess()
			return slot, pconn, nil
		}

		slot.RecordFailure()
		slot.Limiter.ReleaseConn()
		exclude[slot.Node.ID] = struct{}{}
		lastSlot = slot
		lastErr = listenErr

		if parentCtx.Err() != nil {
			break
		}
	}
	return lastSlot, nil, lastErr
}

// =========================================================================
// SOCKS5 (RFC 1928) — CONNECT (TCP) + UDP ASSOCIATE (UDP)
// =========================================================================

func (g *MixedGateway) handleSOCKS5(conn net.Conn, br *bufio.Reader) {
	cfg := g.getConfig()

	// 1. Greeting: VER(1) | NMETHODS(1) | METHODS(N)
	hdr := make([]byte, 2)
	if _, err := io.ReadFull(br, hdr); err != nil || hdr[0] != 0x05 {
		return
	}
	methods := make([]byte, hdr[1])
	if _, err := io.ReadFull(br, methods); err != nil {
		return
	}

	hasUserPass := false
	hasNoAuth := false
	for _, m := range methods {
		if m == 0x02 {
			hasUserPass = true
		}
		if m == 0x00 {
			hasNoAuth = true
		}
	}

	var username string
	if hasUserPass {
		// Prefer username/password auth when offered by client so routing directives work seamlessly
		_, _ = conn.Write([]byte{0x05, 0x02})
		authHdr := make([]byte, 2)
		if _, err := io.ReadFull(br, authHdr); err != nil || authHdr[0] != 0x01 {
			return
		}
		uBuf := make([]byte, authHdr[1])
		if _, err := io.ReadFull(br, uBuf); err != nil {
			return
		}
		pLen := make([]byte, 1)
		if _, err := io.ReadFull(br, pLen); err != nil {
			return
		}
		pBuf := make([]byte, pLen[0])
		if _, err := io.ReadFull(br, pBuf); err != nil {
			return
		}
		username = string(uBuf)
		password := string(pBuf)
		if cfg.GatewayAuthEnabled && password != cfg.GatewayToken {
			_, _ = conn.Write([]byte{0x01, 0x01})
			return
		}
		_, _ = conn.Write([]byte{0x01, 0x00})
	} else if !cfg.GatewayAuthEnabled && hasNoAuth {
		_, _ = conn.Write([]byte{0x05, 0x00})
	} else {
		_, _ = conn.Write([]byte{0x05, 0xFF})
		return
	}

	// 2. Request: VER(1) | CMD(1) | RSV(1) | ATYP(1) | DST.ADDR | DST.PORT(2)
	reqHdr := make([]byte, 4)
	if _, err := io.ReadFull(br, reqHdr); err != nil || reqHdr[0] != 0x05 {
		return
	}
	cmd := reqHdr[1]
	dstAddr, err := readSocks5Addr(br, reqHdr[3])
	if err != nil {
		writeSocks5Reply(conn, 0x08, net.IPv4zero, 0)
		return
	}

	directive := ParseRouteDirective(username, cfg.DefaultRoutingMode)

	switch cmd {
	case 0x01: // CONNECT (TCP)
		g.handleSOCKS5Connect(conn, br, dstAddr, directive, username)
	case 0x03: // UDP ASSOCIATE
		g.handleSOCKS5UDPAssociate(conn, directive, username)
	default:
		writeSocks5Reply(conn, 0x07, net.IPv4zero, 0)
	}
}

func (g *MixedGateway) handleSOCKS5Connect(conn net.Conn, br *bufio.Reader, targetAddr string, directive RouteDirective, routeUser string) {
	cfg := g.getConfig()
	start := time.Now()
	recID := uuid.NewString()[:8]
	g.totalRequests.Add(1)

	timeout := time.Duration(maxInt(cfg.DialTimeoutSec, 2)) * time.Second
	slot, remote, err := g.dialTCPWithFailover(context.Background(), directive, targetAddr, timeout)
	if err != nil {
		if slot == nil {
			writeSocks5Reply(conn, 0x01, net.IPv4zero, 0)
			g.ring.Add(model.ConnectionRecord{
				ID:           recID,
				Timestamp:    start,
				Inbound:      "socks5-tcp",
				ProtocolHint: "tcp",
				RouteMode:    string(directive.Mode),
				RouteUser:    routeUser,
				ClientAddr:   conn.RemoteAddr().String(),
				TargetAddr:   targetAddr,
				DurationMs:   time.Since(start).Milliseconds(),
				Status:       "blocked",
				Error:        err.Error(),
			})
		} else {
			writeSocks5Reply(conn, 0x05, net.IPv4zero, 0)
			g.ring.Add(model.ConnectionRecord{
				ID:           recID,
				Timestamp:    start,
				Inbound:      "socks5-tcp",
				ProtocolHint: "tcp",
				RouteMode:    string(directive.Mode),
				RouteUser:    routeUser,
				ClientAddr:   conn.RemoteAddr().String(),
				TargetAddr:   targetAddr,
				NodeID:       slot.Node.ID,
				NodeName:     slot.Node.Name,
				ExitIP:       slot.Node.PublicIP,
				DurationMs:   time.Since(start).Milliseconds(),
				Status:       "error",
				Error:        err.Error(),
			})
		}
		return
	}
	defer slot.Limiter.ReleaseConn()
	defer remote.Close()

	// Flush sing-box/sing-mux early-data StreamRequest immediately so server-first
	// banner protocols (SSH/SMTP/MySQL) and TCP port scanners never stall waiting
	// for the client to write the first byte.
	if hs, ok := remote.(interface{ NeedHandshake() bool }); ok && hs.NeedHandshake() {
		_, _ = remote.Write(nil)
	}

	// Emit live connection audit record immediately upon connection establishment
	g.ring.Add(model.ConnectionRecord{
		ID:           recID,
		Timestamp:    start,
		Inbound:      "socks5-tcp",
		ProtocolHint: "tcp",
		RouteMode:    string(directive.Mode),
		RouteUser:    routeUser,
		ClientAddr:   conn.RemoteAddr().String(),
		TargetAddr:   targetAddr,
		NodeID:       slot.Node.ID,
		NodeName:     slot.Node.Name,
		ExitIP:       slot.Node.PublicIP,
		Status:       "active",
	})

	writeSocks5Reply(conn, 0x00, net.IPv4(127, 0, 0, 1), 0)

	sniffer := newSniffingReader(br, func(sr SniffResult) {
		g.ring.Update(recID, func(rec *model.ConnectionRecord) {
			if sr.Protocol != "" {
				rec.ProtocolHint = sr.Protocol
			}
			if sr.SNI != "" {
				rec.SNI = sr.SNI
			}
			if sr.HTTPMethod != "" {
				rec.HTTPMethod = sr.HTTPMethod
			}
			if sr.HTTPPath != "" {
				rec.HTTPURL = sr.HTTPPath
			}
			if sr.UserAgent != "" {
				rec.UserAgent = sr.UserAgent
			}
		})
	})

	tx, rx := relayBidirectional(sniffer, conn, remote)
	slot.BytesTx.Add(tx)
	slot.BytesRx.Add(rx)
	g.totalBytesTx.Add(tx)
	g.totalBytesRx.Add(rx)

	g.ring.Update(recID, func(rec *model.ConnectionRecord) {
		rec.DurationMs = time.Since(start).Milliseconds()
		rec.BytesTx = tx
		rec.BytesRx = rx
		rec.Status = "ok"
	})
}

func (g *MixedGateway) handleSOCKS5UDPAssociate(tcpConn net.Conn, directive RouteDirective, routeUser string) {
	cfg := g.getConfig()
	g.totalUDPSessions.Add(1)

	// Bind local UDP relay socket on same IP interface as TCP listener
	localHost, _, _ := net.SplitHostPort(tcpConn.LocalAddr().String())
	if localHost == "" || localHost == "::" || localHost == "0.0.0.0" {
		localHost = "127.0.0.1"
	}
	udpAddr, err := net.ResolveUDPAddr("udp", net.JoinHostPort(localHost, "0"))
	if err != nil {
		writeSocks5Reply(tcpConn, 0x01, net.IPv4zero, 0)
		return
	}
	udpConn, err := net.ListenUDP("udp", udpAddr)
	if err != nil {
		writeSocks5Reply(tcpConn, 0x01, net.IPv4zero, 0)
		return
	}
	defer udpConn.Close()

	boundAddr := udpConn.LocalAddr().(*net.UDPAddr)
	writeSocks5Reply(tcpConn, 0x00, boundAddr.IP, uint16(boundAddr.Port))

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// RFC 1928: UDP association terminates when TCP control connection closes.
	go func() {
		buf := make([]byte, 64)
		for {
			if _, err := tcpConn.Read(buf); err != nil {
				cancel()
				_ = udpConn.Close()
				return
			}
		}
	}()

	type udpPeerSession struct {
		recID       string
		started     time.Time
		slot        *OutboundSlot
		pconn       net.PacketConn
		lastUse     atomic.Int64
		releaseOnce sync.Once
	}
	closeSession := func(s *udpPeerSession) {
		s.releaseOnce.Do(func() {
			_ = s.pconn.Close()
			s.slot.Limiter.ReleaseConn()
			g.ring.Update(s.recID, func(rec *model.ConnectionRecord) {
				rec.DurationMs = time.Since(s.started).Milliseconds()
				if rec.Status == "active" {
					rec.Status = "ok"
				}
			})
		})
	}

	var sessMu sync.Mutex
	sessions := make(map[string]*udpPeerSession)
	defer func() {
		sessMu.Lock()
		for k, s := range sessions {
			closeSession(s)
			delete(sessions, k)
		}
		sessMu.Unlock()
	}()

	idleSec := int64(maxInt(cfg.UDPTimeoutSec, 15))
	go func() {
		ticker := time.NewTicker(5 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				now := time.Now().Unix()
				sessMu.Lock()
				for k, s := range sessions {
					if now-s.lastUse.Load() > idleSec {
						closeSession(s)
						delete(sessions, k)
					}
				}
				sessMu.Unlock()
			}
		}
	}()

	// Default UDP routing uses Dst-IP-Hash when mode is RR so multi-packet UDP queries remain stateful
	if directive.Mode == model.RouteRoundRobin {
		directive.Mode = model.RouteDstIPHash
	}

	buf := make([]byte, 65535)
	for {
		n, clientUDPAddr, err := udpConn.ReadFromUDP(buf)
		if err != nil {
			return
		}
		if n < 10 {
			continue
		}
		// SOCKS5 UDP Request Header: RSV(2) | FRAG(1) | ATYP(1) | DST.ADDR | DST.PORT | DATA
		if buf[2] != 0x00 {
			continue // Drop fragmented UDP per RFC 1928
		}
		dstAddr, payload, err := parseSocks5UDPPacket(buf[:n])
		if err != nil {
			continue
		}

		dstHost, _, _ := net.SplitHostPort(dstAddr)
		evictSession := func(host string, target *udpPeerSession) {
			sessMu.Lock()
			if cur, exists := sessions[host]; exists && cur == target {
				delete(sessions, host)
			}
			sessMu.Unlock()
			closeSession(target)
		}
		openSession := func() *udpPeerSession {
			timeout := time.Duration(maxInt(cfg.DialTimeoutSec, 3)) * time.Second
			slot, pconn, lErr := g.listenUDPWithFailover(ctx, directive, dstAddr, timeout)
			if lErr != nil || slot == nil {
				return nil
			}
			recID := uuid.NewString()[:8]
			now := time.Now()
			protoHint := "udp"
			if _, portStr, err := net.SplitHostPort(dstAddr); err == nil && portStr == "53" {
				protoHint = "dns"
			}
			ps := &udpPeerSession{recID: recID, started: now, slot: slot, pconn: pconn}
			ps.lastUse.Store(now.Unix())
			sessMu.Lock()
			sessions[dstHost] = ps
			sessMu.Unlock()

			g.totalRequests.Add(1)
			slot.TotalConns.Add(1)
			g.ring.Add(model.ConnectionRecord{
				ID:           recID,
				Timestamp:    now,
				Inbound:      "socks5-udp",
				ProtocolHint: protoHint,
				RouteMode:    string(directive.Mode),
				RouteUser:    routeUser,
				ClientAddr:   clientUDPAddr.String(),
				TargetAddr:   dstAddr,
				NodeID:       slot.Node.ID,
				NodeName:     slot.Node.Name,
				ExitIP:       slot.Node.PublicIP,
				Status:       "active",
			})

			// Start reverse reader from sing-box PacketConn back to clientUDPAddr
			go func(ps *udpPeerSession, host string, cAddr *net.UDPAddr) {
				defer evictSession(host, ps)
				rbuf := make([]byte, 65535)
				for {
					rn, rAddr, rErr := ps.pconn.ReadFrom(rbuf)
					if rErr != nil {
						return
					}
					ps.lastUse.Store(time.Now().Unix())
					ps.slot.BytesRx.Add(int64(rn))
					ps.slot.UDPPackets.Add(1)
					g.totalBytesRx.Add(int64(rn))
					g.ring.Update(ps.recID, func(rec *model.ConnectionRecord) {
						rec.BytesRx += int64(rn)
						rec.DurationMs = time.Since(ps.started).Milliseconds()
					})

					pkt := buildSocks5UDPPacket(rAddr.String(), rbuf[:rn])
					_, _ = udpConn.WriteToUDP(pkt, cAddr)
				}
			}(ps, dstHost, clientUDPAddr)
			return ps
		}

		sessMu.Lock()
		sess, ok := sessions[dstHost]
		sessMu.Unlock()

		if !ok {
			sess = openSession()
			if sess == nil {
				continue
			}
		}

		if !sess.slot.Limiter.AllowUDPPacket() {
			continue
		}
		sess.lastUse.Store(time.Now().Unix())
		destSocks := M.ParseSocksaddr(dstAddr)
		if _, wErr := sess.pconn.WriteTo(payload, destSocks); wErr != nil {
			sess.slot.RecordFailure()
			// Evict stale session (e.g. bound to a rotated/drained node) and retry once on a fresh active slot
			evictSession(dstHost, sess)
			if fresh := openSession(); fresh != nil && fresh.slot.Limiter.AllowUDPPacket() {
				fresh.lastUse.Store(time.Now().Unix())
				if _, retryErr := fresh.pconn.WriteTo(payload, destSocks); retryErr != nil {
					fresh.slot.RecordFailure()
					evictSession(dstHost, fresh)
				} else {
					fresh.slot.BytesTx.Add(int64(len(payload)))
					fresh.slot.UDPPackets.Add(1)
					g.totalBytesTx.Add(int64(len(payload)))
					g.ring.Update(fresh.recID, func(rec *model.ConnectionRecord) {
						rec.BytesTx += int64(len(payload))
						rec.DurationMs = time.Since(fresh.started).Milliseconds()
					})
				}
			}
		} else {
			sess.slot.BytesTx.Add(int64(len(payload)))
			sess.slot.UDPPackets.Add(1)
			g.totalBytesTx.Add(int64(len(payload)))
			g.ring.Update(sess.recID, func(rec *model.ConnectionRecord) {
				rec.BytesTx += int64(len(payload))
				rec.DurationMs = time.Since(sess.started).Milliseconds()
			})
		}
	}
}

// =========================================================================
// HTTP & HTTPS CONNECT Proxy
// =========================================================================

func (g *MixedGateway) handleHTTP(conn net.Conn, br *bufio.Reader) {
	cfg := g.getConfig()
	req, err := http.ReadRequest(br)
	if err != nil {
		return
	}
	defer req.Body.Close()

	username, password := parseProxyAuth(req.Header.Get("Proxy-Authorization"))
	if cfg.GatewayAuthEnabled && password != cfg.GatewayToken {
		_, _ = conn.Write([]byte("HTTP/1.1 407 Proxy Authentication Required\r\nProxy-Authenticate: Basic realm=\"PhantomRelay\"\r\nContent-Length: 0\r\n\r\n"))
		return
	}
	req.Header.Del("Proxy-Authorization")
	req.Header.Del("Proxy-Connection")

	directive := ParseRouteDirective(username, cfg.DefaultRoutingMode)
	start := time.Now()
	recID := uuid.NewString()[:8]
	g.totalRequests.Add(1)

	targetAddr := req.Host
	if !strings.Contains(targetAddr, ":") {
		if req.Method == http.MethodConnect {
			targetAddr += ":443"
		} else {
			targetAddr += ":80"
		}
	}
	targetHost, _, _ := net.SplitHostPort(targetAddr)
	protoHint := "http"
	if req.Method == http.MethodConnect {
		protoHint = "tls"
	}
	reqURL := req.URL.String()
	if req.Method == http.MethodConnect {
		reqURL = ""
	}
	ua := req.Header.Get("User-Agent")

	timeout := time.Duration(maxInt(cfg.DialTimeoutSec, 3)) * time.Second
	slot, remote, err := g.dialTCPWithFailover(context.Background(), directive, targetAddr, timeout)
	if err != nil {
		if slot == nil {
			_, _ = conn.Write([]byte("HTTP/1.1 503 Service Unavailable\r\nContent-Length: 0\r\n\r\n"))
			g.ring.Add(model.ConnectionRecord{
				ID:           recID,
				Timestamp:    start,
				Inbound:      httpInboundTag(req.Method),
				ProtocolHint: protoHint,
				RouteMode:    string(directive.Mode),
				RouteUser:    username,
				ClientAddr:   conn.RemoteAddr().String(),
				TargetAddr:   targetAddr,
				SNI:          targetHost,
				HTTPMethod:   req.Method,
				HTTPURL:      reqURL,
				UserAgent:    ua,
				DurationMs:   time.Since(start).Milliseconds(),
				Status:       "blocked",
				Error:        err.Error(),
			})
		} else {
			_, _ = conn.Write([]byte("HTTP/1.1 502 Bad Gateway\r\nContent-Length: 0\r\n\r\n"))
			g.ring.Add(model.ConnectionRecord{
				ID:           recID,
				Timestamp:    start,
				Inbound:      httpInboundTag(req.Method),
				ProtocolHint: protoHint,
				RouteMode:    string(directive.Mode),
				RouteUser:    username,
				ClientAddr:   conn.RemoteAddr().String(),
				TargetAddr:   targetAddr,
				SNI:          targetHost,
				HTTPMethod:   req.Method,
				HTTPURL:      reqURL,
				UserAgent:    ua,
				NodeID:       slot.Node.ID,
				NodeName:     slot.Node.Name,
				ExitIP:       slot.Node.PublicIP,
				DurationMs:   time.Since(start).Milliseconds(),
				Status:       "error",
				Error:        err.Error(),
			})
		}
		return
	}
	defer slot.Limiter.ReleaseConn()
	defer remote.Close()

	// Emit live record immediately upon connect
	g.ring.Add(model.ConnectionRecord{
		ID:           recID,
		Timestamp:    start,
		Inbound:      httpInboundTag(req.Method),
		ProtocolHint: protoHint,
		RouteMode:    string(directive.Mode),
		RouteUser:    username,
		ClientAddr:   conn.RemoteAddr().String(),
		TargetAddr:   targetAddr,
		SNI:          targetHost,
		HTTPMethod:   req.Method,
		HTTPURL:      reqURL,
		UserAgent:    ua,
		NodeID:       slot.Node.ID,
		NodeName:     slot.Node.Name,
		ExitIP:       slot.Node.PublicIP,
		Status:       "active",
	})

	var tx, rx int64
	var httpStatus int
	if req.Method == http.MethodConnect {
		_, _ = conn.Write([]byte("HTTP/1.1 200 Connection Established\r\n\r\n"))
		sniffer := newSniffingReader(br, func(sr SniffResult) {
			g.ring.Update(recID, func(rec *model.ConnectionRecord) {
				if sr.Protocol != "" {
					rec.ProtocolHint = sr.Protocol
				}
				if sr.SNI != "" {
					rec.SNI = sr.SNI
				}
			})
		})
		tx, rx = relayBidirectional(sniffer, conn, remote)
	} else {
		// Forward plain HTTP request over the sing-box tunnel
		if req.URL.Scheme != "" {
			req.RequestURI = ""
		}
		cw := &countingWriter{w: remote}
		if wErr := req.Write(cw); wErr != nil {
			slot.RecordFailure()
			g.ring.Update(recID, func(rec *model.ConnectionRecord) {
				rec.DurationMs = time.Since(start).Milliseconds()
				rec.Status = "error"
				rec.Error = wErr.Error()
			})
			return
		}
		tx = cw.n
		respReader := bufio.NewReader(remote)
		resp, rErr := http.ReadResponse(respReader, req)
		if rErr != nil {
			slot.RecordFailure()
			g.ring.Update(recID, func(rec *model.ConnectionRecord) {
				rec.DurationMs = time.Since(start).Milliseconds()
				rec.BytesTx = tx
				rec.Status = "error"
				rec.Error = rErr.Error()
			})
			return
		}
		defer resp.Body.Close()
		httpStatus = resp.StatusCode
		rcw := &countingWriter{w: conn}
		_ = resp.Write(rcw)
		rx = rcw.n
	}

	slot.BytesTx.Add(tx)
	slot.BytesRx.Add(rx)
	g.totalBytesTx.Add(tx)
	g.totalBytesRx.Add(rx)

	g.ring.Update(recID, func(rec *model.ConnectionRecord) {
		rec.DurationMs = time.Since(start).Milliseconds()
		rec.BytesTx = tx
		rec.BytesRx = rx
		rec.HTTPStatus = httpStatus
		rec.Status = "ok"
	})
}

func httpInboundTag(method string) string {
	if method == http.MethodConnect {
		return "https-connect"
	}
	return "http"
}

func parseProxyAuth(header string) (string, string) {
	if !strings.HasPrefix(header, "Basic ") {
		return "", ""
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(header, "Basic "))
	if err != nil {
		return "", ""
	}
	parts := strings.SplitN(string(raw), ":", 2)
	if len(parts) == 1 {
		return parts[0], ""
	}
	return parts[0], parts[1]
}

type onlyWriter struct {
	w io.Writer
}

func (o onlyWriter) Write(p []byte) (int, error) {
	return o.w.Write(p)
}

func relayBidirectional(clientReader io.Reader, clientConn, remoteConn net.Conn) (tx, rx int64) {
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		// Wrap remoteConn to hide io.ReaderFrom so sing-mux early-data ReadFrom
		// does not block server-first banner protocols (SSH, SMTP, MySQL, etc.).
		n, _ := io.Copy(onlyWriter{remoteConn}, clientReader)
		tx = n
		if cw, ok := remoteConn.(interface{ CloseWrite() error }); ok {
			_ = cw.CloseWrite()
		} else {
			_ = remoteConn.SetReadDeadline(time.Now().Add(150 * time.Millisecond))
		}
	}()
	go func() {
		defer wg.Done()
		n, _ := io.Copy(onlyWriter{clientConn}, remoteConn)
		rx = n
		if cw, ok := clientConn.(interface{ CloseWrite() error }); ok {
			_ = cw.CloseWrite()
		} else {
			_ = clientConn.SetReadDeadline(time.Now().Add(150 * time.Millisecond))
		}
	}()
	wg.Wait()
	return tx, rx
}

type countingWriter struct {
	w io.Writer
	n int64
}

func (c *countingWriter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.n += int64(n)
	return n, err
}

func readSocks5Addr(r io.Reader, atyp byte) (string, error) {
	var host string
	switch atyp {
	case 0x01: // IPv4
		buf := make([]byte, 4)
		if _, err := io.ReadFull(r, buf); err != nil {
			return "", err
		}
		host = net.IP(buf).String()
	case 0x03: // Domain
		lenBuf := make([]byte, 1)
		if _, err := io.ReadFull(r, lenBuf); err != nil {
			return "", err
		}
		dom := make([]byte, lenBuf[0])
		if _, err := io.ReadFull(r, dom); err != nil {
			return "", err
		}
		host = string(dom)
	case 0x04: // IPv6
		buf := make([]byte, 16)
		if _, err := io.ReadFull(r, buf); err != nil {
			return "", err
		}
		host = net.IP(buf).String()
	default:
		return "", fmt.Errorf("unsupported ATYP %d", atyp)
	}
	portBuf := make([]byte, 2)
	if _, err := io.ReadFull(r, portBuf); err != nil {
		return "", err
	}
	port := binary.BigEndian.Uint16(portBuf)
	return net.JoinHostPort(host, strconv.Itoa(int(port))), nil
}

func writeSocks5Reply(w io.Writer, rep byte, ip net.IP, port uint16) {
	ip4 := ip.To4()
	if ip4 == nil {
		ip4 = net.IPv4zero.To4()
	}
	reply := []byte{
		0x05, rep, 0x00, 0x01,
		ip4[0], ip4[1], ip4[2], ip4[3],
		byte(port >> 8), byte(port & 0xff),
	}
	_, _ = w.Write(reply)
}

func parseSocks5UDPPacket(pkt []byte) (string, []byte, error) {
	if len(pkt) < 7 {
		return "", nil, errors.New("short socks5 udp packet")
	}
	atyp := pkt[3]
	pos := 4
	var host string
	switch atyp {
	case 0x01:
		if len(pkt) < pos+4+2 {
			return "", nil, errors.New("short ipv4 udp packet")
		}
		host = net.IP(pkt[pos : pos+4]).String()
		pos += 4
	case 0x03:
		dlen := int(pkt[pos])
		pos++
		if len(pkt) < pos+dlen+2 {
			return "", nil, errors.New("short domain udp packet")
		}
		host = string(pkt[pos : pos+dlen])
		pos += dlen
	case 0x04:
		if len(pkt) < pos+16+2 {
			return "", nil, errors.New("short ipv6 udp packet")
		}
		host = net.IP(pkt[pos : pos+16]).String()
		pos += 16
	default:
		return "", nil, errors.New("unsupported udp atyp")
	}
	port := binary.BigEndian.Uint16(pkt[pos : pos+2])
	pos += 2
	return net.JoinHostPort(host, strconv.Itoa(int(port))), pkt[pos:], nil
}

func buildSocks5UDPPacket(addr string, payload []byte) []byte {
	host, portStr, _ := net.SplitHostPort(addr)
	port, _ := strconv.Atoi(portStr)
	ip := net.ParseIP(host)
	var header []byte
	if ip4 := ip.To4(); ip4 != nil {
		header = make([]byte, 0, 10+len(payload))
		header = append(header, 0x00, 0x00, 0x00, 0x01)
		header = append(header, ip4...)
	} else if ip16 := ip.To16(); ip16 != nil {
		header = make([]byte, 0, 22+len(payload))
		header = append(header, 0x00, 0x00, 0x00, 0x04)
		header = append(header, ip16...)
	} else {
		header = make([]byte, 0, 7+len(host)+len(payload))
		header = append(header, 0x00, 0x00, 0x00, 0x03, byte(len(host)))
		header = append(header, []byte(host)...)
	}
	header = append(header, byte(port>>8), byte(port&0xff))
	header = append(header, payload...)
	return header
}
