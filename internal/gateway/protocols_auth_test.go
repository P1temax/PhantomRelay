package gateway_test

import (
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"
	"time"

	"phantomrelay/internal/cloud"
	"phantomrelay/internal/crypto"
	"phantomrelay/internal/gateway"
	"phantomrelay/internal/model"
)

func credentialForProtocol(proto model.ProtocolType) string {
	switch proto {
	case model.ProtocolSS2022:
		return crypto.GenerateSS2022PSK()
	case model.ProtocolVLESSTLS:
		return crypto.GenerateUUID()
	default:
		return crypto.GenerateRandomToken(16)
	}
}

func TestGatewayAllProtocolsHTTPAndHTTPSConnect(t *testing.T) {
	httpTarget := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("HTTP-MATRIX-OK"))
	}))
	defer httpTarget.Close()

	httpsTarget := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("HTTPS-CONNECT-OK"))
	}))
	defer httpsTarget.Close()

	cases := []struct {
		name      string
		proto     model.ProtocolType
		multiplex bool
		uot       bool
	}{
		{"ss2022-uot-nomux", model.ProtocolSS2022, false, true},
		{"vless-tls-mux", model.ProtocolVLESSTLS, true, true},
		{"trojan-tls-mux", model.ProtocolTrojanTLS, true, true},
		{"hysteria2", model.ProtocolHysteria2, false, true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sim := cloud.NewLocalSimProvider()
			defer sim.CloseAll()

			cfg := model.PoolConfig{
				PoolName:             "proto-test",
				Protocol:             tc.proto,
				MultiplexEnabled:     tc.multiplex,
				MultiplexMaxConns:    2,
				MultiplexMinStreams:  2,
				UoTEnabled:           tc.uot,
				DefaultRoutingMode:   model.RouteRoundRobin,
				MaxActiveConnPerNode: 50,
				MaxDialPerSecPerNode: 50,
				MaxUDPPPSPerNode:     200,
				DialTimeoutSec:       4,
				UDPTimeoutSec:        10,
				GatewayAuthEnabled:   false,
				GatewayToken:         "tok123",
			}
			obPool := gateway.NewOutboundPool(cfg)
			defer obPool.CloseAll()

			acc := model.CloudAccount{
				ID:       "acc-sim",
				Name:     "Sim",
				Provider: model.ProviderLocalSim,
				Regions:  []string{"cn-hangzhou"},
				Enabled:  true,
			}
			cred := credentialForProtocol(tc.proto)
			res, err := sim.CreateInstance(context.Background(), cloud.ProvisionRequest{
				Account:       acc,
				NodeName:      "sim-" + tc.name,
				Region:        "cn-hangzhou",
				Protocol:      tc.proto,
				ListenPort:    crypto.RandomHighPort(),
				Credential:    cred,
				Multiplex:     tc.multiplex,
				UoT:           tc.uot,
				AutoReleaseAt: time.Now().Add(time.Hour),
				PoolName:      cfg.PoolName,
			})
			if err != nil {
				t.Fatalf("create sim instance (%s): %v", tc.name, err)
			}
			node := model.Node{
				ID:         "nd-" + tc.name,
				Name:       "sim-" + tc.name,
				AccountID:  acc.ID,
				Provider:   model.ProviderLocalSim,
				Region:     res.Region,
				InstanceID: res.InstanceID,
				PublicIP:   res.PublicIP,
				DialHost:   res.DialHost,
				ListenPort: res.ListenPort,
				Protocol:   tc.proto,
				Credential: cred,
				Status:     model.StatusActive,
			}
			if err := obPool.AddOrReplace(node); err != nil {
				t.Fatalf("add outbound slot (%s): %v", tc.name, err)
			}

			gw := gateway.NewMixedGateway(obPool, cfg)
			if err := gw.Start("127.0.0.1:0"); err != nil {
				t.Fatalf("start gateway: %v", err)
			}
			defer gw.Close()

			proxyURL, _ := url.Parse("http://rr:tok123@" + gw.ListenAddr())
			client := &http.Client{
				Timeout: 6 * time.Second,
				Transport: &http.Transport{
					Proxy:             http.ProxyURL(proxyURL),
					DisableKeepAlives: true,
					TLSClientConfig:   &tls.Config{InsecureSkipVerify: true},
				},
			}

			// Plain HTTP through proxy
			resp, err := client.Get(httpTarget.URL)
			if err != nil {
				t.Fatalf("HTTP GET via %s failed: %v", tc.name, err)
			}
			body, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if string(body) != "HTTP-MATRIX-OK" {
				t.Fatalf("unexpected HTTP body via %s: %q", tc.name, string(body))
			}

			// HTTPS CONNECT tunnel through proxy
			sResp, err := client.Get(httpsTarget.URL)
			if err != nil {
				t.Fatalf("HTTPS CONNECT via %s failed: %v", tc.name, err)
			}
			sBody, _ := io.ReadAll(sResp.Body)
			_ = sResp.Body.Close()
			if string(sBody) != "HTTPS-CONNECT-OK" {
				t.Fatalf("unexpected HTTPS body via %s: %q", tc.name, string(sBody))
			}
		})
	}
}

func TestGatewayStrongAuthAndHotRebind(t *testing.T) {
	sim := cloud.NewLocalSimProvider()
	defer sim.CloseAll()

	cfg := model.PoolConfig{
		PoolName:             "auth-rebind-test",
		Protocol:             model.ProtocolSS2022,
		MultiplexEnabled:     true,
		MultiplexMaxConns:    2,
		MultiplexMinStreams:  2,
		DefaultRoutingMode:   model.RouteRoundRobin,
		MaxActiveConnPerNode: 50,
		MaxDialPerSecPerNode: 50,
		MaxUDPPPSPerNode:     200,
		DialTimeoutSec:       3,
		UDPTimeoutSec:        10,
		GatewayAuthEnabled:   true,
		GatewayToken:         "s3cr3t-token",
	}
	obPool := gateway.NewOutboundPool(cfg)
	defer obPool.CloseAll()

	acc := model.CloudAccount{ID: "acc-sim", Provider: model.ProviderLocalSim, Regions: []string{"cn-hangzhou"}, Enabled: true}
	cred := crypto.GenerateSS2022PSK()
	res, err := sim.CreateInstance(context.Background(), cloud.ProvisionRequest{
		Account: acc, NodeName: "sim-auth", Region: "cn-hangzhou", Protocol: cfg.Protocol,
		ListenPort: crypto.RandomHighPort(), Credential: cred, Multiplex: true, AutoReleaseAt: time.Now().Add(time.Hour),
	})
	if err != nil {
		t.Fatalf("create sim instance: %v", err)
	}
	if err := obPool.AddOrReplace(model.Node{
		ID: "nd-auth", Name: "sim-auth", AccountID: acc.ID, Provider: model.ProviderLocalSim,
		Region: res.Region, InstanceID: res.InstanceID, PublicIP: res.PublicIP, DialHost: res.DialHost,
		ListenPort: res.ListenPort, Protocol: cfg.Protocol, Credential: cred, Status: model.StatusActive,
	}); err != nil {
		t.Fatalf("add slot: %v", err)
	}

	gw := gateway.NewMixedGateway(obPool, cfg)
	if err := gw.Start("127.0.0.1:0"); err != nil {
		t.Fatalf("start gateway: %v", err)
	}
	defer gw.Close()
	origAddr := gw.ListenAddr()

	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("AUTH-OK"))
	}))
	defer target.Close()

	// 1. HTTP without credentials -> 407
	noAuthURL, _ := url.Parse("http://" + origAddr)
	noAuthClient := &http.Client{Timeout: 3 * time.Second, Transport: &http.Transport{Proxy: http.ProxyURL(noAuthURL), DisableKeepAlives: true}}
	if resp, err := noAuthClient.Get(target.URL); err != nil {
		t.Fatalf("expected 407 response, got error: %v", err)
	} else {
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusProxyAuthRequired {
			t.Fatalf("expected HTTP 407 without auth, got %d", resp.StatusCode)
		}
	}

	// 2. HTTP with wrong token -> 407
	badAuthURL, _ := url.Parse("http://rr:wrong-token@" + origAddr)
	badAuthClient := &http.Client{Timeout: 3 * time.Second, Transport: &http.Transport{Proxy: http.ProxyURL(badAuthURL), DisableKeepAlives: true}}
	if resp, err := badAuthClient.Get(target.URL); err != nil {
		t.Fatalf("expected 407 response for bad token, got error: %v", err)
	} else {
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusProxyAuthRequired {
			t.Fatalf("expected HTTP 407 with wrong token, got %d", resp.StatusCode)
		}
	}

	// 3. HTTP with valid token -> 200
	goodAuthURL, _ := url.Parse("http://rr:s3cr3t-token@" + origAddr)
	goodClient := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{Proxy: http.ProxyURL(goodAuthURL), DisableKeepAlives: true}}
	resp, err := goodClient.Get(target.URL)
	if err != nil {
		t.Fatalf("expected HTTP 200 with valid token, got err: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != 200 || string(body) != "AUTH-OK" {
		t.Fatalf("unexpected authed response: status=%d body=%q", resp.StatusCode, string(body))
	}

	// 4. SOCKS5 without auth method 0x02 must be rejected (0xFF)
	c1, err := net.DialTimeout("tcp", origAddr, 2*time.Second)
	if err != nil {
		t.Fatalf("dial socks5: %v", err)
	}
	_, _ = c1.Write([]byte{0x05, 0x01, 0x00}) // offer NO AUTH only
	r1 := make([]byte, 2)
	_, _ = io.ReadFull(c1, r1)
	_ = c1.Close()
	if r1[1] != 0xFF {
		t.Fatalf("expected SOCKS5 no-auth rejection 0xFF when auth enabled, got 0x%02x", r1[1])
	}

	// 5. SOCKS5 with wrong password must return status != 0x00
	c2, err := net.DialTimeout("tcp", origAddr, 2*time.Second)
	if err != nil {
		t.Fatalf("dial socks5: %v", err)
	}
	_, _ = c2.Write([]byte{0x05, 0x01, 0x02})
	r2 := make([]byte, 2)
	_, _ = io.ReadFull(c2, r2)
	if r2[1] != 0x02 {
		t.Fatalf("expected method 0x02 selected, got 0x%02x", r2[1])
	}
	badSocksAuth := append([]byte{0x01, 2}, []byte("rr")...)
	badSocksAuth = append(badSocksAuth, 3)
	badSocksAuth = append(badSocksAuth, []byte("bad")...)
	_, _ = c2.Write(badSocksAuth)
	_, _ = io.ReadFull(c2, r2)
	_ = c2.Close()
	if r2[1] == 0x00 {
		t.Fatalf("expected SOCKS5 wrong password rejected, got 0x00")
	}

	// 6. Hot Rebind: failing to bind an occupied port keeps original listener intact
	blocker, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen blocker: %v", err)
	}
	defer blocker.Close()
	if err := gw.Rebind(blocker.Addr().String()); err == nil {
		t.Fatalf("expected Rebind to occupied address to fail")
	}
	if gw.ListenAddr() != origAddr {
		t.Fatalf("expected original listen addr %s preserved after failed Rebind, got %s", origAddr, gw.ListenAddr())
	}

	// 7. Hot Rebind to new free port succeeds and serves requests
	if err := gw.Rebind("127.0.0.1:0"); err != nil {
		t.Fatalf("Rebind to new port failed: %v", err)
	}
	newAddr := gw.ListenAddr()
	if newAddr == origAddr {
		t.Fatalf("expected new listen address after Rebind, still %s", newAddr)
	}
	newProxyURL, _ := url.Parse("http://rr:s3cr3t-token@" + newAddr)
	newClient := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{Proxy: http.ProxyURL(newProxyURL), DisableKeepAlives: true}}
	resp2, err := newClient.Get(target.URL)
	if err != nil {
		t.Fatalf("request on rebound address %s failed: %v", newAddr, err)
	}
	_ = resp2.Body.Close()
	if resp2.StatusCode != 200 {
		t.Fatalf("expected 200 on rebound address, got %d", resp2.StatusCode)
	}
}

func TestGatewayConcurrentLoadDuringHotSwap(t *testing.T) {
	sim := cloud.NewLocalSimProvider()
	defer sim.CloseAll()

	cfg := model.PoolConfig{
		PoolName:             "race-swap-test",
		Protocol:             model.ProtocolSS2022,
		MultiplexEnabled:     false,
		UoTEnabled:           true,
		DefaultRoutingMode:   model.RouteRoundRobin,
		MaxActiveConnPerNode: 100,
		MaxDialPerSecPerNode: 200,
		MaxUDPPPSPerNode:     200,
		DialTimeoutSec:       3,
		UDPTimeoutSec:        10,
	}
	obPool := gateway.NewOutboundPool(cfg)
	defer obPool.CloseAll()

	acc := model.CloudAccount{ID: "acc-sim", Provider: model.ProviderLocalSim, Regions: []string{"cn-hangzhou", "cn-shanghai"}, Enabled: true}
	var nodes []model.Node
	for i := 0; i < 2; i++ {
		cred := crypto.GenerateSS2022PSK()
		res, err := sim.CreateInstance(context.Background(), cloud.ProvisionRequest{
			Account: acc, NodeName: fmt.Sprintf("sim-race-%d", i), Region: acc.Regions[i],
			Protocol: cfg.Protocol, ListenPort: crypto.RandomHighPort(), Credential: cred,
			Multiplex: cfg.MultiplexEnabled, AutoReleaseAt: time.Now().Add(time.Hour),
		})
		if err != nil {
			t.Fatalf("create sim %d: %v", i, err)
		}
		n := model.Node{
			ID: fmt.Sprintf("nd-race-%d", i), Name: fmt.Sprintf("sim-race-%d", i), AccountID: acc.ID,
			Provider: model.ProviderLocalSim, Region: res.Region, InstanceID: res.InstanceID,
			PublicIP: res.PublicIP, DialHost: res.DialHost, ListenPort: res.ListenPort,
			Protocol: cfg.Protocol, Credential: cred, Status: model.StatusActive,
		}
		if err := obPool.AddOrReplace(n); err != nil {
			t.Fatalf("add slot %d: %v", i, err)
		}
		nodes = append(nodes, n)
	}

	gw := gateway.NewMixedGateway(obPool, cfg)
	if err := gw.Start("127.0.0.1:0"); err != nil {
		t.Fatalf("start gateway: %v", err)
	}
	defer gw.Close()

	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("OK"))
	}))
	defer target.Close()

	proxyURL, _ := url.Parse("http://rr@" + gw.ListenAddr())
	var wg sync.WaitGroup
	var okCount int64
	var mu sync.Mutex

	// Concurrent traffic workers
	for w := 0; w < 6; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			cl := &http.Client{
				Timeout:   4 * time.Second,
				Transport: &http.Transport{Proxy: http.ProxyURL(proxyURL), DisableKeepAlives: true},
			}
			for i := 0; i < 6; i++ {
				if resp, err := cl.Get(target.URL); err == nil {
					_, _ = io.ReadAll(resp.Body)
					_ = resp.Body.Close()
					if resp.StatusCode == 200 {
						mu.Lock()
						okCount++
						mu.Unlock()
					}
				}
			}
		}()
	}

	// Trigger live EIP hot-swap on node 0 mid-traffic
	wg.Add(1)
	go func() {
		defer wg.Done()
		time.Sleep(40 * time.Millisecond)
		newIP, newEIP, newPort, err := sim.SwapEIP(context.Background(), acc, nodes[0])
		if err != nil {
			t.Errorf("SwapEIP failed: %v", err)
			return
		}
		updated := nodes[0]
		updated.PublicIP = newIP
		updated.EIPAllocationID = newEIP
		updated.ListenPort = newPort
		if err := obPool.AddOrReplace(updated); err != nil {
			t.Errorf("AddOrReplace during hot swap failed: %v", err)
		}
	}()

	wg.Wait()
	if okCount < 25 {
		t.Fatalf("expected high success rate during hot swap, got only %d/36", okCount)
	}
}

func TestOutboundPoolReadinessGating(t *testing.T) {
	cfg := model.PoolConfig{
		Protocol:             model.ProtocolSS2022,
		MultiplexEnabled:     true,
		MaxActiveConnPerNode: 50,
		MaxDialPerSecPerNode: 50,
		MaxUDPPPSPerNode:     200,
		DialTimeoutSec:       2,
	}
	obPool := gateway.NewOutboundPool(cfg)
	defer obPool.CloseAll()

	unready := model.Node{
		ID:         "nd-checking",
		Name:       "checking-node",
		Provider:   model.ProviderLocalSim,
		Region:     "cn-hangzhou",
		PublicIP:   "198.51.100.10",
		DialHost:   "127.0.0.1",
		ListenPort: 59999,
		Protocol:   model.ProtocolSS2022,
		Credential: crypto.GenerateSS2022PSK(),
		Status:     model.StatusChecking,
	}
	if err := obPool.AddOrReplace(unready); err != nil {
		t.Fatalf("add checking slot: %v", err)
	}
	if got := len(obPool.ActiveSlots()); got != 0 {
		t.Fatalf("expected StatusChecking slot to be hidden from ActiveSlots, got %d", got)
	}

	obPool.MarkReady(unready.ID)
	if got := len(obPool.ActiveSlots()); got != 1 {
		t.Fatalf("expected MarkReady slot to become visible in ActiveSlots, got %d", got)
	}
}

func TestGatewayTCPFailoverAcrossLazyHandshakeDeadNode(t *testing.T) {
	sim := cloud.NewLocalSimProvider()
	defer sim.CloseAll()

	cfg := model.PoolConfig{
		Protocol:             model.ProtocolSS2022,
		MultiplexEnabled:     true, // Exercises sing-mux lazy NeedHandshake() path
		MultiplexMaxConns:    2,
		MultiplexMinStreams:  1,
		DefaultRoutingMode:   model.RoutePriority,
		MaxActiveConnPerNode: 100,
		MaxDialPerSecPerNode: 100,
		MaxUDPPPSPerNode:     500,
		DialTimeoutSec:       2,
		UDPTimeoutSec:        10,
	}
	obPool := gateway.NewOutboundPool(cfg)
	defer obPool.CloseAll()

	// Find an unused closed TCP port to simulate a freshly died/unreachable proxy node
	tmpLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve closed port: %v", err)
	}
	closedPort := tmpLn.Addr().(*net.TCPAddr).Port
	_ = tmpLn.Close()

	// Priority 0 (selected FIRST): unreachable node with StatusActive
	deadNode := model.Node{
		ID:         "nd-dead-prio0",
		Name:       "dead-prio0",
		Provider:   model.ProviderLocalSim,
		Region:     "cn-hangzhou",
		PublicIP:   "198.51.100.99",
		DialHost:   "127.0.0.1",
		ListenPort: closedPort,
		Protocol:   cfg.Protocol,
		Credential: crypto.GenerateSS2022PSK(),
		Status:     model.StatusActive,
		Priority:   0,
	}
	if err := obPool.AddOrReplace(deadNode); err != nil {
		t.Fatalf("add dead slot: %v", err)
	}

	// Priority 1 (fallback): healthy local-sim node
	acc := model.CloudAccount{ID: "acc-sim", Provider: model.ProviderLocalSim, Regions: []string{"cn-shanghai"}, Enabled: true}
	cred := crypto.GenerateSS2022PSK()
	res, err := sim.CreateInstance(context.Background(), cloud.ProvisionRequest{
		Account:       acc,
		NodeName:      "sim-healthy-prio1",
		Region:        "cn-shanghai",
		Protocol:      cfg.Protocol,
		ListenPort:    crypto.RandomHighPort(),
		Credential:    cred,
		Multiplex:     cfg.MultiplexEnabled,
		AutoReleaseAt: time.Now().Add(time.Hour),
	})
	if err != nil {
		t.Fatalf("create healthy sim node: %v", err)
	}
	healthyNode := model.Node{
		ID:         "nd-healthy-prio1",
		Name:       "healthy-prio1",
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
		Priority:   1,
	}
	if err := obPool.AddOrReplace(healthyNode); err != nil {
		t.Fatalf("add healthy slot: %v", err)
	}

	gw := gateway.NewMixedGateway(obPool, cfg)
	if err := gw.Start("127.0.0.1:0"); err != nil {
		t.Fatalf("start gateway: %v", err)
	}
	defer gw.Close()

	httpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("FAILOVER-OK"))
	}))
	defer httpSrv.Close()

	httpsSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("FAILOVER-TLS-OK"))
	}))
	defer httpsSrv.Close()

	proxyURL, _ := url.Parse("http://priority@" + gw.ListenAddr())
	cl := &http.Client{
		Timeout: 5 * time.Second,
		Transport: &http.Transport{
			Proxy:             http.ProxyURL(proxyURL),
			TLSClientConfig:   &tls.Config{InsecureSkipVerify: true},
			DisableKeepAlives: true,
		},
	}

	// Both plain HTTP and HTTPS CONNECT must transparently failover from dead priority-0 node to healthy priority-1 node
	for i := 0; i < 3; i++ {
		resp, err := cl.Get(httpSrv.URL)
		if err != nil {
			t.Fatalf("HTTP failover request %d failed: %v", i, err)
		}
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if string(body) != "FAILOVER-OK" {
			t.Fatalf("unexpected HTTP body: %q", string(body))
		}

		tresp, err := cl.Get(httpsSrv.URL)
		if err != nil {
			t.Fatalf("HTTPS CONNECT failover request %d failed: %v", i, err)
		}
		tbody, _ := io.ReadAll(tresp.Body)
		_ = tresp.Body.Close()
		if string(tbody) != "FAILOVER-TLS-OK" {
			t.Fatalf("unexpected HTTPS body: %q", string(tbody))
		}
	}
}
