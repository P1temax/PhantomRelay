package crypto

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestKeyManagerEncryptDecryptAndPermissions(t *testing.T) {
	t.Setenv("PHANTOMRELAY_MASTER_KEY", "")
	dir := t.TempDir()

	km1, err := NewKeyManager(dir)
	if err != nil {
		t.Fatalf("NewKeyManager failed: %v", err)
	}

	// Verify master.key persisted with restrictive permissions on Unix
	keyPath := filepath.Join(dir, "master.key")
	info, err := os.Stat(keyPath)
	if err != nil {
		t.Fatalf("stat master.key: %v", err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("expected master.key mode 0600, got %o", info.Mode().Perm())
	}

	// Round-trip & random nonce uniqueness
	plain := "super-secret-cloud-key-12345"
	c1, err := km1.Encrypt(plain)
	if err != nil {
		t.Fatalf("Encrypt 1: %v", err)
	}
	c2, err := km1.Encrypt(plain)
	if err != nil {
		t.Fatalf("Encrypt 2: %v", err)
	}
	if !strings.HasPrefix(c1, "enc:v1:") || c1 == c2 {
		t.Fatalf("expected enc:v1 prefix and unique nonces, got c1=%q c2=%q", c1, c2)
	}

	// Reload from disk with a new KeyManager instance
	kmReload, err := NewKeyManager(dir)
	if err != nil {
		t.Fatalf("reload KeyManager: %v", err)
	}
	dec, err := kmReload.Decrypt(c1)
	if err != nil || dec != plain {
		t.Fatalf("Decrypt after reload failed: err=%v dec=%q", err, dec)
	}

	// Different master key must fail to decrypt
	otherKM, err := NewKeyManager(t.TempDir())
	if err != nil {
		t.Fatalf("other KeyManager: %v", err)
	}
	if _, err := otherKM.Decrypt(c1); err == nil {
		t.Fatalf("expected decryption with wrong master key to fail")
	}

	// Tampered ciphertext must fail GCM authentication
	tampered := c1[:len(c1)-2] + "AA"
	if tampered == c1 {
		tampered = c1[:len(c1)-2] + "BB"
	}
	if _, err := km1.Decrypt(tampered); err == nil {
		t.Fatalf("expected tampered ciphertext to fail GCM authentication")
	}

	// Empty string & legacy unencrypted passthrough
	if out, err := km1.Encrypt(""); err != nil || out != "" {
		t.Fatalf("expected empty encrypt -> empty, got err=%v out=%q", err, out)
	}
	if out, err := km1.Decrypt("legacy-plaintext"); err != nil || out != "legacy-plaintext" {
		t.Fatalf("expected legacy plaintext passthrough, got err=%v out=%q", err, out)
	}
}

func TestKeyManagerEnvMasterKeyAndGenerators(t *testing.T) {
	rawKey := make([]byte, 32)
	for i := range rawKey {
		rawKey[i] = byte(i + 1)
	}
	t.Setenv("PHANTOMRELAY_MASTER_KEY", base64.StdEncoding.EncodeToString(rawKey))

	km, err := NewKeyManager(t.TempDir())
	if err != nil {
		t.Fatalf("NewKeyManager with env key: %v", err)
	}
	ct, err := km.Encrypt("env-secret")
	if err != nil {
		t.Fatalf("encrypt: %v", err)
	}
	pt, err := km.Decrypt(ct)
	if err != nil || pt != "env-secret" {
		t.Fatalf("decrypt: err=%v pt=%q", err, pt)
	}

	psk := GenerateSS2022PSK()
	rawPSK, err := base64.StdEncoding.DecodeString(psk)
	if err != nil || len(rawPSK) != 16 {
		t.Fatalf("expected 16-byte base64 SS-2022 PSK, got %q (len=%d err=%v)", psk, len(rawPSK), err)
	}
	if u := GenerateUUID(); len(u) != 36 {
		t.Fatalf("unexpected UUID %q", u)
	}
	if tok := GenerateRandomToken(12); len(tok) != 24 {
		t.Fatalf("expected 24 hex chars, got %q", tok)
	}
	for i := 0; i < 50; i++ {
		p := RandomHighPort()
		if p < 20000 || p >= 58000 {
			t.Fatalf("RandomHighPort out of range [20000,58000): %d", p)
		}
	}
}
