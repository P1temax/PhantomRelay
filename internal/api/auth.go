package api

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/scrypt"

	"phantomrelay/internal/store"
)

const (
	UIPasswordFilename    = "ui_password.txt"
	SettingUIPasswordHash = "ui_password_hash"

	AuthModeEphemeral = "ephemeral" // auto-generated per startup in <dataDir>/ui_password.txt
	AuthModeFixed     = "fixed"     // user-defined persistent scrypt hash in SQLite
	AuthModeOverride  = "override"  // overridden by CLI --ui-password or PHANTOMRELAY_UI_PASSWORD env

	minPasswordLen     = 6
	maxFailedAttempts  = 5
	lockoutDuration    = 5 * time.Minute
	sessionTTL         = 24 * time.Hour
	readableCharset    = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789" // 32 unambiguous chars (power of 2 -> zero modulo bias)
)

// GenerateReadablePassword returns a cryptographically random 16-char grouped
// password (XXXX-XXXX-XXXX-XXXX, 80 bits of entropy) using an unambiguous charset.
func GenerateReadablePassword() (string, error) {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	var b strings.Builder
	b.Grow(19)
	for i, v := range buf {
		if i > 0 && i%4 == 0 {
			b.WriteByte('-')
		}
		b.WriteByte(readableCharset[int(v)%len(readableCharset)])
	}
	return b.String(), nil
}

// HashPassword derives a salted scrypt hash string suitable for SQLite storage.
func HashPassword(plain string) (string, error) {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	const n, r, p, keyLen = 32768, 8, 1, 32
	dk, err := scrypt.Key([]byte(plain), salt, n, r, p, keyLen)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("scrypt$%d$%d$%d$%s$%s", n, r, p, hex.EncodeToString(salt), hex.EncodeToString(dk)), nil
}

// VerifyPasswordHash checks plain against an encoded scrypt hash in constant time.
func VerifyPasswordHash(plain, encoded string) bool {
	parts := strings.Split(encoded, "$")
	if len(parts) != 6 || parts[0] != "scrypt" {
		return false
	}
	n, err1 := strconv.Atoi(parts[1])
	r, err2 := strconv.Atoi(parts[2])
	p, err3 := strconv.Atoi(parts[3])
	salt, err4 := hex.DecodeString(parts[4])
	want, err5 := hex.DecodeString(parts[5])
	if err1 != nil || err2 != nil || err3 != nil || err4 != nil || err5 != nil || len(want) == 0 {
		return false
	}
	got, err := scrypt.Key([]byte(plain), salt, n, r, p, len(want))
	if err != nil {
		return false
	}
	return subtle.ConstantTimeCompare(got, want) == 1
}

// SetFixedPasswordInStore is used by CLI `--set-ui-password` for offline/background password recovery.
func SetFixedPasswordInStore(st *store.Store, dataDir, newPassword string) error {
	pw := strings.TrimSpace(newPassword)
	if len(pw) < minPasswordLen {
		return fmt.Errorf("密码长度至少需要 %d 位", minPasswordLen)
	}
	hash, err := HashPassword(pw)
	if err != nil {
		return err
	}
	if err := st.SetSetting(SettingUIPasswordHash, hash); err != nil {
		return err
	}
	if dataDir != "" {
		_ = os.Remove(filepath.Join(dataDir, UIPasswordFilename))
	}
	return nil
}

// ResetPasswordInStore is used by CLI `--reset-ui-password` to clear a forgotten fixed password
// and revert back to auto-generated startup passwords written to <dataDir>/ui_password.txt.
func ResetPasswordInStore(st *store.Store, dataDir string) error {
	if err := st.DeleteSetting(SettingUIPasswordHash); err != nil {
		return err
	}
	if dataDir != "" {
		_ = os.Remove(filepath.Join(dataDir, UIPasswordFilename))
	}
	return nil
}

type AuthStatus struct {
	Enabled          bool   `json:"enabled"`
	Authenticated    bool   `json:"authenticated"`
	Mode             string `json:"mode"` // ephemeral, fixed, override
	PasswordFileHint string `json:"password_file_hint,omitempty"`
	CanChange        bool   `json:"can_change"`
}

type failedAttemptState struct {
	count       int
	lockedUntil time.Time
}

// AuthManager handles console password verification, ephemeral password file lifecycle,
// in-memory session tokens, per-IP brute-force protection, and Tauri internal token exemption.
type AuthManager struct {
	store         *store.Store
	dataDir       string
	passwordFile  string
	internalToken string

	mu            sync.RWMutex
	mode          string
	activeHash    string
	startupPlain  string // only populated during ephemeral mode for startup banner display
	sessions      map[string]time.Time
	failedByIP    map[string]*failedAttemptState
}

func NewAuthManager(st *store.Store, dataDir, overridePassword, internalToken string) (*AuthManager, error) {
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, fmt.Errorf("create data dir: %w", err)
	}
	pwFile := filepath.Join(dataDir, UIPasswordFilename)
	m := &AuthManager{
		store:         st,
		dataDir:       dataDir,
		passwordFile:  pwFile,
		internalToken: strings.TrimSpace(internalToken),
		sessions:      make(map[string]time.Time),
		failedByIP:    make(map[string]*failedAttemptState),
	}

	// Priority 1: Explicit CLI / ENV override
	if ov := strings.TrimSpace(overridePassword); ov != "" {
		hash, err := HashPassword(ov)
		if err != nil {
			return nil, err
		}
		m.mode = AuthModeOverride
		m.activeHash = hash
		_ = os.Remove(pwFile)
		return m, nil
	}

	// Priority 2: User-defined persistent fixed password in SQLite
	if storedHash, err := st.GetSetting(SettingUIPasswordHash); err == nil && strings.TrimSpace(storedHash) != "" {
		m.mode = AuthModeFixed
		m.activeHash = strings.TrimSpace(storedHash)
		_ = os.Remove(pwFile)
		return m, nil
	}

	// Priority 3: Unified ephemeral startup password written to <dataDir>/ui_password.txt (0600)
	if _, err := m.rotateEphemeralLocked(); err != nil {
		return nil, err
	}
	return m, nil
}

func (m *AuthManager) rotateEphemeralLocked() (string, error) {
	plain, err := GenerateReadablePassword()
	if err != nil {
		return "", fmt.Errorf("generate startup password: %w", err)
	}
	hash, err := HashPassword(plain)
	if err != nil {
		return "", fmt.Errorf("hash startup password: %w", err)
	}
	if err := os.WriteFile(m.passwordFile, []byte(plain+"\n"), 0o600); err != nil {
		return "", fmt.Errorf("write %s: %w", m.passwordFile, err)
	}
	m.mode = AuthModeEphemeral
	m.activeHash = hash
	m.startupPlain = plain
	return plain, nil
}

// Cleanup removes the ephemeral startup password file on graceful exit so stale passwords never linger.
func (m *AuthManager) Cleanup() {
	if m == nil {
		return
	}
	m.mu.RLock()
	isEphemeral := m.mode == AuthModeEphemeral
	pwFile := m.passwordFile
	m.mu.RUnlock()
	if isEphemeral && pwFile != "" {
		_ = os.Remove(pwFile)
	}
}

func (m *AuthManager) StartupBannerInfo() (mode, plain, filePath string) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.mode, m.startupPlain, m.passwordFile
}

func (m *AuthManager) Status(authenticated bool) AuthStatus {
	m.mu.RLock()
	defer m.mu.RUnlock()
	st := AuthStatus{
		Enabled:       true,
		Authenticated: authenticated,
		Mode:          m.mode,
		CanChange:     m.mode != AuthModeOverride,
	}
	if m.mode == AuthModeEphemeral {
		st.PasswordFileHint = m.passwordFile
	}
	return st
}

// IsInternalRequest returns true only for loopback requests bearing the exact process-internal token
// injected by the Tauri desktop shell (used for quit active-VM checks, emergency destroy, and shutdown).
func (m *AuthManager) IsInternalRequest(r *http.Request) bool {
	if m == nil || m.internalToken == "" {
		return false
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	if ip == nil || !ip.IsLoopback() {
		return false
	}
	got := strings.TrimSpace(r.Header.Get("X-Internal-Token"))
	if got == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(got), []byte(m.internalToken)) == 1
}

func extractRequestToken(r *http.Request) string {
	auth := strings.TrimSpace(r.Header.Get("Authorization"))
	if len(auth) > 7 && strings.EqualFold(auth[:7], "Bearer ") {
		return strings.TrimSpace(auth[7:])
	}
	// WebSocket handshakes pass token via query param
	if q := strings.TrimSpace(r.URL.Query().Get("token")); q != "" {
		return q
	}
	return ""
}

func (m *AuthManager) ValidateRequest(r *http.Request) bool {
	if m == nil {
		return true
	}
	if m.IsInternalRequest(r) {
		return true
	}
	tok := extractRequestToken(r)
	if tok == "" {
		return false
	}
	now := time.Now()
	m.mu.Lock()
	defer m.mu.Unlock()
	exp, ok := m.sessions[tok]
	if !ok {
		return false
	}
	if now.After(exp) {
		delete(m.sessions, tok)
		return false
	}
	// Sliding expiration
	m.sessions[tok] = now.Add(sessionTTL)
	return true
}

func clientIPFromRequest(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// Login verifies password against the active scrypt hash with per-IP brute-force protection.
// Returns (token, retryAfterSec, err).
func (m *AuthManager) Login(clientIP, password string) (string, int, error) {
	now := time.Now()
	m.mu.Lock()
	st := m.failedByIP[clientIP]
	if st != nil && now.Before(st.lockedUntil) {
		retrySec := int(time.Until(st.lockedUntil).Seconds()) + 1
		m.mu.Unlock()
		return "", retrySec, fmt.Errorf("密码尝试次数过多，请 %d 秒后重试", retrySec)
	}
	hash := m.activeHash
	m.mu.Unlock()

	ok := VerifyPasswordHash(strings.TrimSpace(password), hash)

	m.mu.Lock()
	defer m.mu.Unlock()
	if !ok {
		st = m.failedByIP[clientIP]
		if st == nil {
			st = &failedAttemptState{}
			m.failedByIP[clientIP] = st
		}
		st.count++
		if st.count >= maxFailedAttempts {
			st.lockedUntil = time.Now().Add(lockoutDuration)
			st.count = 0
			retrySec := int(lockoutDuration.Seconds())
			return "", retrySec, fmt.Errorf("连续输错 %d 次，已暂时锁定 %d 分钟", maxFailedAttempts, int(lockoutDuration.Minutes()))
		}
		rem := maxFailedAttempts - st.count
		return "", 0, fmt.Errorf("密码错误（剩余 %d 次尝试机会）", rem)
	}

	// Success: reset failure counter & issue 256-bit random session token
	delete(m.failedByIP, clientIP)
	tokBytes := make([]byte, 32)
	if _, err := rand.Read(tokBytes); err != nil {
		return "", 0, err
	}
	tok := hex.EncodeToString(tokBytes)
	m.sessions[tok] = time.Now().Add(sessionTTL)
	return tok, 0, nil
}

func (m *AuthManager) Logout(r *http.Request) {
	tok := extractRequestToken(r)
	if tok == "" {
		return
	}
	m.mu.Lock()
	delete(m.sessions, tok)
	m.mu.Unlock()
}

// SetFixedPassword verifies currentPassword, persists a new scrypt hash in SQLite,
// deletes the plaintext ui_password.txt file, and revokes all other sessions.
func (m *AuthManager) SetFixedPassword(currentPassword, newPassword, keepToken string) error {
	m.mu.RLock()
	mode := m.mode
	curHash := m.activeHash
	m.mu.RUnlock()

	if mode == AuthModeOverride {
		return fmt.Errorf("当前密码由启动参数/环境变量锁定，无法在控制台修改")
	}
	if !VerifyPasswordHash(strings.TrimSpace(currentPassword), curHash) {
		return fmt.Errorf("当前密码不正确")
	}
	pw := strings.TrimSpace(newPassword)
	if len(pw) < minPasswordLen {
		return fmt.Errorf("新密码长度至少需要 %d 位", minPasswordLen)
	}
	newHash, err := HashPassword(pw)
	if err != nil {
		return err
	}
	if err := m.store.SetSetting(SettingUIPasswordHash, newHash); err != nil {
		return err
	}

	m.mu.Lock()
	m.mode = AuthModeFixed
	m.activeHash = newHash
	m.startupPlain = ""
	_ = os.Remove(m.passwordFile)
	for tok := range m.sessions {
		if tok != keepToken {
			delete(m.sessions, tok)
		}
	}
	m.mu.Unlock()
	return nil
}

// SwitchToEphemeral verifies currentPassword, deletes the persisted fixed password hash,
// generates a fresh random startup password in <dataDir>/ui_password.txt, and revokes other sessions.
func (m *AuthManager) SwitchToEphemeral(currentPassword, keepToken string) (newPlain string, err error) {
	m.mu.RLock()
	mode := m.mode
	curHash := m.activeHash
	m.mu.RUnlock()

	if mode == AuthModeOverride {
		return "", fmt.Errorf("当前密码由启动参数/环境变量锁定，无法在控制台修改")
	}
	if !VerifyPasswordHash(strings.TrimSpace(currentPassword), curHash) {
		return "", fmt.Errorf("当前密码不正确")
	}
	if err := m.store.DeleteSetting(SettingUIPasswordHash); err != nil {
		return "", err
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	plain, err := m.rotateEphemeralLocked()
	if err != nil {
		return "", err
	}
	for tok := range m.sessions {
		if tok != keepToken {
			delete(m.sessions, tok)
		}
	}
	return plain, nil
}
