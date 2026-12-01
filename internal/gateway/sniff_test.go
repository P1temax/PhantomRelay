package gateway

import (
	"crypto/tls"
	"net"
	"testing"
)

func TestSniffFirstPacketTLSSNIAndHTTP(t *testing.T) {
	// Capture a real Go TLS ClientHello packet with SNI="audit.target.local"
	client, server := net.Pipe()
	done := make(chan []byte, 1)
	go func() {
		buf := make([]byte, 1024)
		n, _ := server.Read(buf)
		done <- buf[:n]
		_ = server.Close()
	}()
	go func() {
		tlsConn := tls.Client(client, &tls.Config{ServerName: "audit.target.local", InsecureSkipVerify: true})
		_ = tlsConn.Handshake()
		_ = client.Close()
	}()

	rawHello := <-done
	res := SniffFirstPacket(rawHello)
	if res.Protocol != "tls" || res.SNI != "audit.target.local" {
		t.Fatalf("expected tls SNI=audit.target.local, got %+v", res)
	}

	httpRaw := []byte("GET /admin/login?id=1 HTTP/1.1\r\nHost: 10.0.0.5:8080\r\nUser-Agent: Nuclei/3.2\r\n\r\n")
	hRes := SniffFirstPacket(httpRaw)
	if hRes.Protocol != "http" || hRes.HTTPMethod != "GET" || hRes.HTTPPath != "/admin/login?id=1" || hRes.UserAgent != "Nuclei/3.2" {
		t.Fatalf("unexpected HTTP sniff result: %+v", hRes)
	}

	sshRes := SniffFirstPacket([]byte("SSH-2.0-OpenSSH_9.6\r\n"))
	if sshRes.Protocol != "ssh" {
		t.Fatalf("expected ssh, got %+v", sshRes)
	}
}
