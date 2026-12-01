package gateway_test

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"phantomrelay/internal/cloud"
	"phantomrelay/internal/crypto"
	"phantomrelay/internal/gateway"
	"phantomrelay/internal/model"
)

func TestMixedGatewayEndToEndWithRealSingBox(t *testing.T) {
	sim := cloud.NewLocalSimProvider()
	defer sim.CloseAll()

	cfg := model.PoolConfig{
		PoolName:             "test-pool",
		DesiredReplicas:      3,
		Protocol:             model.ProtocolSS2022,
		MultiplexEnabled:     true,
		MultiplexMaxConns:    2,
		MultiplexMinStreams:  2,
		UoTEnabled:           true,
		DefaultRoutingMode:   model.RouteRoundRobin,
		MaxActiveConnPerNode: 50,
		MaxDialPerSecPerNode: 50,
		MaxUDPPPSPerNode:     200,
		DialTimeoutSec:       3,
		UDPTimeoutSec:        10,
		GatewayAuthEnabled:   false,
		GatewayToken:         "testtoken",
	}

	obPool := gateway.NewOutboundPool(cfg)
	defer obPool.CloseAll()

	acc := model.CloudAccount{
		ID:      "acc-sim",
		Name:    "LocalSim",
		Provider: model.ProviderLocalSim,
		Regions: []string{"cn-hangzhou", "cn-shanghai", "cn-beijing"},
		Enabled: true,
	}

	// Spin up 3 real in-process sing-box SS-2022 + Multiplex servers
	var nodes []model.Node
	for i := 0; i < 3; i++ {
		cred := crypto.GenerateSS2022PSK()
		res, err := sim.CreateInstance(context.Background(), cloud.ProvisionRequest{
			Account:       acc,
			NodeName:      fmt.Sprintf("sim-node-%d", i+1),
			Region:        acc.Regions[i],
			Protocol:      cfg.Protocol,
			ListenPort:    crypto.RandomHighPort(),
			Credential:    cred,
			Multiplex:     cfg.MultiplexEnabled,
			UoT:           cfg.UoTEnabled,
			AutoReleaseAt: time.Now().Add(time.Hour),
			PoolName:      cfg.PoolName,
		})
		if err != nil {
			t.Fatalf("create sim instance %d: %v", i, err)
		}
		n := model.Node{
			ID:         fmt.Sprintf("nd-%d", i+1),
			Name:       fmt.Sprintf("sim-node-%d", i+1),
			AccountID:  acc.ID,
			Provider:   model.ProviderLocalSim,
			Region:     res.Region,
			InstanceID: res.InstanceID,
			PublicIP:   res.PublicIP,
			DialHost:   res.DialHost,
			ListenPort: res.ListenPort,
			Protocol:   cfg.Protocol,
			Credential: cred,
			Status:     model.StatusActive,
			Priority:   i,
		}
		if err := obPool.AddOrReplace(n); err != nil {
			t.Fatalf("add outbound slot %d: %v", i, err)
		}
		nodes = append(nodes, n)
	}

	gw := gateway.NewMixedGateway(obPool, cfg)
	if err := gw.Start("127.0.0.1:0"); err != nil {
		t.Fatalf("start mixed gateway: %v", err)
	}
	defer gw.Close()
	gwAddr := gw.ListenAddr()

	// 1. Test HTTP Proxy with Round-Robin across all 3 sing-box nodes
	targetHTTP := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("PHANTOMRELAY-HTTP-OK"))
	}))
	defer targetHTTP.Close()

	proxyURL, _ := url.Parse("http://rr:testtoken@" + gwAddr)
	httpClient := &http.Client{
		Timeout: 5 * time.Second,
		Transport: &http.Transport{
			Proxy:             http.ProxyURL(proxyURL),
			DisableKeepAlives: true,
		},
	}
	for i := 0; i < 6; i++ {
		resp, err := httpClient.Get(targetHTTP.URL)
		if err != nil {
			t.Fatalf("HTTP proxy request %d failed: %v", i, err)
		}
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if string(body) != "PHANTOMRELAY-HTTP-OK" {
			t.Fatalf("unexpected HTTP body: %q", string(body))
		}
	}

	// Verify all 3 nodes served HTTP traffic (Round-Robin)
	for _, n := range nodes {
		slot := obPool.Get(n.ID)
		if slot.TotalConns.Load() == 0 {
			t.Errorf("expected node %s to receive round-robin traffic, got 0", n.ID)
		}
	}

	// 2. Test SOCKS5 TCP CONNECT + Dst-IP-Hash consistency (Port Scan mode)
	tcpTarget, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen tcp target: %v", err)
	}
	defer tcpTarget.Close()
	go func() {
		for {
			c, err := tcpTarget.Accept()
			if err != nil {
				return
			}
			_, _ = c.Write([]byte("TCP-SCAN-OPEN"))
			_ = c.Close()
		}
	}()
	tcpPort := tcpTarget.Addr().(*net.TCPAddr).Port

	for i := 0; i < 3; i++ {
		conn, err := net.DialTimeout("tcp", gwAddr, 3*time.Second)
		if err != nil {
			t.Fatalf("dial gateway socks5: %v", err)
		}
		// Greeting offering username/password (0x02)
		_, _ = conn.Write([]byte{0x05, 0x01, 0x02})
		r := make([]byte, 2)
		_, _ = io.ReadFull(conn, r)
		// Auth with user="hash", pass="testtoken"
		auth := append([]byte{0x01, 4}, []byte("hash")...)
		auth = append(auth, 9)
		auth = append(auth, []byte("testtoken")...)
		_, _ = conn.Write(auth)
		_, _ = io.ReadFull(conn, r)
		if r[1] != 0x00 {
			t.Fatalf("socks5 auth rejected: %v", r)
		}
		// CONNECT 127.0.0.1:tcpPort
		req := []byte{0x05, 0x01, 0x00, 0x01, 127, 0, 0, 1, byte(tcpPort >> 8), byte(tcpPort & 0xff)}
		_, _ = conn.Write(req)
		rep := make([]byte, 10)
		_, _ = io.ReadFull(conn, rep)
		if rep[1] != 0x00 {
			t.Fatalf("socks5 connect failed rep=0x%02x", rep[1])
		}
		banner, _ := io.ReadAll(conn)
		_ = conn.Close()
		if string(banner) != "TCP-SCAN-OPEN" {
			t.Fatalf("unexpected TCP banner: %q", string(banner))
		}
	}

	// Verify Dst-IP-Hash routed all 3 connections to the exact same node
	var hashNodeID string
	hashCount := 0
	for wait := 0; wait < 20; wait++ {
		_, _, _, _, _, _, recent := gw.Metrics()
		hashNodeID = ""
		hashCount = 0
		for _, rec := range recent {
			if rec.Inbound == "socks5-tcp" && rec.RouteMode == "dst-ip-hash" {
				hashCount++
				if hashNodeID == "" {
					hashNodeID = rec.NodeID
				} else if hashNodeID != rec.NodeID {
					t.Errorf("dst-ip-hash inconsistency: got %s and %s for same target", hashNodeID, rec.NodeID)
				}
			}
		}
		if hashCount == 3 {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if hashCount != 3 {
		t.Errorf("expected 3 socks5-tcp hash records, got %d", hashCount)
	}

	// 3. Test SOCKS5 UDP ASSOCIATE end-to-end through sing-box Multiplex/UoT
	udpEcho, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatalf("listen udp echo: %v", err)
	}
	defer udpEcho.Close()
	go func() {
		buf := make([]byte, 1024)
		for {
			n, addr, err := udpEcho.ReadFromUDP(buf)
			if err != nil {
				return
			}
			_, _ = udpEcho.WriteToUDP(append([]byte("ECHO:"), buf[:n]...), addr)
		}
	}()
	echoPort := udpEcho.LocalAddr().(*net.UDPAddr).Port

	ctrlConn, err := net.DialTimeout("tcp", gwAddr, 3*time.Second)
	if err != nil {
		t.Fatalf("dial gateway socks5 udp ctrl: %v", err)
	}
	defer ctrlConn.Close()
	_, _ = ctrlConn.Write([]byte{0x05, 0x01, 0x00})
	gResp := make([]byte, 2)
	_, _ = io.ReadFull(ctrlConn, gResp)
	// UDP ASSOCIATE
	_, _ = ctrlConn.Write([]byte{0x05, 0x03, 0x00, 0x01, 0, 0, 0, 0, 0, 0})
	uRep := make([]byte, 10)
	if _, err := io.ReadFull(ctrlConn, uRep); err != nil || uRep[1] != 0x00 {
		t.Fatalf("UDP ASSOCIATE failed: err=%v rep=%v", err, uRep)
	}
	relayPort := int(binary.BigEndian.Uint16(uRep[8:10]))
	clientUDP, err := net.DialUDP("udp", nil, &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: relayPort})
	if err != nil {
		t.Fatalf("dial udp relay: %v", err)
	}
	defer clientUDP.Close()
	_ = clientUDP.SetDeadline(time.Now().Add(4 * time.Second))

	pkt := []byte{0x00, 0x00, 0x00, 0x01, 127, 0, 0, 1, byte(echoPort >> 8), byte(echoPort & 0xff)}
	pkt = append(pkt, []byte("HELLO-UDP-SINGBOX")...)
	if _, err := clientUDP.Write(pkt); err != nil {
		t.Fatalf("write udp packet: %v", err)
	}
	rbuf := make([]byte, 1024)
	rn, err := clientUDP.Read(rbuf)
	if err != nil {
		t.Fatalf("read udp echo reply through sing-box failed: %v", err)
	}
	// Strip 10-byte IPv4 SOCKS5 UDP header
	if rn <= 10 || string(rbuf[10:rn]) != "ECHO:HELLO-UDP-SINGBOX" {
		t.Fatalf("unexpected UDP reply payload: %q", string(rbuf[10:rn]))
	}
}
