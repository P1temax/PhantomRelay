package cloud

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"net/netip"
	"sync"
	"time"

	box "github.com/sagernet/sing-box"
	C "github.com/sagernet/sing-box/constant"
	"github.com/sagernet/sing-box/option"

	"phantomrelay/internal/model"
)

type simInstance struct {
	id         string
	eipID      string
	publicIP   string
	region     string
	listenPort int
	protocol   model.ProtocolType
	credential string
	multiplex  bool
	expireAt   time.Time
	poolName   string
	sb         *box.Box
}

// LocalSimProvider spins up authentic in-process sing-box server instances on
// 127.0.0.1:<ephemeral_port> so users and tests can exercise real SS-2022/VLESS/Trojan/Hysteria2
// tunnels, HTTP/SOCKS5 TCP+UDP forwarding, EIP swaps, and Reconciler/Reaper lifecycles at zero cloud cost.
type LocalSimProvider struct {
	mu        sync.Mutex
	instances map[string]*simInstance
	certPEM   string
	keyPEM    string
}

func NewLocalSimProvider() *LocalSimProvider {
	cert, key := generateEphemeralSelfSignedCert()
	return &LocalSimProvider{
		instances: make(map[string]*simInstance),
		certPEM:   cert,
		keyPEM:    key,
	}
}

func (p *LocalSimProvider) Type() model.ProviderType {
	return model.ProviderLocalSim
}

func (p *LocalSimProvider) CreateInstance(ctx context.Context, req ProvisionRequest) (*ProvisionResult, error) {
	// Realistic short boot latency simulation
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(450 * time.Millisecond):
	}

	region := req.Region
	if region == "" && len(req.Account.Regions) > 0 {
		region = req.Account.Regions[0]
	}
	if region == "" {
		region = "cn-hangzhou"
	}

	port, err := pickFreePort()
	if err != nil {
		return nil, err
	}

	sb, err := p.startSingBoxServer(req.Protocol, port, req.Credential, req.Multiplex)
	if err != nil {
		return nil, fmt.Errorf("start local-sim sing-box server (%s): %w", req.Protocol, err)
	}

	instID := fmt.Sprintf("i-sim-%x", randomBytes(4))
	eipID := fmt.Sprintf("eip-sim-%x", randomBytes(4))
	pubIP := fakeChineseCloudIP(region)

	p.mu.Lock()
	p.instances[instID] = &simInstance{
		id:         instID,
		eipID:      eipID,
		publicIP:   pubIP,
		region:     region,
		listenPort: port,
		protocol:   req.Protocol,
		credential: req.Credential,
		multiplex:  req.Multiplex,
		expireAt:   req.AutoReleaseAt,
		poolName:   req.PoolName,
		sb:         sb,
	}
	p.mu.Unlock()

	return &ProvisionResult{
		InstanceID:      instID,
		EIPAllocationID: eipID,
		PublicIP:        pubIP,
		DialHost:        "127.0.0.1",
		ListenPort:      port,
		Region:          region,
		IsSpot:          req.Account.SpotEnabled,
	}, nil
}

func (p *LocalSimProvider) DestroyInstance(ctx context.Context, acc model.CloudAccount, region, instanceID, eipID string) error {
	p.mu.Lock()
	inst, ok := p.instances[instanceID]
	if ok {
		delete(p.instances, instanceID)
	}
	p.mu.Unlock()

	if ok && inst.sb != nil {
		_ = inst.sb.Close()
	}
	return nil
}

func (p *LocalSimProvider) SwapEIP(ctx context.Context, acc model.CloudAccount, node model.Node) (string, string, int, error) {
	p.mu.Lock()
	inst, ok := p.instances[node.InstanceID]
	p.mu.Unlock()
	if !ok {
		return "", "", 0, fmt.Errorf("sim instance %s not found", node.InstanceID)
	}

	newPort, err := pickFreePort()
	if err != nil {
		return "", "", 0, err
	}
	newBox, err := p.startSingBoxServer(inst.protocol, newPort, inst.credential, inst.multiplex)
	if err != nil {
		return "", "", 0, err
	}

	oldBox := inst.sb
	newIP := fakeChineseCloudIP(inst.region)
	newEIPID := fmt.Sprintf("eip-sim-%x", randomBytes(4))

	p.mu.Lock()
	inst.publicIP = newIP
	inst.eipID = newEIPID
	inst.listenPort = newPort
	inst.sb = newBox
	p.mu.Unlock()

	if oldBox != nil {
		go func() {
			time.Sleep(1500 * time.Millisecond)
			_ = oldBox.Close()
		}()
	}

	return newIP, newEIPID, newPort, nil
}

func (p *LocalSimProvider) RenewLease(ctx context.Context, acc model.CloudAccount, region, instanceID string, newReleaseAt time.Time) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if inst, ok := p.instances[instanceID]; ok {
		inst.expireAt = newReleaseAt
	}
	return nil
}

func (p *LocalSimProvider) SyncSecurityGroup(ctx context.Context, acc model.CloudAccount, region, oldIP, newIP string) error {
	return nil
}

func (p *LocalSimProvider) ListManagedInstances(ctx context.Context, acc model.CloudAccount) ([]ManagedInstance, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]ManagedInstance, 0, len(p.instances))
	for _, inst := range p.instances {
		out = append(out, ManagedInstance{
			InstanceID: inst.id,
			EIPID:      inst.eipID,
			PublicIP:   inst.publicIP,
			Region:     inst.region,
			Status:     "Running",
			ExpireAt:   inst.expireAt,
			PoolName:   inst.poolName,
		})
	}
	return out, nil
}

func (p *LocalSimProvider) CloseAll() {
	p.mu.Lock()
	defer p.mu.Unlock()
	for id, inst := range p.instances {
		if inst.sb != nil {
			_ = inst.sb.Close()
		}
		delete(p.instances, id)
	}
}

func (p *LocalSimProvider) startSingBoxServer(proto model.ProtocolType, port int, cred string, mux bool) (*box.Box, error) {
	listenAddr := option.NewListenAddress(netip.MustParseAddr("127.0.0.1"))
	listenOpts := option.ListenOptions{
		Listen:     listenAddr,
		ListenPort: uint16(port),
	}
	var inMux *option.InboundMultiplexOptions
	if mux {
		inMux = &option.InboundMultiplexOptions{
			Enabled: true,
			Padding: true,
		}
	}
	tlsOpts := &option.InboundTLSOptions{
		Enabled:     true,
		Certificate: option.Listable[string]{p.certPEM},
		Key:         option.Listable[string]{p.keyPEM},
	}

	var inboundOpt option.Inbound
	switch proto {
	case model.ProtocolSS2022:
		inboundOpt = option.Inbound{
			Type: C.TypeShadowsocks,
			Tag:  "sim-in",
			ShadowsocksOptions: option.ShadowsocksInboundOptions{
				ListenOptions: listenOpts,
				Method:        "2022-blake3-aes-128-gcm",
				Password:      cred,
				Multiplex:     inMux,
			},
		}
	case model.ProtocolVLESSTLS:
		inboundOpt = option.Inbound{
			Type: C.TypeVLESS,
			Tag:  "sim-in",
			VLESSOptions: option.VLESSInboundOptions{
				ListenOptions: listenOpts,
				Users: []option.VLESSUser{
					{Name: "sim", UUID: cred},
				},
				InboundTLSOptionsContainer: option.InboundTLSOptionsContainer{TLS: tlsOpts},
				Multiplex:                  inMux,
			},
		}
	case model.ProtocolTrojanTLS:
		inboundOpt = option.Inbound{
			Type: C.TypeTrojan,
			Tag:  "sim-in",
			TrojanOptions: option.TrojanInboundOptions{
				ListenOptions: listenOpts,
				Users: []option.TrojanUser{
					{Name: "sim", Password: cred},
				},
				InboundTLSOptionsContainer: option.InboundTLSOptionsContainer{TLS: tlsOpts},
				Multiplex:                  inMux,
			},
		}
	case model.ProtocolHysteria2:
		inboundOpt = option.Inbound{
			Type: C.TypeHysteria2,
			Tag:  "sim-in",
			Hysteria2Options: option.Hysteria2InboundOptions{
				ListenOptions: listenOpts,
				Users: []option.Hysteria2User{
					{Name: "sim", Password: cred},
				},
				InboundTLSOptionsContainer: option.InboundTLSOptionsContainer{TLS: tlsOpts},
			},
		}
	default:
		return nil, fmt.Errorf("unsupported protocol: %s", proto)
	}

	instance, err := box.New(box.Options{
		Context: context.Background(),
		Options: option.Options{
			Log: &option.LogOptions{Disabled: true},
			Inbounds: []option.Inbound{
				inboundOpt,
			},
			Outbounds: []option.Outbound{
				{
					Type: C.TypeDirect,
					Tag:  "direct",
				},
			},
		},
	})
	if err != nil {
		return nil, err
	}
	if err := instance.Start(); err != nil {
		_ = instance.Close()
		return nil, err
	}
	return instance, nil
}

func pickFreePort() (int, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	port := l.Addr().(*net.TCPAddr).Port
	_ = l.Close()
	return port, nil
}

func randomBytes(n int) []byte {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return b
}

func fakeChineseCloudIP(region string) string {
	b := randomBytes(2)
	c := int(b[0])%240 + 10
	d := int(b[1])%240 + 10
	switch region {
	case "cn-hangzhou":
		return fmt.Sprintf("47.96.%d.%d", c, d)
	case "cn-shanghai":
		return fmt.Sprintf("124.221.%d.%d", c, d)
	case "cn-beijing":
		return fmt.Sprintf("119.3.%d.%d", c, d)
	case "cn-shenzhen":
		return fmt.Sprintf("120.79.%d.%d", c, d)
	default:
		return fmt.Sprintf("118.190.%d.%d", c, d)
	}
}

func generateEphemeralSelfSignedCert() (string, string) {
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return "", ""
	}
	tmpl := x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "phantomrelay.local"},
		NotBefore:    time.Now().Add(-1 * time.Hour),
		NotAfter:     time.Now().Add(30 * 24 * time.Hour),
		KeyUsage:     x509.KeyUsageKeyEncipherment | x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
		DNSNames:     []string{"localhost", "phantomrelay.local"},
	}
	der, err := x509.CreateCertificate(rand.Reader, &tmpl, &tmpl, &priv.PublicKey, priv)
	if err != nil {
		return "", ""
	}
	keyDER, err := x509.MarshalECPrivateKey(priv)
	if err != nil {
		return "", ""
	}
	certPEM := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
	keyPEM := string(pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}))
	return certPEM, keyPEM
}
