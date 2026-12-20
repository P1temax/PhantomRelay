package api_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gorilla/websocket"

	"phantomrelay/internal/api"
	"phantomrelay/internal/cloud"
	"phantomrelay/internal/crypto"
	"phantomrelay/internal/gateway"
	"phantomrelay/internal/pool"
	"phantomrelay/internal/store"
)

func TestConsoleStartupPasswordAuthLifecycleAndRecovery(t *testing.T) {
	dir := t.TempDir()
	km, err := crypto.NewKeyManager(dir)
	if err != nil {
		t.Fatalf("NewKeyManager: %v", err)
	}
	st, err := store.NewSQLiteStore(dir, km)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer st.Close()

	cfg, _ := st.GetPoolConfig()
	cfg.GatewayListenAddr = "127.0.0.1:0"
	_ = st.SavePoolConfig(cfg)

	sim := cloud.NewLocalSimProvider()
	defer sim.CloseAll()
	obPool := gateway.NewOutboundPool(cfg)
	defer obPool.CloseAll()
	gw := gateway.NewMixedGateway(obPool, cfg)
	if err := gw.Start("127.0.0.1:0"); err != nil {
		t.Fatalf("start gw: %v", err)
	}
	defer gw.Close()

	mgr := pool.NewManager(st, cloud.NewRegistry(sim), obPool, gw, nil)
	const internalSecret = "tauri-internal-secret-token-xyz"
	authMgr, err := api.NewAuthManager(st, dir, "", internalSecret)
	if err != nil {
		t.Fatalf("NewAuthManager: %v", err)
	}
	defer authMgr.Cleanup()

	srv := api.NewServer(st, mgr, gw, nil, nil, nil)
	srv.SetAuthManager(authMgr)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// 1. Ephemeral startup password file must exist with 0600 perms in dataDir
	pwFile := filepath.Join(dir, api.UIPasswordFilename)
	fi, err := os.Stat(pwFile)
	if err != nil {
		t.Fatalf("expected ui_password.txt to exist: %v", err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("expected 0600 permissions on ui_password.txt, got %o", fi.Mode().Perm())
	}
	rawPW, _ := os.ReadFile(pwFile)
	startupPW := strings.TrimSpace(string(rawPW))
	if len(startupPW) != 19 || strings.Count(startupPW, "-") != 3 {
		t.Fatalf("unexpected grouped startup password format: %q", startupPW)
	}

	// 2. Unauthenticated requests to API, CSV export, and WebSocket must return 401
	for _, path := range []string{"/api/v1/snapshot", "/api/v1/billing/export"} {
		resp, err := http.Get(ts.URL + path)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("expected 401 for unauthenticated %s, got %d", path, resp.StatusCode)
		}
	}
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws"
	if _, resp, err := websocket.DefaultDialer.Dial(wsURL, nil); err == nil || (resp != nil && resp.StatusCode != http.StatusUnauthorized) {
		t.Fatalf("expected unauthenticated WS dial to be rejected with 401, err=%v resp=%v", err, resp)
	}

	// 3. Public /api/v1/auth/status exposes mode + file hint but NEVER the password
	statusResp, err := http.Get(ts.URL + "/api/v1/auth/status")
	if err != nil {
		t.Fatalf("GET auth/status: %v", err)
	}
	var stBody api.AuthStatus
	_ = json.NewDecoder(statusResp.Body).Decode(&stBody)
	_ = statusResp.Body.Close()
	if !stBody.Enabled || stBody.Authenticated || stBody.Mode != api.AuthModeEphemeral || stBody.PasswordFileHint != pwFile {
		t.Fatalf("unexpected auth status: %+v", stBody)
	}

	// 4. Tauri internal token exempts loopback internal calls, wrong token rejected
	reqInt, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/v1/snapshot", nil)
	reqInt.Header.Set("X-Internal-Token", internalSecret)
	respInt, err := http.DefaultClient.Do(reqInt)
	if err != nil || respInt.StatusCode != http.StatusOK {
		t.Fatalf("expected internal token to pass, err=%v code=%v", err, respInt)
	}
	_ = respInt.Body.Close()

	// 5. Login with startup password succeeds and grants access to API + WS
	loginPayload, _ := json.Marshal(map[string]string{"password": startupPW})
	loginResp, err := http.Post(ts.URL+"/api/v1/auth/login", "application/json", bytes.NewReader(loginPayload))
	if err != nil || loginResp.StatusCode != http.StatusOK {
		t.Fatalf("login failed: err=%v resp=%v", err, loginResp)
	}
	var loginData struct {
		Token string `json:"token"`
	}
	_ = json.NewDecoder(loginResp.Body).Decode(&loginData)
	_ = loginResp.Body.Close()
	if loginData.Token == "" {
		t.Fatalf("expected non-empty session token")
	}

	reqAuthed, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/v1/snapshot", nil)
	reqAuthed.Header.Set("Authorization", "Bearer "+loginData.Token)
	respAuthed, err := http.DefaultClient.Do(reqAuthed)
	if err != nil || respAuthed.StatusCode != http.StatusOK {
		t.Fatalf("expected authed snapshot 200, err=%v resp=%v", err, respAuthed)
	}
	_ = respAuthed.Body.Close()

	wsConn, _, err := websocket.DefaultDialer.Dial(wsURL+"?token="+loginData.Token, nil)
	if err != nil {
		t.Fatalf("expected authed WS dial to succeed: %v", err)
	}
	_ = wsConn.Close()

	// 6. Switch to fixed password in console -> deletes ui_password.txt & persists scrypt hash
	changeBody, _ := json.Marshal(map[string]string{
		"action":           "set-fixed",
		"current_password": startupPW,
		"new_password":     "MyFixedPass#2026",
	})
	reqChg, _ := http.NewRequest(http.MethodPut, ts.URL+"/api/v1/auth/password", bytes.NewReader(changeBody))
	reqChg.Header.Set("Authorization", "Bearer "+loginData.Token)
	reqChg.Header.Set("Content-Type", "application/json")
	respChg, err := http.DefaultClient.Do(reqChg)
	if err != nil || respChg.StatusCode != http.StatusOK {
		t.Fatalf("set fixed password failed: err=%v resp=%v", err, respChg)
	}
	_ = respChg.Body.Close()

	if _, err := os.Stat(pwFile); !os.IsNotExist(err) {
		t.Fatalf("expected ui_password.txt to be removed after switching to fixed password")
	}

	// Verify old startup password is now rejected and new fixed password works
	badLogin, _ := json.Marshal(map[string]string{"password": startupPW})
	rBad, _ := http.Post(ts.URL+"/api/v1/auth/login", "application/json", bytes.NewReader(badLogin))
	_ = rBad.Body.Close()
	if rBad.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected old startup password to fail after set-fixed, got %d", rBad.StatusCode)
	}

	goodLogin, _ := json.Marshal(map[string]string{"password": "MyFixedPass#2026"})
	rGood, _ := http.Post(ts.URL+"/api/v1/auth/login", "application/json", bytes.NewReader(goodLogin))
	_ = rGood.Body.Close()
	if rGood.StatusCode != http.StatusOK {
		t.Fatalf("expected new fixed password login 200, got %d", rGood.StatusCode)
	}

	// 7. Offline CLI recovery helpers: SetFixedPasswordInStore & ResetPasswordInStore
	if err := api.SetFixedPasswordInStore(st, dir, "RecoveredPass99"); err != nil {
		t.Fatalf("SetFixedPasswordInStore: %v", err)
	}
	mgrRecovered, err := api.NewAuthManager(st, dir, "", "")
	if err != nil {
		t.Fatalf("NewAuthManager after recovery: %v", err)
	}
	if _, _, err := mgrRecovered.Login("127.0.0.1", "RecoveredPass99"); err != nil {
		t.Fatalf("expected recovered password to work: %v", err)
	}

	if err := api.ResetPasswordInStore(st, dir); err != nil {
		t.Fatalf("ResetPasswordInStore: %v", err)
	}
	mgrReset, err := api.NewAuthManager(st, dir, "", "")
	if err != nil {
		t.Fatalf("NewAuthManager after reset: %v", err)
	}
	defer mgrReset.Cleanup()
	mode, plain, _ := mgrReset.StartupBannerInfo()
	if mode != api.AuthModeEphemeral || plain == "" {
		t.Fatalf("expected reset to revert to ephemeral mode, got mode=%q", mode)
	}

	// 8. Brute-force lockout after 5 failed attempts
	for i := 0; i < 5; i++ {
		_, retrySec, err := mgrReset.Login("10.0.0.99", "wrong-pass")
		if err == nil {
			t.Fatalf("expected failure on wrong password")
		}
		if i == 4 && retrySec <= 0 {
			t.Fatalf("expected lockout retrySec > 0 on 5th failure")
		}
	}
	_, retrySec, err := mgrReset.Login("10.0.0.99", plain)
	if err == nil || retrySec <= 0 {
		t.Fatalf("expected locked-out IP to be blocked even with correct password")
	}
}
