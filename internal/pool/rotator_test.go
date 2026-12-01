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

func setupRotationHarness(t *testing.T, replicas int, mode model.RotationMode) (*store.Store, *pool.Manager, func()) {
	t.Helper()

	dir := t.TempDir()
	km, err := crypto.NewKeyManager(dir)
	if err != nil {
		t.Fatalf("new key manager: %v", err)
	}
	st, err := store.NewSQLiteStore(dir, km)
	if err != nil {
		t.Fatalf("new sqlite store: %v", err)
	}

	now := time.Now()
	if err := st.UpsertAccount(model.CloudAccount{
		ID:                 "acc-sim-rot",
		Name:               "Local Sim Rotation",
		Provider:           model.ProviderLocalSim,
		AccessKeyID:        "SIM-ROT",
		AccessKeySecret:    "sim-rot-secret",
		Regions:            []string{"cn-hangzhou", "cn-shanghai"},
		Enabled:            true,
		Weight:             100,
		MaxInstances:       replicas, // Intentionally tight to verify Surge+1 never deadlocks on MaxInstances
		SpotEnabled:        true,
		BandwidthLimitMbps: 100,
		HourlyCostCNY:      0.06,
		CreatedAt:          now,
		UpdatedAt:          now,
	}); err != nil {
		t.Fatalf("upsert account: %v", err)
	}

	cfg, err := st.GetPoolConfig()
	if err != nil {
		t.Fatalf("get config: %v", err)
	}
	cfg.DesiredReplicas = replicas
	cfg.GatewayListenAddr = "127.0.0.1:0"
	cfg.RotationEnabled = true
	cfg.RotationMode = mode
	cfg.RotationIntervalMinutes = 10
	cfg.RotationDrainTimeoutSec = 5
	if err := st.SavePoolConfig(cfg); err != nil {
		t.Fatalf("save config: %v", err)
	}

	sim := cloud.NewLocalSimProvider()
	reg := cloud.NewRegistry(sim)
	obPool := gateway.NewOutboundPool(cfg)
	gw := gateway.NewMixedGateway(obPool, cfg)
	if err := gw.Start("127.0.0.1:0"); err != nil {
		t.Fatalf("start gateway: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	mgr := pool.NewManager(st, reg, obPool, gw, nil)
	mgr.Start(ctx)

	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if mgr.Snapshot().ActiveNodes == replicas {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	if got := mgr.Snapshot().ActiveNodes; got != replicas {
		cancel()
		gw.Close()
		obPool.CloseAll()
		sim.CloseAll()
		st.Close()
		t.Fatalf("expected %d active nodes, got %d", replicas, got)
	}

	cleanup := func() {
		cancel()
		gw.Close()
		obPool.CloseAll()
		sim.CloseAll()
		st.Close()
	}
	return st, mgr, cleanup
}

func TestAdaptiveHybridRotationAutoSingleNodeRecreatesVM(t *testing.T) {
	st, mgr, cleanup := setupRotationHarness(t, 1, model.RotationModeAuto)
	defer cleanup()

	nodes, err := st.ListNodes(false)
	if err != nil || len(nodes) != 1 {
		t.Fatalf("expected 1 active node, got len=%d err=%v", len(nodes), err)
	}
	oldNode := nodes[0]
	if oldNode.NextRotateAt == nil {
		t.Fatalf("expected NextRotateAt to be initialized when RotationEnabled=true")
	}

	// Mark node overdue for rotation
	past := time.Now().Add(-1 * time.Minute)
	oldNode.NextRotateAt = &past
	if err := st.UpsertNode(oldNode); err != nil {
		t.Fatalf("upsert overdue node: %v", err)
	}

	if rotated := mgr.RotateOnce(context.Background()); !rotated {
		t.Fatalf("expected RotateOnce to trigger Make-Before-Break rotation for N=1")
	}

	activeNodes, err := st.ListNodes(false)
	if err != nil {
		t.Fatalf("list nodes after rotation: %v", err)
	}
	if len(activeNodes) != 1 {
		t.Fatalf("expected constant pool size 1 after Make-Before-Break, got %d", len(activeNodes))
	}
	newNode := activeNodes[0]
	if newNode.ID == oldNode.ID {
		t.Fatalf("expected N=1 auto mode to recreate VM with a new node ID, still got %s", newNode.ID)
	}
	if newNode.Status != model.StatusActive {
		t.Fatalf("expected replacement node to be active, got %s", newNode.Status)
	}
	if newNode.Priority != oldNode.Priority {
		t.Fatalf("expected replacement node to inherit priority %d, got %d", oldNode.Priority, newNode.Priority)
	}
	if newNode.NextRotateAt == nil || !newNode.NextRotateAt.After(time.Now()) {
		t.Fatalf("expected replacement node to have future NextRotateAt, got %v", newNode.NextRotateAt)
	}
}

func TestAdaptiveHybridRotationAutoMultiNodeSwapsEIP(t *testing.T) {
	st, mgr, cleanup := setupRotationHarness(t, 2, model.RotationModeAuto)
	defer cleanup()

	mgr.SyncRotationSchedules()
	nodes, err := st.ListNodes(false)
	if err != nil || len(nodes) != 2 {
		t.Fatalf("expected 2 active nodes, got len=%d err=%v", len(nodes), err)
	}

	target := nodes[0]
	oldIP := target.PublicIP
	past := time.Now().Add(-1 * time.Minute)
	target.NextRotateAt = &past
	if err := st.UpsertNode(target); err != nil {
		t.Fatalf("upsert overdue node: %v", err)
	}

	if rotated := mgr.RotateOnce(context.Background()); !rotated {
		t.Fatalf("expected RotateOnce to trigger Drain+SwapEIP for N=2 auto mode")
	}

	afterNodes, err := st.ListNodes(false)
	if err != nil {
		t.Fatalf("list nodes: %v", err)
	}
	if len(afterNodes) != 2 {
		t.Fatalf("expected constant pool size 2, got %d", len(afterNodes))
	}

	var updated *model.Node
	for i := range afterNodes {
		if afterNodes[i].ID == target.ID {
			updated = &afterNodes[i]
			break
		}
	}
	if updated == nil {
		t.Fatalf("expected N=2 auto mode to keep same VM node ID %s via EIP swap", target.ID)
	}
	if updated.PublicIP == "" || updated.PublicIP == oldIP {
		t.Fatalf("expected new exit IP after EIP rotation, old=%s new=%s", oldIP, updated.PublicIP)
	}
	if updated.Status != model.StatusActive {
		t.Fatalf("expected rotated node to be active, got %s", updated.Status)
	}
	if updated.NextRotateAt == nil || !updated.NextRotateAt.After(time.Now()) {
		t.Fatalf("expected rotated node to schedule future NextRotateAt, got %v", updated.NextRotateAt)
	}
}

func TestRotationForcedRecreateVMWithMultiNodes(t *testing.T) {
	st, mgr, cleanup := setupRotationHarness(t, 2, model.RotationModeRecreateVM)
	defer cleanup()

	nodes, err := st.ListNodes(false)
	if err != nil || len(nodes) != 2 {
		t.Fatalf("expected 2 active nodes, got len=%d err=%v", len(nodes), err)
	}

	oldTarget := nodes[0]
	past := time.Now().Add(-1 * time.Minute)
	oldTarget.NextRotateAt = &past
	if err := st.UpsertNode(oldTarget); err != nil {
		t.Fatalf("upsert overdue node: %v", err)
	}

	if rotated := mgr.RotateOnce(context.Background()); !rotated {
		t.Fatalf("expected RotateOnce to run forced recreate-vm rotation")
	}

	afterNodes, err := st.ListNodes(false)
	if err != nil {
		t.Fatalf("list nodes: %v", err)
	}
	if len(afterNodes) != 2 {
		t.Fatalf("expected constant pool size 2 after recreate-vm, got %d", len(afterNodes))
	}
	for _, n := range afterNodes {
		if n.ID == oldTarget.ID {
			t.Fatalf("expected old node %s to be destroyed after recreate-vm", oldTarget.ID)
		}
	}
}
