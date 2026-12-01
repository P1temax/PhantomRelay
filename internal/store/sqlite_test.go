package store

import (
	"strings"
	"testing"
	"time"

	"phantomrelay/internal/crypto"
	"phantomrelay/internal/model"
)

func TestSQLiteStoreAccountsEncryptionNodesEventsAndIPHistory(t *testing.T) {
	dir := t.TempDir()
	km, err := crypto.NewKeyManager(dir)
	if err != nil {
		t.Fatalf("NewKeyManager: %v", err)
	}
	st, err := NewSQLiteStore(dir, km)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer st.Close()

	// 1. PoolConfig defaults & update
	cfg, err := st.GetPoolConfig()
	if err != nil {
		t.Fatalf("GetPoolConfig: %v", err)
	}
	if cfg.GatewayListenAddr != "127.0.0.1:1080" || cfg.Protocol != model.ProtocolSS2022 {
		t.Fatalf("unexpected default PoolConfig: %+v", cfg)
	}
	cfg.DesiredReplicas = 5
	cfg.GatewayAuthEnabled = true
	if err := st.SavePoolConfig(cfg); err != nil {
		t.Fatalf("SavePoolConfig: %v", err)
	}
	cfg2, _ := st.GetPoolConfig()
	if cfg2.DesiredReplicas != 5 || !cfg2.GatewayAuthEnabled {
		t.Fatalf("PoolConfig update not persisted: %+v", cfg2)
	}

	// 2. CloudAccount encryption at rest & masking
	const plainSecret = "MY_ULTRA_SECRET_CLOUD_KEY_999"
	acc := model.CloudAccount{
		ID:              "acc-1",
		Name:            "Test Aliyun",
		Provider:        model.ProviderAliyun,
		AccessKeyID:     "LTAI_TEST",
		AccessKeySecret: plainSecret,
		Regions:         []string{"cn-shanghai"},
		Enabled:         true,
		Weight:          100,
		MaxInstances:    10,
	}
	if err := st.UpsertAccount(acc); err != nil {
		t.Fatalf("UpsertAccount: %v", err)
	}

	// Verify raw SQLite column is encrypted (never plaintext)
	var rawEnc string
	if err := st.db.QueryRow(`SELECT access_key_secret_enc FROM cloud_accounts WHERE id = ?`, "acc-1").Scan(&rawEnc); err != nil {
		t.Fatalf("query raw secret: %v", err)
	}
	if !strings.HasPrefix(rawEnc, "enc:v1:") || strings.Contains(rawEnc, plainSecret) {
		t.Fatalf("secret stored insecurely in SQLite: %q", rawEnc)
	}

	// ListAccounts(false) must mask secret; ListAccounts(true) must decrypt
	masked, err := st.ListAccounts(false)
	if err != nil || len(masked) != 1 || masked[0].AccessKeySecret != "" || !masked[0].HasSecret {
		t.Fatalf("expected masked account with HasSecret=true, got err=%v list=%+v", err, masked)
	}
	full, err := st.GetAccount("acc-1", true)
	if err != nil || full.AccessKeySecret != plainSecret {
		t.Fatalf("expected decrypted secret, got err=%v secret=%q", err, full.AccessKeySecret)
	}

	// Editing account with empty AccessKeySecret preserves existing secret
	acc.Name = "Test Aliyun Renamed"
	acc.AccessKeySecret = ""
	if err := st.UpsertAccount(acc); err != nil {
		t.Fatalf("UpsertAccount rename: %v", err)
	}
	fullAfterEdit, err := st.GetAccount("acc-1", true)
	if err != nil || fullAfterEdit.Name != "Test Aliyun Renamed" || fullAfterEdit.AccessKeySecret != plainSecret {
		t.Fatalf("expected preserved secret after edit, got err=%v acc=%+v", err, fullAfterEdit)
	}

	// 3. Nodes upsert, priority reorder, and destroyed filter
	now := time.Now()
	_ = st.UpsertNode(model.Node{ID: "nd-1", Name: "n1", AccountID: "acc-1", Provider: model.ProviderAliyun, Region: "cn-shanghai", PublicIP: "1.1.1.1", Status: model.StatusActive, Priority: 0, AutoReleaseAt: now.Add(time.Hour)})
	_ = st.UpsertNode(model.Node{ID: "nd-2", Name: "n2", AccountID: "acc-1", Provider: model.ProviderAliyun, Region: "cn-shanghai", PublicIP: "2.2.2.2", Status: model.StatusActive, Priority: 1, AutoReleaseAt: now.Add(time.Hour)})
	_ = st.UpsertNode(model.Node{ID: "nd-dead", Name: "n3", AccountID: "acc-1", Provider: model.ProviderAliyun, Region: "cn-shanghai", PublicIP: "3.3.3.3", Status: model.StatusDestroyed, Priority: 2, AutoReleaseAt: now})

	if err := st.UpdateNodePriorities([]string{"nd-2", "nd-1"}); err != nil {
		t.Fatalf("UpdateNodePriorities: %v", err)
	}
	activeNodes, err := st.ListNodes(false)
	if err != nil || len(activeNodes) != 2 || activeNodes[0].ID != "nd-2" || activeNodes[1].ID != "nd-1" {
		t.Fatalf("unexpected active nodes order: err=%v nodes=%+v", err, activeNodes)
	}
	allNodes, _ := st.ListNodes(true)
	if len(allNodes) != 3 {
		t.Fatalf("expected 3 total nodes including destroyed, got %d", len(allNodes))
	}

	// 4. Audit events
	_, _ = st.AppendEvent("info", "reconciler", "nd-1", "first")
	_, _ = st.AppendEvent("warn", "reaper", "nd-2", "second")
	evs, err := st.ListEvents(10)
	if err != nil || len(evs) != 2 || evs[0].Message != "second" {
		t.Fatalf("unexpected events: err=%v evs=%+v", err, evs)
	}

	// 5. IP history dedup, stats sync, finish, delete & clear
	n1 := activeNodes[1]
	_ = st.RecordIPStart(n1, "boot")
	_ = st.RecordIPStart(n1, "boot-dup") // should update existing active row, not duplicate
	_ = st.SyncActiveIPStats(n1.ID, n1.PublicIP, 42, 1024, 2048)
	hist, err := st.ListIPHistory(10)
	if err != nil || len(hist) != 1 || hist[0].TotalConns != 42 || hist[0].Status != "active" {
		t.Fatalf("unexpected active ip history: err=%v hist=%+v", err, hist)
	}
	_ = st.FinishIPRecord(n1, n1.PublicIP, "swapped", "ban-rotate", 50, 2048, 4096)
	hist, _ = st.ListIPHistory(10)
	if len(hist) != 1 || hist[0].Status != "swapped" || hist[0].ReleasedAt == nil || hist[0].TotalConns != 50 {
		t.Fatalf("unexpected finished ip history: %+v", hist)
	}
	_ = st.DeleteIPHistory(hist[0].ID)
	hist, _ = st.ListIPHistory(10)
	if len(hist) != 0 {
		t.Fatalf("expected 0 ip history after delete, got %d", len(hist))
	}
	_ = st.RecordIPStart(n1, "again")
	_ = st.ClearIPHistory()
	hist, _ = st.ListIPHistory(10)
	if len(hist) != 0 {
		t.Fatalf("expected 0 ip history after clear, got %d", len(hist))
	}
}
