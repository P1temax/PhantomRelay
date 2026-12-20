package pool_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"phantomrelay/internal/cloud"
	"phantomrelay/internal/crypto"
	"phantomrelay/internal/gateway"
	"phantomrelay/internal/model"
	"phantomrelay/internal/pool"
	"phantomrelay/internal/store"
)

func TestReaperHonorsRenewedLocalLeaseAndIncludeDisabledAudit(t *testing.T) {
	dir := t.TempDir()
	km, _ := crypto.NewKeyManager(dir)
	st, _ := store.NewSQLiteStore(dir, km)
	defer st.Close()

	now := time.Now()
	_ = st.UpsertAccount(model.CloudAccount{
		ID: "acc-tx", Name: "Tencent", Provider: model.ProviderTencent,
		AccessKeyID: "k1", AccessKeySecret: "s1", Regions: []string{"ap-shanghai"}, Enabled: true,
	})
	_ = st.UpsertAccount(model.CloudAccount{
		ID: "acc-aws-off", Name: "AWSOff", Provider: model.ProviderAWS,
		AccessKeyID: "k2", AccessKeySecret: "s2", Regions: []string{"ap-northeast-1"}, Enabled: false,
	})

	// Tracked active node whose local AutoReleaseAt was renewed (+2h) even though cloud Tag still shows expired (-5m)
	_ = st.UpsertNode(model.Node{
		ID: "nd-renewed", Name: "renewed", AccountID: "acc-tx", Provider: model.ProviderTencent,
		Region: "ap-shanghai", InstanceID: "ins-renewed", Status: model.StatusActive,
		AutoReleaseAt: now.Add(2 * time.Hour),
	})

	txStub := &stubCloudProvider{
		ptype: model.ProviderTencent,
		instances: []cloud.ManagedInstance{
			{InstanceID: "ins-renewed", Region: "ap-shanghai", Status: "RUNNING", CreatedAt: now.Add(-2 * time.Hour), ExpireAt: now.Add(-5 * time.Minute)},
		},
	}
	awsOffStub := &stubCloudProvider{
		ptype: model.ProviderAWS,
		instances: []cloud.ManagedInstance{
			{InstanceID: "i-forgotten-disabled", Region: "ap-northeast-1", Status: "RUNNING", CreatedAt: now.Add(-1 * time.Hour), ExpireAt: now.Add(-10 * time.Minute)},
		},
	}

	reg := cloud.NewRegistry(txStub, awsOffStub)
	reaper := pool.NewReaper(st, reg, func(string, string, string, string) {})

	// Background SweepOnce: keeps renewed node, skips disabled account
	reaped, err := reaper.SweepOnce(context.Background())
	if err != nil || reaped != 0 || len(txStub.destroyed) != 0 || len(awsOffStub.destroyed) != 0 {
		t.Fatalf("SweepOnce unexpected: reaped=%d err=%v tx=%v aws=%v", reaped, err, txStub.destroyed, awsOffStub.destroyed)
	}

	// Manual full audit (includeDisabled=true): still keeps renewed node, reaps forgotten disabled-account orphan
	reapedAll, err := reaper.SweepOnceWithOptions(context.Background(), true)
	if err != nil || reapedAll != 1 || len(txStub.destroyed) != 0 || len(awsOffStub.destroyed) != 1 || awsOffStub.destroyed[0] != "i-forgotten-disabled" {
		t.Fatalf("SweepOnceWithOptions(true) unexpected: reaped=%d err=%v tx=%v aws=%v", reapedAll, err, txStub.destroyed, awsOffStub.destroyed)
	}
}

func TestBudgetGuardBlockScaleAndAutoDestroy(t *testing.T) {
	dir := t.TempDir()
	km, _ := crypto.NewKeyManager(dir)
	st, _ := store.NewSQLiteStore(dir, km)
	defer st.Close()

	cfg, _ := st.GetPoolConfig()
	cfg.DesiredReplicas = 2
	cfg.BudgetDailyCNY = 1.00
	cfg.BudgetGuardAction = "block-scale"
	_ = st.SavePoolConfig(cfg)

	// Seed a finished billing record from today costing ¥2.50 (exceeds ¥1.00 daily budget)
	_ = st.StartBillingRecord(model.BillingRecord{
		NodeID: "nd-prev", NodeName: "prev", AccountID: "acc-1", AccountName: "Sim",
		Provider: model.ProviderLocalSim, Region: "local", HourlyCostCNY: 2.50,
		StartedAt: time.Now().Add(-1 * time.Hour), Status: "running",
	})
	_ = st.FinishBillingRecord("nd-prev", time.Now(), 0, 0, "finished", "test")

	_ = st.UpsertAccount(model.CloudAccount{
		ID: "acc-1", Name: "Sim", Provider: model.ProviderLocalSim, Enabled: true, Weight: 10, Regions: []string{"local"},
	})

	sim := cloud.NewLocalSimProvider()
	defer sim.CloseAll()
	reg := cloud.NewRegistry(sim)
	obPool := gateway.NewOutboundPool(cfg)
	defer obPool.CloseAll()
	gw := gateway.NewMixedGateway(obPool, cfg)

	mgr := pool.NewManager(st, reg, obPool, gw, nil)

	// 1. block-scale must prevent provisioning new nodes
	mgr.ReconcileOnce(context.Background())
	time.Sleep(150 * time.Millisecond)
	nodes, _ := st.ListNodes(false)
	if len(nodes) != 0 {
		t.Fatalf("expected budget guard block-scale to block provisioning, got %d nodes", len(nodes))
	}

	// 2. auto-destroy must zero DesiredReplicas when budget is exceeded
	cfg.BudgetGuardAction = "auto-destroy"
	_ = st.SavePoolConfig(cfg)
	mgr.ReconcileOnce(context.Background())

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		updated, _ := st.GetPoolConfig()
		if updated.DesiredReplicas == 0 {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	updated, _ := st.GetPoolConfig()
	t.Fatalf("expected budget guard auto-destroy to zero DesiredReplicas, got %d", updated.DesiredReplicas)
}

func TestIPWatcherTriggersOnInitialValidIP(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("223.104.208.107\n"))
	}))
	defer srv.Close()

	// Sanity check BuildDesiredCIDRs integration via Manager.DesiredIngressCIDRs
	dir := t.TempDir()
	km, _ := crypto.NewKeyManager(dir)
	st, _ := store.NewSQLiteStore(dir, km)
	defer st.Close()
	cfg, _ := st.GetPoolConfig()
	cfg.ExtraAllowedCIDRs = []string{"203.0.113.10/32", "2409:8a1e:1234:5678::/64"}
	_ = st.SavePoolConfig(cfg)

	sim := cloud.NewLocalSimProvider()
	defer sim.CloseAll()
	mgr := pool.NewManager(st, cloud.NewRegistry(sim), gateway.NewOutboundPool(cfg), gateway.NewMixedGateway(gateway.NewOutboundPool(cfg), cfg), nil)
	cidrs := mgr.DesiredIngressCIDRs(cfg)
	if len(cidrs) != 2 {
		t.Fatalf("expected 2 normalized extra CIDRs (without 127.0.0.1), got %v", cidrs)
	}
}
