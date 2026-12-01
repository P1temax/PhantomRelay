package pool_test

import (
	"context"
	"testing"
	"time"

	"phantomrelay/internal/cloud"
	"phantomrelay/internal/crypto"
	"phantomrelay/internal/gateway"
	"phantomrelay/internal/model"
	"phantomrelay/internal/pool"
	"phantomrelay/internal/store"
)

func TestReconcilerScaleSwapAndEmergencyDestroy(t *testing.T) {
	dir := t.TempDir()
	km, err := crypto.NewKeyManager(dir)
	if err != nil {
		t.Fatalf("new key manager: %v", err)
	}
	st, err := store.NewSQLiteStore(dir, km)
	if err != nil {
		t.Fatalf("new sqlite store: %v", err)
	}
	defer st.Close()

	// Seed an in-process local-sim test account and verify AES-256-GCM credential round-trip
	now := time.Now()
	if err := st.UpsertAccount(model.CloudAccount{
		ID:                 "acc-local-sim",
		Name:               "Local Sim Test",
		Provider:           model.ProviderLocalSim,
		AccessKeyID:        "SIM-LOCAL-SANDBOX",
		AccessKeySecret:    "local-sandbox-secret",
		Regions:            []string{"cn-hangzhou", "cn-shanghai"},
		Enabled:            true,
		Weight:             100,
		MaxInstances:       20,
		SpotEnabled:        true,
		BandwidthLimitMbps: 100,
		HourlyCostCNY:      0.06,
		CreatedAt:          now,
		UpdatedAt:          now,
	}); err != nil {
		t.Fatalf("upsert test account: %v", err)
	}
	accs, err := st.ListAccounts(true)
	if err != nil || len(accs) == 0 {
		t.Fatalf("expected seeded local-sim account, got err=%v len=%d", err, len(accs))
	}
	if accs[0].AccessKeySecret != "local-sandbox-secret" {
		t.Fatalf("decrypted secret mismatch: %q", accs[0].AccessKeySecret)
	}

	cfg, err := st.GetPoolConfig()
	if err != nil {
		t.Fatalf("get config: %v", err)
	}
	cfg.DesiredReplicas = 2
	cfg.GatewayListenAddr = "127.0.0.1:0"
	_ = st.SavePoolConfig(cfg)

	sim := cloud.NewLocalSimProvider()
	defer sim.CloseAll()
	reg := cloud.NewRegistry(sim)

	obPool := gateway.NewOutboundPool(cfg)
	defer obPool.CloseAll()

	gw := gateway.NewMixedGateway(obPool, cfg)
	if err := gw.Start("127.0.0.1:0"); err != nil {
		t.Fatalf("start gateway: %v", err)
	}
	defer gw.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	mgr := pool.NewManager(st, reg, obPool, gw, nil)
	mgr.Start(ctx)

	// Wait for Reconciler to bring up 2 active local-sim sing-box nodes
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		snap := mgr.Snapshot()
		if snap.ActiveNodes == 2 {
			break
		}
		time.Sleep(300 * time.Millisecond)
	}
	snap := mgr.Snapshot()
	if snap.ActiveNodes != 2 {
		t.Fatalf("expected 2 active nodes, got %d (total=%d)", snap.ActiveNodes, len(snap.Nodes))
	}

	// Test EIP hot-swap on node 0
	targetNode := snap.Nodes[0]
	oldIP := targetNode.PublicIP
	swapped, err := mgr.SwapNodeIP(ctx, targetNode.ID, true)
	if err != nil {
		t.Fatalf("swap node IP failed: %v", err)
	}
	if swapped.PublicIP == "" || swapped.PublicIP == oldIP {
		t.Fatalf("expected new public IP after swap, old=%s new=%s", oldIP, swapped.PublicIP)
	}
	if swapped.BanCount != 1 {
		t.Fatalf("expected ban_count=1 after ban-triggered swap, got %d", swapped.BanCount)
	}

	// Test drag-and-drop priority reorder
	if err := mgr.ReorderNodes([]string{snap.Nodes[1].ID, snap.Nodes[0].ID}); err != nil {
		t.Fatalf("reorder nodes failed: %v", err)
	}
	reorderedSnap := mgr.Snapshot()
	if reorderedSnap.Nodes[0].ID != snap.Nodes[1].ID {
		t.Fatalf("expected reordered first node %s, got %s", snap.Nodes[1].ID, reorderedSnap.Nodes[0].ID)
	}

	// Test EmergencyDestroyAll
	destroyed, err := mgr.EmergencyDestroyAll(ctx)
	if err != nil {
		t.Fatalf("emergency destroy failed: %v", err)
	}
	if destroyed < 2 {
		t.Fatalf("expected >= 2 destroyed nodes, got %d", destroyed)
	}
	finalSnap := mgr.Snapshot()
	if finalSnap.DesiredNodes != 0 || finalSnap.ActiveNodes != 0 {
		t.Fatalf("expected 0 desired & 0 active after emergency destroy, got desired=%d active=%d", finalSnap.DesiredNodes, finalSnap.ActiveNodes)
	}
	_ = model.StatusActive
}
