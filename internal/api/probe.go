package api

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"phantomrelay/internal/model"
)

// RunProxyProbe executes live TCP Connect port scans, SOCKS5 UDP ASSOCIATE probes,
// or HTTP proxy requests directly through the running local MixedGateway.
func (s *Server) RunProxyProbe(ctx context.Context, req model.ProbeRequest) model.ProbeResponse {
	startAll := time.Now()
	cfg, _ := s.store.GetPoolConfig()
	gwAddr := s.gw.ListenAddr()
	if gwAddr == "" {
		gwAddr = cfg.GatewayListenAddr
	}
	routeUser := strings.TrimSpace(req.RouteUser)
	if routeUser == "" {
		routeUser = string(cfg.DefaultRoutingMode)
	}
	timeout := time.Duration(req.TimeoutMs) * time.Millisecond
	if timeout < 500*time.Millisecond {
		timeout = 3 * time.Second
	}

	resp := model.ProbeResponse{
		RouteUser: routeUser,
		Items:     make([]model.ProbeItem, 0),
	}

	switch req.Mode {
	case "tcp-scan":
		ports := req.Ports
		if len(ports) == 0 {
			ports = []int{80, 443}
		}
		results := make([]model.ProbeItem, len(ports))
		var wg sync.WaitGroup
		for i, port := range ports {
			wg.Add(1)
			go func(idx, p int) {
				defer wg.Done()
				results[idx] = probeSOCKS5TCP(gwAddr, routeUser, cfg.GatewayToken, req.Target, p, timeout)
			}(i, port)
		}
		wg.Wait()
		// Allow gateway relay goroutines a brief moment to flush connection records
		time.Sleep(60 * time.Millisecond)
		// Attach matched exit nodes from recent gateway logs
		_, _, _, _, _, _, recent := s.gw.Metrics()
		for i := range results {
			targetAddr := net.JoinHostPort(results[i].Target, strconv.Itoa(results[i].Port))
			for _, rec := range recent {
				if rec.TargetAddr == targetAddr && rec.NodeName != "" {
					results[i].ExitNode = rec.NodeName
					results[i].ExitIP = rec.ExitIP
					break
				}
			}
		}
		resp.Items = results

	case "udp-probe":
		port := 53
		if len(req.Ports) > 0 {
			port = req.Ports[0]
		}
		item := probeSOCKS5UDP(gwAddr, routeUser, cfg.GatewayToken, req.Target, port, timeout)
		_, _, _, _, _, _, recent := s.gw.Metrics()
		targetAddr := net.JoinHostPort(req.Target, strconv.Itoa(port))
		for _, rec := range recent {
			if rec.Inbound == "socks5-udp" && rec.TargetAddr == targetAddr {
				item.ExitNode = rec.NodeName
				item.ExitIP = rec.ExitIP
				break
			}
		}
		resp.Items = []model.ProbeItem{item}

	case "http-get":
		item := probeHTTPProxy(ctx, gwAddr, routeUser, cfg.GatewayToken, req.Target, timeout)
		_, _, _, _, _, _, recent := s.gw.Metrics()
		if len(recent) > 0 {
			for _, rec := range recent {
				if (rec.Inbound == "http" || rec.Inbound == "https-connect") && rec.NodeName != "" {
					item.ExitNode = rec.NodeName
					item.ExitIP = rec.ExitIP
					break
				}
			}
		}
		resp.Items = []model.ProbeItem{item}
	}

	resp.TotalMs = time.Since(startAll).Milliseconds()
	return resp
}

func probeSOCKS5TCP(gwAddr, user, pass, host string, port int, timeout time.Duration) model.ProbeItem {
	item := model.ProbeItem{
		Target:   host,
		Port:     port,
		Protocol: "socks5-tcp",
	}
	start := time.Now()
	conn, err := net.DialTimeout("tcp", gwAddr, timeout)
	if err != nil {
		item.Detail = "gateway unreachable: " + err.Error()
		item.LatencyMs = time.Since(start).Milliseconds()
		return item
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(timeout))

	if err := socks5Handshake(conn, user, pass); err != nil {
		item.Detail = err.Error()
		item.LatencyMs = time.Since(start).Milliseconds()
		return item
	}

	req := buildSocks5Request(0x01, host, uint16(port))
	if _, err := conn.Write(req); err != nil {
		item.Detail = err.Error()
		item.LatencyMs = time.Since(start).Milliseconds()
		return item
	}
	rep := make([]byte, 10)
	if _, err := io.ReadFull(conn, rep); err != nil {
		item.Detail = err.Error()
		item.LatencyMs = time.Since(start).Milliseconds()
		return item
	}
	if rep[1] != 0x00 {
		item.LatencyMs = time.Since(start).Milliseconds()
		item.Open = false
		item.Detail = fmt.Sprintf("CLOSED/FILTERED (SOCKS5 REP=0x%02x)", rep[1])
		return item
	}

	// Trigger lazy early-data dial in sing-box/smux so closed ports return immediate EOF/RST
	// instead of false-positive OPEN.
	_, _ = conn.Write([]byte("HEAD / HTTP/1.0\r\n\r\n"))
	probeReadTimeout := 650 * time.Millisecond
	if timeout < probeReadTimeout {
		probeReadTimeout = timeout
	}
	_ = conn.SetReadDeadline(time.Now().Add(probeReadTimeout))
	banner := make([]byte, 128)
	n, rErr := conn.Read(banner)
	item.LatencyMs = time.Since(start).Milliseconds()

	if n > 0 {
		item.Open = true
		firstLine := strings.TrimSpace(strings.SplitN(string(banner[:n]), "\n", 2)[0])
		if len(firstLine) > 48 {
			firstLine = firstLine[:48] + "..."
		}
		item.Detail = fmt.Sprintf("OPEN (Banner: %s)", firstLine)
		return item
	}
	if rErr != nil {
		if ne, ok := rErr.(net.Error); ok && ne.Timeout() {
			// Remote daemon accepted TCP connection and kept socket open waiting for protocol data
			item.Open = true
			item.Detail = "OPEN (TCP Connect via sing-box)"
			return item
		}
		item.Open = false
		item.Detail = "CLOSED / REFUSED (EOF via sing-box)"
		return item
	}
	item.Open = true
	item.Detail = "OPEN (TCP Connect via sing-box)"
	return item
}

func probeSOCKS5UDP(gwAddr, user, pass, host string, port int, timeout time.Duration) model.ProbeItem {
	item := model.ProbeItem{
		Target:   host,
		Port:     port,
		Protocol: "socks5-udp",
	}
	start := time.Now()
	tcpConn, err := net.DialTimeout("tcp", gwAddr, timeout)
	if err != nil {
		item.Detail = "gateway unreachable: " + err.Error()
		return item
	}
	defer tcpConn.Close()
	_ = tcpConn.SetDeadline(time.Now().Add(timeout))

	if err := socks5Handshake(tcpConn, user, pass); err != nil {
		item.Detail = err.Error()
		return item
	}

	// Send UDP ASSOCIATE (0x03)
	if _, err := tcpConn.Write(buildSocks5Request(0x03, "0.0.0.0", 0)); err != nil {
		item.Detail = err.Error()
		return item
	}
	rep := make([]byte, 10)
	if _, err := io.ReadFull(tcpConn, rep); err != nil || rep[1] != 0x00 {
		item.Detail = fmt.Sprintf("UDP ASSOCIATE rejected: err=%v rep=0x%02x", err, rep[1])
		return item
	}
	relayIP := net.IP(rep[4:8]).String()
	relayPort := binary.BigEndian.Uint16(rep[8:10])
	udpConn, err := net.DialUDP("udp", nil, &net.UDPAddr{IP: net.ParseIP(relayIP), Port: int(relayPort)})
	if err != nil {
		item.Detail = "dial local udp relay: " + err.Error()
		return item
	}
	defer udpConn.Close()
	_ = udpConn.SetDeadline(time.Now().Add(timeout))

	// Build payload: standard DNS A query for example.com if port==53, else diagnostic UDP ping
	var payload []byte
	if port == 53 {
		payload = buildMinimalDNSQuery("example.com")
	} else {
		payload = []byte("PHANTOMRELAY-UDP-PING")
	}

	// Wrap in SOCKS5 UDP header (supports IPv4 ATYP=0x01, IPv6 ATYP=0x04, and Domain ATYP=0x03)
	pkt := make([]byte, 0, 22+len(payload))
	pkt = append(pkt, 0x00, 0x00, 0x00)
	if ip := net.ParseIP(host); ip != nil {
		if ip4 := ip.To4(); ip4 != nil {
			pkt = append(pkt, 0x01)
			pkt = append(pkt, ip4...)
		} else {
			pkt = append(pkt, 0x04)
			pkt = append(pkt, ip.To16()...)
		}
	} else {
		pkt = append(pkt, 0x03, byte(len(host)))
		pkt = append(pkt, []byte(host)...)
	}
	pkt = append(pkt, byte(port>>8), byte(port&0xff))
	pkt = append(pkt, payload...)

	if _, err := udpConn.Write(pkt); err != nil {
		item.Detail = err.Error()
		return item
	}

	rbuf := make([]byte, 2048)
	n, err := udpConn.Read(rbuf)
	item.LatencyMs = time.Since(start).Milliseconds()
	if err != nil {
		item.Detail = "no UDP reply within timeout: " + err.Error()
		return item
	}
	item.Open = true
	item.Detail = fmt.Sprintf("UDP REPLY RECEIVED (%d bytes via sing-box UoT/Mux)", n)
	return item
}

func probeHTTPProxy(ctx context.Context, gwAddr, user, pass, targetURL string, timeout time.Duration) model.ProbeItem {
	if !strings.HasPrefix(targetURL, "http://") && !strings.HasPrefix(targetURL, "https://") {
		targetURL = "http://" + targetURL
	}
	item := model.ProbeItem{
		Target:   targetURL,
		Protocol: "http-proxy",
	}
	start := time.Now()
	proxyURL := &url.URL{
		Scheme: "http",
		User:   url.UserPassword(user, pass),
		Host:   gwAddr,
	}
	client := &http.Client{
		Timeout: timeout,
		Transport: &http.Transport{
			Proxy: http.ProxyURL(proxyURL),
		},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		item.Detail = err.Error()
		return item
	}
	resp, err := client.Do(req)
	item.LatencyMs = time.Since(start).Milliseconds()
	if err != nil {
		item.Detail = err.Error()
		return item
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 256))
	item.Open = resp.StatusCode < 500
	snippet := strings.TrimSpace(string(body))
	if len(snippet) > 90 {
		snippet = snippet[:90] + "..."
	}
	item.Detail = fmt.Sprintf("HTTP %d | %s", resp.StatusCode, snippet)
	return item
}

func socks5Handshake(conn net.Conn, user, pass string) error {
	if _, err := conn.Write([]byte{0x05, 0x02, 0x00, 0x02}); err != nil {
		return err
	}
	resp := make([]byte, 2)
	if _, err := io.ReadFull(conn, resp); err != nil {
		return err
	}
	if resp[1] == 0x02 {
		auth := []byte{0x01, byte(len(user))}
		auth = append(auth, []byte(user)...)
		auth = append(auth, byte(len(pass)))
		auth = append(auth, []byte(pass)...)
		if _, err := conn.Write(auth); err != nil {
			return err
		}
		aresp := make([]byte, 2)
		if _, err := io.ReadFull(conn, aresp); err != nil || aresp[1] != 0x00 {
			return fmt.Errorf("socks5 auth failed")
		}
	} else if resp[1] != 0x00 {
		return fmt.Errorf("socks5 method rejected: 0x%02x", resp[1])
	}
	return nil
}

func buildSocks5Request(cmd byte, host string, port uint16) []byte {
	req := []byte{0x05, cmd, 0x00}
	if ip := net.ParseIP(host); ip != nil {
		if ip4 := ip.To4(); ip4 != nil {
			req = append(req, 0x01)
			req = append(req, ip4...)
		} else {
			req = append(req, 0x04)
			req = append(req, ip.To16()...)
		}
	} else {
		req = append(req, 0x03, byte(len(host)))
		req = append(req, []byte(host)...)
	}
	req = append(req, byte(port>>8), byte(port&0xff))
	return req
}

func buildMinimalDNSQuery(domain string) []byte {
	pkt := []byte{
		0xab, 0xcd, // Transaction ID
		0x01, 0x00, // Standard query
		0x00, 0x01, // QDCOUNT=1
		0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
	}
	for _, label := range strings.Split(domain, ".") {
		pkt = append(pkt, byte(len(label)))
		pkt = append(pkt, []byte(label)...)
	}
	pkt = append(pkt, 0x00, 0x00, 0x01, 0x00, 0x01) // QTYPE=A, QCLASS=IN
	return pkt
}
