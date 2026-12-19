package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"phantomrelay/internal/api"
	"phantomrelay/internal/cloud"
	"phantomrelay/internal/crypto"
	"phantomrelay/internal/gateway"
	"phantomrelay/internal/model"
	"phantomrelay/internal/pool"
	"phantomrelay/internal/store"
)

func setupTestAPIServer(t *testing.T) (*httptest.Server, *store.Store, *pool.Manager, func()) {
	t.Helper()
	dir := t.TempDir()
	km, err := crypto.NewKeyManager(dir)
	if err != nil {
		t.Fatalf("NewKeyManager: %v", err)
	}
	st, err := store.NewSQLiteStore(dir, km)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	cfg, _ := st.GetPoolConfig()
	cfg.GatewayListenAddr = "127.0.0.1:0"
	_ = st.SavePoolConfig(cfg)

	sim := cloud.NewLocalSimProvider()
	reg := cloud.NewRegistry(sim)
	obPool := gateway.NewOutboundPool(cfg)
	gw := gateway.NewMixedGateway(obPool, cfg)
	if err := gw.Start("127.0.0.1:0"); err != nil {
		t.Fatalf("start gw: %v", err)
	}
	cfg.GatewayListenAddr = gw.ListenAddr()
	_ = st.SavePoolConfig(cfg)

	mgr := pool.NewManager(st, reg, obPool, gw, nil)
	srv := api.NewServer(st, mgr, gw, nil, nil, nil)
	ts := httptest.NewServer(srv.Handler())

	cleanup := func() {
		ts.Close()
		_ = gw.Close()
		obPool.CloseAll()
		sim.CloseAll()
		_ = st.Close()
	}
	return ts, st, mgr, cleanup
}

func TestAPIServerAccountsSecretMaskingConfigRebindAndWebSocket(t *testing.T) {
	ts, st, _, cleanup := setupTestAPIServer(t)
	defer cleanup()

	// 1. Create cloud account via POST /api/v1/accounts and verify secret is NEVER leaked in response
	const plainSecret = "TOP_SECRET_API_KEY_DO_NOT_LEAK"
	createBody := map[string]any{
		"name":              "Local Sim API",
		"provider":          "local-sim",
		"access_key_id":     "AK_PUBLIC",
		"access_key_secret": plainSecret,
		"regions":           []string{"cn-hangzhou"},
		"enabled":           true,
	}
	raw, _ := json.Marshal(createBody)
	resp, err := http.Post(ts.URL+"/api/v1/accounts", "application/json", bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("POST /accounts: %v", err)
	}
	var created model.CloudAccount
	_ = json.NewDecoder(resp.Body).Decode(&created)
	_ = resp.Body.Close()
	if resp.StatusCode != 200 || created.ID == "" {
		t.Fatalf("unexpected POST /accounts status=%d body=%+v", resp.StatusCode, created)
	}
	if created.AccessKeySecret != "" {
		t.Fatalf("SECURITY BUG: POST /accounts leaked AccessKeySecret: %q", created.AccessKeySecret)
	}

	// GET /api/v1/accounts must mask secret and set HasSecret=true
	gResp, err := http.Get(ts.URL + "/api/v1/accounts")
	if err != nil {
		t.Fatalf("GET /accounts: %v", err)
	}
	var accs []model.CloudAccount
	_ = json.NewDecoder(gResp.Body).Decode(&accs)
	_ = gResp.Body.Close()
	if len(accs) != 1 || accs[0].AccessKeySecret != "" || !accs[0].HasSecret {
		t.Fatalf("GET /accounts unexpected masking: %+v", accs)
	}

	// Verify secret actually persisted encrypted in SQLite
	stored, err := st.GetAccount(created.ID, true)
	if err != nil || stored.AccessKeySecret != plainSecret {
		t.Fatalf("stored secret mismatch: err=%v secret=%q", err, stored.AccessKeySecret)
	}

	// 2. CheckAccount endpoint on local-sim
	chkResp, err := http.Post(ts.URL+"/api/v1/accounts/"+created.ID+"/check", "application/json", nil)
	if err != nil {
		t.Fatalf("POST /accounts/{id}/check: %v", err)
	}
	var chk map[string]any
	_ = json.NewDecoder(chkResp.Body).Decode(&chk)
	_ = chkResp.Body.Close()
	if chkResp.StatusCode != 200 || chk["ok"] != true {
		t.Fatalf("unexpected check result: status=%d body=%+v", chkResp.StatusCode, chk)
	}

	// 2b. POST /api/v1/nodes with explicit user-selected region (valid and invalid)
	badRegResp, err := http.Post(ts.URL+"/api/v1/nodes", "application/json", strings.NewReader(`{"region":"ap-nonexistent","count":1}`))
	if err != nil {
		t.Fatalf("POST /nodes invalid region: %v", err)
	}
	_ = badRegResp.Body.Close()
	if badRegResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for unconfigured region, got %d", badRegResp.StatusCode)
	}

	addNodeResp, err := http.Post(ts.URL+"/api/v1/nodes", "application/json", strings.NewReader(`{"region":"cn-hangzhou","count":1}`))
	if err != nil {
		t.Fatalf("POST /nodes valid region: %v", err)
	}
	var addBody map[string]any
	_ = json.NewDecoder(addNodeResp.Body).Decode(&addBody)
	_ = addNodeResp.Body.Close()
	if addNodeResp.StatusCode != http.StatusOK || addBody["region"] != "cn-hangzhou" {
		t.Fatalf("unexpected POST /nodes response: status=%d body=%+v", addNodeResp.StatusCode, addBody)
	}

	// 3. Config update validation: invalid port rejected with 400
	badCfg, _ := st.GetPoolConfig()
	badCfg.GatewayListenAddr = "127.0.0.1:99999"
	badRaw, _ := json.Marshal(badCfg)
	req, _ := http.NewRequest(http.MethodPut, ts.URL+"/api/v1/config", bytes.NewReader(badRaw))
	req.Header.Set("Content-Type", "application/json")
	badResp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("PUT /config invalid: %v", err)
	}
	_ = badResp.Body.Close()
	if badResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid port 99999, got %d", badResp.StatusCode)
	}

	// 4. Provision preview returns non-empty sing-box config and cloud-init
	pResp, err := http.Get(ts.URL + "/api/v1/provision/preview")
	if err != nil {
		t.Fatalf("GET /provision/preview: %v", err)
	}
	var preview map[string]string
	_ = json.NewDecoder(pResp.Body).Decode(&preview)
	_ = pResp.Body.Close()
	if pResp.StatusCode != 200 || preview["singbox_config"] == "" || preview["cloud_init"] == "" {
		t.Fatalf("unexpected provision preview: status=%d keys=%v", pResp.StatusCode, preview)
	}

	// 5. Reaper & Emergency destroy endpoints return 200 JSON
	rResp, err := http.Post(ts.URL+"/api/v1/pool/reaper", "application/json", nil)
	if err != nil || rResp.StatusCode != 200 {
		t.Fatalf("POST /pool/reaper failed: err=%v resp=%v", err, rResp)
	}
	_ = rResp.Body.Close()

	eResp, err := http.Post(ts.URL+"/api/v1/pool/emergency-destroy", "application/json", nil)
	if err != nil || eResp.StatusCode != 200 {
		t.Fatalf("POST /pool/emergency-destroy failed: err=%v resp=%v", err, eResp)
	}
	_ = eResp.Body.Close()

	// 6. WebSocket /ws connects and immediately pushes a snapshot frame
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws"
	wsConn, _, err := websocket.DefaultDialer.DialContext(context.Background(), wsURL, nil)
	if err != nil {
		t.Fatalf("WS dial %s failed: %v", wsURL, err)
	}
	defer wsConn.Close()
	_ = wsConn.SetReadDeadline(time.Now().Add(3 * time.Second))
	_, msg, err := wsConn.ReadMessage()
	if err != nil {
		t.Fatalf("WS read initial snapshot: %v", err)
	}
	var wsFrame struct {
		Type string                  `json:"type"`
		Data model.DashboardSnapshot `json:"data"`
	}
	if err := json.Unmarshal(msg, &wsFrame); err != nil || wsFrame.Type != "snapshot" {
		t.Fatalf("unexpected WS initial message: err=%v raw=%s", err, string(msg))
	}

	// 7. Delete account
	delReq, _ := http.NewRequest(http.MethodDelete, ts.URL+"/api/v1/accounts/"+created.ID, nil)
	delResp, err := http.DefaultClient.Do(delReq)
	if err != nil || delResp.StatusCode != 200 {
		t.Fatalf("DELETE /accounts failed: err=%v resp=%v", err, delResp)
	}
	_ = delResp.Body.Close()
}
