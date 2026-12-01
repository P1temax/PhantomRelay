package crypto

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"strings"

	"github.com/google/uuid"
)

// KeyManager encrypts and decrypts sensitive cloud credentials using AES-256-GCM.
type KeyManager struct {
	key []byte
}

func NewKeyManager(dataDir string) (*KeyManager, error) {
	if envKey := strings.TrimSpace(os.Getenv("PHANTOMRELAY_MASTER_KEY")); envKey != "" {
		raw, err := base64.StdEncoding.DecodeString(envKey)
		if err == nil && len(raw) == 32 {
			return &KeyManager{key: raw}, nil
		}
		if len(envKey) >= 32 {
			return &KeyManager{key: []byte(envKey[:32])}, nil
		}
	}

	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, fmt.Errorf("mkdir data dir: %w", err)
	}
	keyPath := filepath.Join(dataDir, "master.key")
	if raw, err := os.ReadFile(keyPath); err == nil {
		decoded, decErr := base64.StdEncoding.DecodeString(strings.TrimSpace(string(raw)))
		if decErr == nil && len(decoded) == 32 {
			return &KeyManager{key: decoded}, nil
		}
	}

	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, fmt.Errorf("generate master key: %w", err)
	}
	encoded := base64.StdEncoding.EncodeToString(key)
	if err := os.WriteFile(keyPath, []byte(encoded+"\n"), 0o600); err != nil {
		return nil, fmt.Errorf("write master key: %w", err)
	}
	return &KeyManager{key: key}, nil
}

func (km *KeyManager) Encrypt(plaintext string) (string, error) {
	if plaintext == "" {
		return "", nil
	}
	block, err := aes.NewCipher(km.key)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	ciphertext := gcm.Seal(nonce, nonce, []byte(plaintext), nil)
	return "enc:v1:" + base64.StdEncoding.EncodeToString(ciphertext), nil
}

func (km *KeyManager) Decrypt(encoded string) (string, error) {
	if encoded == "" {
		return "", nil
	}
	if !strings.HasPrefix(encoded, "enc:v1:") {
		return encoded, nil
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(encoded, "enc:v1:"))
	if err != nil {
		return "", err
	}
	block, err := aes.NewCipher(km.key)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	if len(raw) < gcm.NonceSize() {
		return "", errors.New("ciphertext too short")
	}
	nonce := raw[:gcm.NonceSize()]
	plaintext, err := gcm.Open(nil, nonce, raw[gcm.NonceSize():], nil)
	if err != nil {
		return "", err
	}
	return string(plaintext), nil
}

// GenerateSS2022PSK generates a 16-byte Base64 PSK for 2022-blake3-aes-128-gcm.
func GenerateSS2022PSK() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return base64.StdEncoding.EncodeToString(b)
}

// GenerateUUID generates a random UUID v4 for VLESS credentials.
func GenerateUUID() string {
	return uuid.NewString()
}

// GenerateRandomToken generates a URL-safe hex token.
func GenerateRandomToken(nBytes int) string {
	b := make([]byte, nBytes)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// RandomHighPort picks a cryptographically random port in [20000, 58000].
func RandomHighPort() int {
	n, err := rand.Int(rand.Reader, big.NewInt(38000))
	if err != nil {
		return 34567
	}
	return 20000 + int(n.Int64())
}
