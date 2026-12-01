package gateway

import (
	"bytes"
	"encoding/binary"
	"io"
	"strings"
)

type SniffResult struct {
	Protocol   string // tls, http, ssh, tcp
	SNI        string
	HTTPMethod string
	HTTPPath   string
	UserAgent  string
}

// sniffingReader peeks the first chunk flowing from client -> remote to extract
// TLS ClientHello SNI, HTTP request metadata, or SSH banners without consuming
// or altering any forwarded bytes.
type sniffingReader struct {
	r       io.Reader
	buf     []byte
	sniffed bool
	onSniff func(SniffResult)
}

func newSniffingReader(r io.Reader, onSniff func(SniffResult)) *sniffingReader {
	return &sniffingReader{
		r:       r,
		onSniff: onSniff,
	}
}

func (s *sniffingReader) Read(p []byte) (int, error) {
	n, err := s.r.Read(p)
	if n > 0 && !s.sniffed {
		remain := 1024 - len(s.buf)
		if remain > 0 {
			take := n
			if take > remain {
				take = remain
			}
			s.buf = append(s.buf, p[:take]...)
		}
		res := SniffFirstPacket(s.buf)
		if res.Protocol != "" || len(s.buf) >= 256 {
			s.sniffed = true
			if s.onSniff != nil && res.Protocol != "" {
				s.onSniff(res)
			}
		}
	}
	return n, err
}

// SniffFirstPacket inspects an initial TCP client payload for TLS SNI, HTTP, or SSH.
func SniffFirstPacket(data []byte) SniffResult {
	if len(data) < 4 {
		return SniffResult{}
	}

	// 1. TLS ClientHello (ContentType=0x16 Handshake, Version=0x03 0x01..0x04)
	if data[0] == 0x16 && data[1] == 0x03 && data[2] <= 0x04 {
		if sni := extractTLSSNI(data); sni != "" {
			return SniffResult{Protocol: "tls", SNI: sni}
		}
		return SniffResult{Protocol: "tls"}
	}

	// 2. SSH client identification
	if bytes.HasPrefix(data, []byte("SSH-")) {
		return SniffResult{Protocol: "ssh"}
	}

	// 3. Plain HTTP request line
	for _, m := range []string{"GET ", "POST ", "PUT ", "DELETE ", "HEAD ", "OPTIONS ", "PATCH "} {
		if bytes.HasPrefix(data, []byte(m)) {
			res := SniffResult{Protocol: "http", HTTPMethod: strings.TrimSpace(m)}
			text := string(data)
			lines := strings.Split(text, "\r\n")
			if len(lines) > 0 {
				parts := strings.SplitN(lines[0], " ", 3)
				if len(parts) >= 2 {
					res.HTTPPath = parts[1]
				}
			}
			for _, line := range lines[1:] {
				lower := strings.ToLower(line)
				if strings.HasPrefix(lower, "host:") && res.SNI == "" {
					res.SNI = strings.TrimSpace(line[5:])
				} else if strings.HasPrefix(lower, "user-agent:") {
					res.UserAgent = strings.TrimSpace(line[11:])
				}
			}
			return res
		}
	}

	return SniffResult{Protocol: "tcp"}
}

// extractTLSSNI parses a TLS ClientHello record to pull out Extension 0x0000 (server_name).
func extractTLSSNI(data []byte) string {
	// Record header: 5 bytes
	if len(data) < 5+4+2+32+1 {
		return ""
	}
	// Handshake type must be ClientHello (0x01)
	if data[5] != 0x01 {
		return ""
	}
	pos := 5 + 4 + 2 + 32 // skip record header(5), handshake header(4), version(2), random(32)
	if pos >= len(data) {
		return ""
	}
	// Session ID
	sessLen := int(data[pos])
	pos += 1 + sessLen
	if pos+2 > len(data) {
		return ""
	}
	// Cipher Suites
	cipherLen := int(binary.BigEndian.Uint16(data[pos : pos+2]))
	pos += 2 + cipherLen
	if pos+1 > len(data) {
		return ""
	}
	// Compression Methods
	compLen := int(data[pos])
	pos += 1 + compLen
	if pos+2 > len(data) {
		return ""
	}
	// Extensions total length
	extTotalLen := int(binary.BigEndian.Uint16(data[pos : pos+2]))
	pos += 2
	end := pos + extTotalLen
	if end > len(data) {
		end = len(data)
	}

	for pos+4 <= end {
		extType := binary.BigEndian.Uint16(data[pos : pos+2])
		extLen := int(binary.BigEndian.Uint16(data[pos+2 : pos+4]))
		pos += 4
		if pos+extLen > end {
			break
		}
		if extType == 0x0000 && extLen >= 5 { // server_name extension
			// Server Name List length (2) + Name Type (1, 0x00=host_name) + Name Length (2)
			if data[pos+2] == 0x00 {
				nameLen := int(binary.BigEndian.Uint16(data[pos+3 : pos+5]))
				if pos+5+nameLen <= pos+extLen {
					return string(data[pos+5 : pos+5+nameLen])
				}
			}
		}
		pos += extLen
	}
	return ""
}
