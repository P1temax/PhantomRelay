package api

import (
	"net"
	"testing"
)

func TestBuildSocks5RequestIPv4IPv6AndDomain(t *testing.T) {
	// IPv4 -> ATYP=0x01 (4 + 4 + 2 = 10 bytes)
	req4 := buildSocks5Request(0x01, "1.2.3.4", 443)
	if len(req4) != 10 || req4[3] != 0x01 || !net.IP(req4[4:8]).Equal(net.ParseIP("1.2.3.4")) {
		t.Fatalf("unexpected IPv4 socks5 request: %x", req4)
	}

	// IPv6 -> ATYP=0x04 (4 + 16 + 2 = 22 bytes)
	req6 := buildSocks5Request(0x01, "2409:8a1e:1234:5678::1", 443)
	if len(req6) != 22 || req6[3] != 0x04 || !net.IP(req6[4:20]).Equal(net.ParseIP("2409:8a1e:1234:5678::1")) {
		t.Fatalf("unexpected IPv6 socks5 request: %x", req6)
	}
	if req6[20] != 0x01 || req6[21] != 0xbb {
		t.Fatalf("unexpected port bytes for 443: %x", req6[20:22])
	}

	// Domain -> ATYP=0x03
	reqDom := buildSocks5Request(0x01, "example.com", 80)
	if reqDom[3] != 0x03 || reqDom[4] != byte(len("example.com")) {
		t.Fatalf("unexpected domain socks5 request: %x", reqDom)
	}
}
