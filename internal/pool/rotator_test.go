package pool_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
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

func TestSingleNodeForcedSwapEIPUpgradesToMakeBeforeBreak(t *testing.T) {
	st, mgr, cleanup := setupRotationHarness(t, 1, model.RotationModeSwapEIP)
	defer cleanup()

	nodes, err := st.ListNodes(false)
	if err != nil || len(nodes) != 1 {
		t.Fatalf("expected 1 active node, got len=%d err=%v", len(nodes), err)
	}
	oldNode := nodes[0]
	past := time.Now().Add(-1 * time.Minute)
	oldNode.NextRotateAt = &past
	if err := st.UpsertNode(oldNode); err != nil {
		t.Fatalf("upsert overdue node: %v", err)
	}

	if rotated := mgr.RotateOnce(context.Background()); !rotated {
		t.Fatalf("expected RotateOnce to trigger Make-Before-Break guard for N=1 even in swap-eip mode")
	}

	afterNodes, err := st.ListNodes(false)
	if err != nil || len(afterNodes) != 1 {
		t.Fatalf("expected constant pool size 1 after guarded rotation, got len=%d err=%v", len(afterNodes), err)
	}
	newNode := afterNodes[0]
	if newNode.ID == oldNode.ID {
		t.Fatalf("expected N=1 swap-eip mode to auto-upgrade to Make-Before-Break new VM, still got %s", newNode.ID)
	}
	if newNode.Status != model.StatusActive {
		t.Fatalf("expected replacement node active, got %s", newNode.Status)
	}
	if newNode.Priority != oldNode.Priority {
		t.Fatalf("expected replacement node to inherit priority %d, got %d", oldNode.Priority, newNode.Priority)
	}
}

func TestManualSwapNodeIPSingleNodeZeroDowntimeTraffic(t *testing.T) {
	st, mgr, cleanup := setupRotationHarness(t, 1, model.RotationModeAuto)
	defer cleanup()

	nodes, err := st.ListNodes(false)
	if err != nil || len(nodes) != 1 {
		t.Fatalf("expected 1 active node, got len=%d err=%v", len(nodes), err)
	}
	oldNode := nodes[0]

	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("OK"))
	}))
	defer target.Close()

	gwAddr := mgr.Snapshot().GatewayListenAddr
	proxyURL, _ := url.Parse("http://rr@" + gwAddr)
	client := &http.Client{
		Timeout:   4 * time.Second,
		Transport: &http.Transport{Proxy: http.ProxyURL(proxyURL), DisableKeepAlives: true},
	}

	// Continuously send requests through the sole node while triggering a manual ban-rotate swap
	stopTraffic := make(chan struct{})
	var totalReqs, failedReqs atomic.Int64
	doneTraffic := make(chan struct{})
	go func() {
		defer close(doneTraffic)
		for {
			select {
			case <-stopTraffic:
				return
			default:
				totalReqs.Add(1)
				resp, reqErr := client.Get(target.URL)
				if reqErr != nil {
					failedReqs.Add(1)
					continue
				}
				_, _ = io.ReadAll(resp.Body)
				_ = resp.Body.Close()
				if resp.StatusCode != 200 {
					failedReqs.Add(1)
				}
				time.Sleep(15 * time.Millisecond)
			}
		}
	}()

	time.Sleep(60 * time.Millisecond)
	newNode, err := mgr.SwapNodeIP(context.Background(), oldNode.ID, true)
	time.Sleep(80 * time.Millisecond)
	close(stopTraffic)
	<-doneTraffic

	if err != nil {
		t.Fatalf("single-node manual SwapNodeIP failed: %v", err)
	}
	if newNode.ID == oldNode.ID {
		t.Fatalf("expected single-node manual SwapNodeIP to use Make-Before-Break replacement VM, still got %s", newNode.ID)
	}
	if newNode.Status != model.StatusActive {
		t.Fatalf("expected replacement node active, got %s", newNode.Status)
	}
	if totalReqs.Load() == 0 {
		t.Fatalf("expected concurrent requests to run during swap")
	}
	if failedReqs.Load() != 0 {
		t.Fatalf("expected 0 failed requests during single-node Make-Before-Break swap, got %d/%d failures", failedReqs.Load(), totalReqs.Load())
	}

	// Verify old IP was recorded as banned in IP history
	history, err := st.ListIPHistory(10)
	if err != nil {
		t.Fatalf("list ip history: %v", err)
	}
	foundBanned := false
	for _, rec := range history {
		if rec.NodeID == oldNode.ID && rec.Status == "banned" {
			foundBanned = true
			break
		}
	}
	if !foundBanned {
		t.Fatalf("expected old single node %s to be marked banned in IP history", oldNode.ID)
	}
}

func TestUserSelectedRegionAndRegionPinnedReplacements(t *testing.T) {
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

	now := time.Now()
	if err := st.UpsertAccount(model.CloudAccount{
		ID:                 "acc-multi-region",
		Name:               "Multi-Region Sim",
		Provider:           model.ProviderLocalSim,
		AccessKeyID:        "SIM-REG",
		AccessKeySecret:    "sim-reg-secret",
		Regions:            []string{"ap-guangzhou", "ap-shanghai", "ap-beijing"},
		Enabled:            true,
		Weight:             100,
		MaxInstances:       10,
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
	cfg.DesiredReplicas = 0
	cfg.GatewayListenAddr = "127.0.0.1:0"
	cfg.RotationEnabled = true
	cfg.RotationMode = model.RotationModeRecreateVM
	cfg.RotationIntervalMinutes = 10
	cfg.RotationDrainTimeoutSec = 5
	if err := st.SavePoolConfig(cfg); err != nil {
		t.Fatalf("save config: %v", err)
	}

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

	waitRegionCounts := func(wantGZ, wantSH int) []model.Node {
		t.Helper()
		deadline := time.Now().Add(15 * time.Second)
		for time.Now().Before(deadline) {
			nodes, _ := st.ListNodes(false)
			gz, sh, active := 0, 0, 0
			for _, n := range nodes {
				if n.Status == model.StatusActive {
					active++
					switch n.Region {
					case "ap-guangzhou":
						gz++
					case "ap-shanghai":
						sh++
					}
				}
			}
			if active == wantGZ+wantSH && gz == wantGZ && sh == wantSH && len(nodes) == wantGZ+wantSH {
				return nodes
			}
			time.Sleep(150 * time.Millisecond)
		}
		nodes, _ := st.ListNodes(false)
		t.Fatalf("timed out waiting for active regions (gz=%d, sh=%d), got nodes=%+v", wantGZ, wantSH, nodes)
		return nil
	}

	// 1. User creates 4 Guangzhou nodes
	added, region, desired, err := mgr.AddNodes(ctx, "", "ap-guangzhou", 4)
	if err != nil || added != 4 || region != "ap-guangzhou" || desired != 4 {
		t.Fatalf("AddNodes 4 gz failed: added=%d region=%q desired=%d err=%v", added, region, desired, err)
	}
	nodes := waitRegionCounts(4, 0)

	// 2. User adds 5th node in Shanghai
	added, region, desired, err = mgr.AddNodes(ctx, "", "ap-shanghai", 1)
	if err != nil || added != 1 || region != "ap-shanghai" || desired != 5 {
		t.Fatalf("AddNodes 1 sh failed: added=%d region=%q desired=%d err=%v", added, region, desired, err)
	}
	nodes = waitRegionCounts(4, 1)

	// 3. Rotate one Guangzhou node (recreate-vm) -> replacement MUST stay ap-guangzhou
	var gzNode, shNode model.Node
	for _, n := range nodes {
		if n.Region == "ap-guangzhou" && gzNode.ID == "" {
			gzNode = n
		}
		if n.Region == "ap-shanghai" && shNode.ID == "" {
			shNode = n
		}
	}
	past := time.Now().Add(-1 * time.Minute)
	gzNode.NextRotateAt = &past
	_ = st.UpsertNode(gzNode)
	if !mgr.RotateOnce(ctx) {
		t.Fatalf("expected RotateOnce to rotate Guangzhou node")
	}
	nodes = waitRegionCounts(4, 1)
	for _, n := range nodes {
		if n.ID == gzNode.ID {
			t.Fatalf("expected old Guangzhou node %s to be replaced", gzNode.ID)
		}
	}

	// 4. Rotate the Shanghai node (recreate-vm) -> replacement MUST stay ap-shanghai
	for _, n := range nodes {
		if n.Region == "ap-shanghai" {
			shNode = n
			break
		}
	}
	past2 := time.Now().Add(-1 * time.Minute)
	shNode.NextRotateAt = &past2
	_ = st.UpsertNode(shNode)
	if !mgr.RotateOnce(ctx) {
		t.Fatalf("expected RotateOnce to rotate Shanghai node")
	}
	nodes = waitRegionCounts(4, 1)
	var newSH model.Node
	for _, n := range nodes {
		if n.Region == "ap-shanghai" {
			newSH = n
		}
	}
	if newSH.ID == "" || newSH.ID == shNode.ID {
		t.Fatalf("expected new Shanghai replacement node, old=%s new=%s", shNode.ID, newSH.ID)
	}

	// 5. Simulate fault/taint on the Shanghai node -> Reconciler auto-replacement MUST stay ap-shanghai
	newSH.Status = model.StatusTainted
	_ = st.UpsertNode(newSH)
	mgr.ReconcileOnce(ctx)
	nodes = waitRegionCounts(4, 1)
	var healedSH model.Node
	for _, n := range nodes {
		if n.Region == "ap-shanghai" {
			healedSH = n
		}
	}
	if healedSH.ID == "" || healedSH.ID == newSH.ID {
		t.Fatalf("expected tainted Shanghai node %s to be healed in ap-shanghai, got %s", newSH.ID, healedSH.ID)
	}

	// 6. Manual delete of Shanghai node (keeping DesiredReplicas=5) -> Reconciler replacement MUST stay ap-shanghai
	if err := mgr.DeleteNodeAndPreserveRegion(ctx, healedSH.ID); err != nil {
		t.Fatalf("DeleteNodeAndPreserveRegion: %v", err)
	}
	mgr.ReconcileOnce(ctx)
	nodes = waitRegionCounts(4, 1)
	var recreatedSH model.Node
	for _, n := range nodes {
		if n.Region == "ap-shanghai" {
			recreatedSH = n
		}
	}
	if recreatedSH.ID == "" || recreatedSH.ID == healedSH.ID {
		t.Fatalf("expected deleted Shanghai node %s to be replaced in ap-shanghai, got %s", healedSH.ID, recreatedSH.ID)
	}

	// 7. RemoveNodeAndShrink on Shanghai node -> shrinks DesiredReplicas 5 -> 4 and keeps 4 Guangzhou nodes
	if err := mgr.RemoveNodeAndShrink(ctx, recreatedSH.ID); err != nil {
		t.Fatalf("RemoveNodeAndShrink: %v", err)
	}
	mgr.ReconcileOnce(ctx)
	waitRegionCounts(4, 0)
	if afterCfg, cfgErr := st.GetPoolConfig(); cfgErr != nil || afterCfg.DesiredReplicas != 4 {
		t.Fatalf("expected DesiredReplicas=4 after RemoveNodeAndShrink, got %+v err=%v", afterCfg, cfgErr)
	}
}
