package gateway

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"os"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	tun "github.com/sagernet/sing-tun"
	"github.com/sagernet/sing/common/buf"
	"github.com/sagernet/sing/common/control"
	"github.com/sagernet/sing/common/logger"
	M "github.com/sagernet/sing/common/metadata"
	N "github.com/sagernet/sing/common/network"

	"phantomrelay/internal/model"
)

// DefaultTUNConfig returns a Clash-safe TUN configuration:
//   - Subnet 172.31.250.1/30 (never collides with Clash 198.18.0.1 / 172.19.0.1)
//   - GlobalMode=false (routes only target IncludeCIDRs; never steals Clash /1 default routes)
//   - Always excludes 127.0.0.0/8, 198.18.0.0/15 (Clash Fake-IP), and active cloud node IPs
//   - Default RouteMode=dst-ip-hash for stateful TCP/UDP scanning
func DefaultTUNConfig() model.TUNConfig {
	mtu := uint32(9000)
	if runtime.GOOS == "windows" {
		mtu = 1500
	}
	return model.TUNConfig{
		Enabled:           false,
		GlobalMode:        false,
		Stack:             "system",
		MTU:               mtu,
		Subnet:            "172.31.250.1/30",
		IncludeCIDRs:      []string{"198.51.100.0/24", "203.0.113.0/24"},
		ExcludeCIDRs:      []string{"127.0.0.0/8", "198.18.0.0/15"},
		RouteMode:         model.RouteDstIPHash,
		BindPhysicalIface: true,
	}
}

// TUNManager manages the local virtual TUN interface (utun on macOS, tun on Linux, Wintun on Windows)
// and bridges captured L3/L4 TCP & UDP traffic into PhantomRelay's sing-box OutboundPool + Live Audit.
type TUNManager struct {
	gw   *MixedGateway
	pool *OutboundPool

	mu             sync.RWMutex
	cfg            model.TUNConfig
	running        bool
	ifaceName      string
	physicalIface  string
	lastError      string
	tunDev         tun.Tun
	stack          tun.Stack
	netMonitor     tun.NetworkUpdateMonitor
	ifaceMonitor   tun.DefaultInterfaceMonitor
	cancel         context.CancelFunc

	tcpConns    atomic.Int64
	udpSessions atomic.Int64
}

func NewTUNManager(gw *MixedGateway, pool *OutboundPool) *TUNManager {
	tm := &TUNManager{
		gw:            gw,
		pool:          pool,
		cfg:           DefaultTUNConfig(),
		physicalIface: detectPhysicalInterface(),
	}
	return tm
}

func (m *TUNManager) HasPrivilege() bool {
	if runtime.GOOS == "windows" {
		// On Windows, real Wintun open checks elevation; report true if admin token check passes.
		_, err := os.Open(`\\.\PHYSICALDRIVE0`)
		return err == nil
	}
	return os.Geteuid() == 0
}

func (m *TUNManager) UpdateConfig(cfg model.TUNConfig) error {
	if cfg.Subnet == "" {
		cfg.Subnet = "172.31.250.1/30"
	}
	if _, err := netip.ParsePrefix(cfg.Subnet); err != nil {
		return fmt.Errorf("invalid TUN subnet %q: %w", cfg.Subnet, err)
	}
	if cfg.Stack == "" {
		cfg.Stack = "system"
	}
	if cfg.MTU < 1280 || cfg.MTU > 65535 {
		cfg.MTU = 9000
	}
	if cfg.RouteMode == "" {
		cfg.RouteMode = model.RouteDstIPHash
	}

	m.mu.Lock()
	wasRunning := m.running
	m.cfg = cfg
	m.mu.Unlock()

	if cfg.BindPhysicalIface {
		m.pool.SetBindInterface(m.physicalIface)
	} else {
		m.pool.SetBindInterface("")
	}

	if wasRunning {
		if err := m.Stop(); err != nil {
			return err
		}
		return m.Start()
	}
	return nil
}

func (m *TUNManager) Status() model.TUNStatus {
	m.mu.RLock()
	cfg := m.cfg
	running := m.running
	ifName := m.ifaceName
	phys := m.physicalIface
	lastErr := m.lastError
	m.mu.RUnlock()

	excluded := m.collectAutoExcludedNodeCIDRs()
	hasPriv := m.HasPrivilege()

	return model.TUNStatus{
		Config:            cfg,
		Running:           running,
		InterfaceName:     ifName,
		PhysicalInterface: phys,
		HasPrivilege:      hasPriv,
		NeedsElevation:    !hasPriv,
		AutoExcludedNodes: excluded,
		TCPConns:          m.tcpConns.Load(),
		UDPSessions:       m.udpSessions.Load(),
		LastError:         lastErr,
	}
}

func (m *TUNManager) Start() error {
	m.mu.Lock()
	if m.running {
		m.mu.Unlock()
		return nil
	}
	cfg := m.cfg
	m.mu.Unlock()

	if !m.HasPrivilege() {
		err := fmt.Errorf("启动 TUN 虚拟网卡需要管理员权限（macOS/Linux 请提权运行，Windows 请以管理员身份启动）")
		m.mu.Lock()
		m.lastError = err.Error()
		m.mu.Unlock()
		return err
	}

	if !cfg.GlobalMode && len(cfg.IncludeCIDRs) == 0 {
		return fmt.Errorf("目标网段模式下请至少配置一个目标 CIDR（如 202.x.x.0/24）")
	}

	subnet, err := netip.ParsePrefix(cfg.Subnet)
	if err != nil {
		return fmt.Errorf("invalid subnet: %w", err)
	}

	// Build Clash-safe route addresses
	var includePrefixes []netip.Prefix
	if !cfg.GlobalMode {
		for _, raw := range cfg.IncludeCIDRs {
			p, pErr := parseCIDROrIP(raw)
			if pErr != nil {
				return fmt.Errorf("invalid include CIDR %q: %w", raw, pErr)
			}
			includePrefixes = append(includePrefixes, p)
		}
	}

	// Always exclude loopback, Clash Fake-IP (198.18.0.0/15), user excludes, and all active cloud node IPs
	excludeSet := make(map[string]struct{})
	var excludePrefixes []netip.Prefix
	addExclude := func(raw string) {
		p, pErr := parseCIDROrIP(raw)
		if pErr != nil {
			return
		}
		k := p.String()
		if _, exists := excludeSet[k]; !exists {
			excludeSet[k] = struct{}{}
			excludePrefixes = append(excludePrefixes, p)
		}
	}
	addExclude("127.0.0.0/8")
	addExclude("198.18.0.0/15") // Clash Fake-IP protection
	for _, raw := range cfg.ExcludeCIDRs {
		addExclude(raw)
	}
	for _, raw := range m.collectAutoExcludedNodeCIDRs() {
		addExclude(raw)
	}

	if cfg.BindPhysicalIface && m.physicalIface != "" {
		m.pool.SetBindInterface(m.physicalIface)
	}

	nopLog := logger.NOP()
	netMon, err := tun.NewNetworkUpdateMonitor(nopLog)
	if err != nil {
		return fmt.Errorf("init network monitor: %w", err)
	}
	if err := netMon.Start(); err != nil {
		return fmt.Errorf("start network monitor: %w", err)
	}
	ifaceMon, err := tun.NewDefaultInterfaceMonitor(netMon, nopLog, tun.DefaultInterfaceMonitorOptions{})
	if err != nil {
		_ = netMon.Close()
		return fmt.Errorf("init interface monitor: %w", err)
	}
	if err := ifaceMon.Start(); err != nil {
		_ = netMon.Close()
		return fmt.Errorf("start interface monitor: %w", err)
	}

	tunName := tun.CalculateInterfaceName("utun")
	switch runtime.GOOS {
	case "linux":
		tunName = tun.CalculateInterfaceName("phantomrelay")
	case "windows":
		tunName = "PhantomRelay"
	}

	tunOpts := tun.Options{
		Name:                     tunName,
		Inet4Address:             []netip.Prefix{subnet},
		MTU:                      cfg.MTU,
		AutoRoute:                true,
		StrictRoute:              false, // Never break local LAN or Clash coexistence
		Inet4RouteAddress:        includePrefixes,
		Inet4RouteExcludeAddress: excludePrefixes,
		InterfaceMonitor:         ifaceMon,
		Logger:                   nopLog,
	}

	dev, err := tun.New(tunOpts)
	if err != nil {
		_ = ifaceMon.Close()
		_ = netMon.Close()
		m.mu.Lock()
		m.lastError = err.Error()
		m.mu.Unlock()
		return fmt.Errorf("open TUN device %s: %w", tunName, err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	stackName := cfg.Stack
	if stackName == "gvisor" && !tun.WithGVisor {
		stackName = "system"
	}

	st, err := tun.NewStack(stackName, tun.StackOptions{
		Context:                ctx,
		Tun:                    dev,
		TunOptions:             tunOpts,
		EndpointIndependentNat: true,
		UDPTimeout:             int64(maxInt(m.gw.getConfig().UDPTimeoutSec, 20)),
		Handler:                m,
		Logger:                 nopLog,
		InterfaceFinder:        control.NewDefaultInterfaceFinder(),
	})
	if err != nil {
		cancel()
		_ = dev.Close()
		_ = ifaceMon.Close()
		_ = netMon.Close()
		m.mu.Lock()
		m.lastError = err.Error()
		m.mu.Unlock()
		return fmt.Errorf("start TUN stack (%s): %w", stackName, err)
	}
	if err := st.Start(); err != nil {
		cancel()
		_ = st.Close()
		_ = dev.Close()
		_ = ifaceMon.Close()
		_ = netMon.Close()
		m.mu.Lock()
		m.lastError = err.Error()
		m.mu.Unlock()
		return fmt.Errorf("run TUN stack: %w", err)
	}

	m.mu.Lock()
	m.running = true
	m.cfg.Enabled = true
	m.ifaceName = tunName
	m.tunDev = dev
	m.stack = st
	m.netMonitor = netMon
	m.ifaceMonitor = ifaceMon
	m.cancel = cancel
	m.lastError = ""
	m.mu.Unlock()

	return nil
}

func (m *TUNManager) Stop() error {
	m.mu.Lock()
	if !m.running {
		m.mu.Unlock()
		return nil
	}
	cancel := m.cancel
	st := m.stack
	dev := m.tunDev
	ifaceMon := m.ifaceMonitor
	netMon := m.netMonitor
	m.running = false
	m.cfg.Enabled = false
	m.ifaceName = ""
	m.stack = nil
	m.tunDev = nil
	m.ifaceMonitor = nil
	m.netMonitor = nil
	m.cancel = nil
	m.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if st != nil {
		_ = st.Close()
	}
	if dev != nil {
		_ = dev.Close()
	}
	if ifaceMon != nil {
		_ = ifaceMon.Close()
	}
	if netMon != nil {
		_ = netMon.Close()
	}
	return nil
}

// =========================================================================
// tun.Handler Implementation — Transparent TCP & UDP Forwarding + Live Audit
// =========================================================================

func (m *TUNManager) NewConnection(ctx context.Context, conn net.Conn, metadata M.Metadata) error {
	defer conn.Close()
	m.tcpConns.Add(1)
	defer m.tcpConns.Add(-1)

	m.mu.RLock()
	routeMode := m.cfg.RouteMode
	m.mu.RUnlock()

	targetAddr := metadata.Destination.String()
	clientAddr := metadata.Source.String()
	directive := RouteDirective{Mode: routeMode}

	start := time.Now()
	recID := uuid.NewString()[:8]
	m.gw.totalRequests.Add(1)

	timeout := time.Duration(maxInt(m.gw.getConfig().DialTimeoutSec, 3)) * time.Second
	slot, remote, err := m.gw.dialTCPWithFailover(ctx, directive, targetAddr, timeout)
	if err != nil {
		if slot == nil {
			m.gw.ring.Add(model.ConnectionRecord{
				ID:           recID,
				Timestamp:    start,
				Inbound:      "tun-tcp",
				ProtocolHint: "tcp",
				RouteMode:    string(directive.Mode),
				RouteUser:    "tun",
				ClientAddr:   clientAddr,
				TargetAddr:   targetAddr,
				DurationMs:   time.Since(start).Milliseconds(),
				Status:       "blocked",
				Error:        err.Error(),
			})
		} else {
			m.gw.ring.Add(model.ConnectionRecord{
				ID:           recID,
				Timestamp:    start,
				Inbound:      "tun-tcp",
				ProtocolHint: "tcp",
				RouteMode:    string(directive.Mode),
				RouteUser:    "tun",
				ClientAddr:   clientAddr,
				TargetAddr:   targetAddr,
				NodeID:       slot.Node.ID,
				NodeName:     slot.Node.Name,
				ExitIP:       slot.Node.PublicIP,
				DurationMs:   time.Since(start).Milliseconds(),
				Status:       "error",
				Error:        err.Error(),
			})
		}
		return err
	}
	defer slot.Limiter.ReleaseConn()
	defer remote.Close()

	if hs, ok := remote.(interface{ NeedHandshake() bool }); ok && hs.NeedHandshake() {
		_, _ = remote.Write(nil)
	}

	m.gw.ring.Add(model.ConnectionRecord{
		ID:           recID,
		Timestamp:    start,
		Inbound:      "tun-tcp",
		ProtocolHint: "tcp",
		RouteMode:    string(directive.Mode),
		RouteUser:    "tun",
		ClientAddr:   clientAddr,
		TargetAddr:   targetAddr,
		NodeID:       slot.Node.ID,
		NodeName:     slot.Node.Name,
		ExitIP:       slot.Node.PublicIP,
		Status:       "active",
	})

	sniffer := newSniffingReader(conn, func(sr SniffResult) {
		m.gw.ring.Update(recID, func(rec *model.ConnectionRecord) {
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
	m.gw.totalBytesTx.Add(tx)
	m.gw.totalBytesRx.Add(rx)

	m.gw.ring.Update(recID, func(rec *model.ConnectionRecord) {
		rec.DurationMs = time.Since(start).Milliseconds()
		rec.BytesTx = tx
		rec.BytesRx = rx
		rec.Status = "ok"
	})
	return nil
}

func (m *TUNManager) NewPacketConnection(ctx context.Context, conn N.PacketConn, metadata M.Metadata) error {
	defer conn.Close()
	m.udpSessions.Add(1)
	defer m.udpSessions.Add(-1)

	m.gw.totalUDPSessions.Add(1)
	m.gw.totalRequests.Add(1)

	m.mu.RLock()
	routeMode := m.cfg.RouteMode
	m.mu.RUnlock()
	if routeMode == model.RouteRoundRobin {
		routeMode = model.RouteDstIPHash
	}

	targetAddr := metadata.Destination.String()
	clientAddr := metadata.Source.String()
	slot, err := m.gw.selectAndAcquire(RouteDirective{Mode: routeMode}, targetAddr)
	if err != nil || slot == nil {
		return fmt.Errorf("no active proxy nodes for TUN UDP")
	}
	defer slot.Limiter.ReleaseConn()

	timeout := time.Duration(maxInt(m.gw.getConfig().DialTimeoutSec, 3)) * time.Second
	dialCtx, cancel := context.WithTimeout(ctx, timeout)
	remotePConn, err := slot.ListenUDP(dialCtx, targetAddr)
	cancel()
	if err != nil {
		slot.ErrorsCount.Add(1)
		return err
	}
	defer remotePConn.Close()

	recID := uuid.NewString()[:8]
	start := time.Now()
	protoHint := "udp"
	if metadata.Destination.Port == 53 {
		protoHint = "dns"
	}
	slot.TotalConns.Add(1)
	m.gw.ring.Add(model.ConnectionRecord{
		ID:           recID,
		Timestamp:    start,
		Inbound:      "tun-udp",
		ProtocolHint: protoHint,
		RouteMode:    string(routeMode),
		RouteUser:    "tun",
		ClientAddr:   clientAddr,
		TargetAddr:   targetAddr,
		NodeID:       slot.Node.ID,
		NodeName:     slot.Node.Name,
		ExitIP:       slot.Node.PublicIP,
		Status:       "active",
	})

	var wg sync.WaitGroup
	wg.Add(2)

	// TUN -> Remote sing-box Outbound
	go func() {
		defer wg.Done()
		defer remotePConn.Close()
		for {
			b := buf.NewPacket()
			dest, rErr := conn.ReadPacket(b)
			if rErr != nil {
				b.Release()
				return
			}
			if !slot.Limiter.AllowUDPPacket() {
				b.Release()
				continue
			}
			n, wErr := remotePConn.WriteTo(b.Bytes(), dest)
			b.Release()
			if wErr != nil {
				slot.ErrorsCount.Add(1)
				return
			}
			slot.BytesTx.Add(int64(n))
			slot.UDPPackets.Add(1)
			m.gw.totalBytesTx.Add(int64(n))
			m.gw.ring.Update(recID, func(rec *model.ConnectionRecord) {
				rec.BytesTx += int64(n)
				rec.DurationMs = time.Since(start).Milliseconds()
			})
		}
	}()

	// Remote sing-box Outbound -> TUN
	go func() {
		defer wg.Done()
		defer conn.Close()
		rbuf := make([]byte, 65535)
		for {
			n, rAddr, rErr := remotePConn.ReadFrom(rbuf)
			if rErr != nil {
				return
			}
			b := buf.NewSize(n)
			_, _ = b.Write(rbuf[:n])
			src := M.SocksaddrFromNet(rAddr)
			if !src.IsValid() {
				src = metadata.Destination
			}
			if wErr := conn.WritePacket(b, src); wErr != nil {
				b.Release()
				return
			}
			slot.BytesRx.Add(int64(n))
			slot.UDPPackets.Add(1)
			m.gw.totalBytesRx.Add(int64(n))
			m.gw.ring.Update(recID, func(rec *model.ConnectionRecord) {
				rec.BytesRx += int64(n)
				rec.DurationMs = time.Since(start).Milliseconds()
			})
		}
	}()

	wg.Wait()
	m.gw.ring.Update(recID, func(rec *model.ConnectionRecord) {
		rec.DurationMs = time.Since(start).Milliseconds()
		rec.Status = "ok"
	})
	return nil
}

func (m *TUNManager) NewError(ctx context.Context, err error) {
	if err == nil {
		return
	}
	m.mu.Lock()
	m.lastError = err.Error()
	m.mu.Unlock()
}

func (m *TUNManager) collectAutoExcludedNodeCIDRs() []string {
	slots := m.pool.ActiveSlots()
	seen := make(map[string]struct{})
	var out []string
	for _, s := range slots {
		for _, cand := range []string{s.Node.PublicIP, s.Node.DialHost} {
			ip := net.ParseIP(cand)
			if ip == nil || ip.To4() == nil || ip.IsLoopback() {
				continue
			}
			cidr := ip.To4().String() + "/32"
			if _, ok := seen[cidr]; !ok {
				seen[cidr] = struct{}{}
				out = append(out, cidr)
			}
		}
	}
	return out
}

func parseCIDROrIP(raw string) (netip.Prefix, error) {
	s := strings.TrimSpace(raw)
	if strings.Contains(s, "/") {
		return netip.ParsePrefix(s)
	}
	addr, err := netip.ParseAddr(s)
	if err != nil {
		return netip.Prefix{}, err
	}
	return netip.PrefixFrom(addr, addr.BitLen()), nil
}

// detectPhysicalInterface finds the host's primary non-TUN physical NIC (e.g., en0 on macOS, eth0 on Linux)
// so sing-box outbound sockets can bypass Clash TUN when BindPhysicalIface is enabled.
func detectPhysicalInterface() string {
	ifaces, err := net.Interfaces()
	if err != nil {
		return ""
	}
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		name := strings.ToLower(iface.Name)
		if strings.HasPrefix(name, "utun") ||
			strings.HasPrefix(name, "tun") ||
			strings.HasPrefix(name, "tap") ||
			strings.HasPrefix(name, "wg") ||
			strings.HasPrefix(name, "awdl") ||
			strings.HasPrefix(name, "llw") ||
			strings.HasPrefix(name, "bridge") ||
			strings.HasPrefix(name, "docker") ||
			strings.HasPrefix(name, "veth") {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			if ipNet, ok := a.(*net.IPNet); ok && ipNet.IP.To4() != nil && !ipNet.IP.IsLinkLocalUnicast() {
				return iface.Name
			}
		}
	}
	return ""
}
