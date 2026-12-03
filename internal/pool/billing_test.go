package pool

import (
	"math"
	"testing"
	"time"

	"phantomrelay/internal/cloud"
	"phantomrelay/internal/crypto"
	"phantomrelay/internal/gateway"
	"phantomrelay/internal/model"
	"phantomrelay/internal/store"
)

func TestBillingStoreAndSummary(t *testing.T) {
	dir := t.TempDir()
	km, err := crypto.NewKeyManager(dir)
	if err != nil {
		t.Fatalf("key manager: %v", err)
	}
	st, err := store.NewSQLiteStore(dir, km)
	if err != nil {
		t.Fatalf("sqlite store: %v", err)
	}
	defer st.Close()

	cfg, err := st.GetPoolConfig()
	if err != nil {
		t.Fatalf("get config: %v", err)
	}
	cfg.BudgetDailyCNY = 1.0
	cfg.BudgetMonthlyCNY = 50.0
	cfg.TrafficPriceCNYPerGB = 0.8
	if err := st.SavePoolConfig(cfg); err != nil {
		t.Fatalf("save config: %v", err)
	}

	now := time.Now()
	// 1. Finished node (ran 2 hours at ¥0.60/h = ¥1.20 compute, 1 GiB traffic at ¥0.80/GB = ¥0.80 traffic -> ¥2.00 total)
	started := now.Add(-2 * time.Hour)
	if err := st.StartBillingRecord(model.BillingRecord{
		NodeID:               "node-finished-1",
		NodeName:             "aliyun-hk-1",
		AccountID:            "acc-1",
		AccountName:          "Aliyun HK",
		Provider:             model.ProviderAliyun,
		Region:               "cn-hongkong",
		InstanceID:           "i-123",
		PublicIP:             "1.2.3.4",
		IsSpot:               true,
		HourlyCostCNY:        0.60,
		TrafficPriceCNYPerGB: 0.80,
		StartedAt:            started,
		Status:               "running",
	}); err != nil {
		t.Fatalf("start billing record: %v", err)
	}
	if err := st.UpdateBillingRecordIP("node-finished-1", "5.6.7.8"); err != nil {
		t.Fatalf("update ip: %v", err)
	}
	oneGiB := int64(1024 * 1024 * 1024)
	if err := st.FinishBillingRecord("node-finished-1", now, oneGiB/2, oneGiB/2, "finished", "manual"); err != nil {
		t.Fatalf("finish billing: %v", err)
	}

	// 2. Active running node (started 30m ago at ¥0.40/h)
	if err := st.StartBillingRecord(model.BillingRecord{
		NodeID:               "node-running-1",
		NodeName:             "aws-sg-1",
		AccountID:            "acc-2",
		AccountName:          "AWS SG",
		Provider:             model.ProviderAWS,
		Region:               "ap-southeast-1",
		InstanceID:           "i-aws-1",
		PublicIP:             "9.9.9.9",
		HourlyCostCNY:        0.40,
		TrafficPriceCNYPerGB: 0.80,
		StartedAt:            now.Add(-30 * time.Minute),
		Status:               "running",
	}); err != nil {
		t.Fatalf("start running billing record: %v", err)
	}

	obPool := gateway.NewOutboundPool(cfg)
	defer obPool.CloseAll()
	gw := gateway.NewMixedGateway(obPool, cfg)
	reg := cloud.NewRegistry(cloud.NewLocalSimProvider())
	mgr := NewManager(st, reg, obPool, gw, nil)

	sum, err := mgr.BillingSummary(7, 50)
	if err != nil {
		t.Fatalf("billing summary: %v", err)
	}
	if sum.ActiveNodes != 1 {
		t.Fatalf("expected 1 active node, got %d", sum.ActiveNodes)
	}
	if sum.TotalRecords != 2 {
		t.Fatalf("expected 2 total records, got %d", sum.TotalRecords)
	}
	if math.Abs(sum.CurrentHourlyRateCNY-0.40) > 1e-6 {
		t.Fatalf("expected hourly rate 0.40, got %f", sum.CurrentHourlyRateCNY)
	}
	// Finished (2.00) + Running (~0.20) = ~2.20
	if sum.TotalCostCNY < 2.15 || sum.TotalCostCNY > 2.25 {
		t.Fatalf("unexpected total cost: %f", sum.TotalCostCNY)
	}
	if !sum.DailyBudgetExceeded {
		t.Fatalf("expected DailyBudgetExceeded=true (today=%f, budget=%f)", sum.TodayCostCNY, sum.BudgetDailyCNY)
	}
	if sum.MonthlyBudgetExceeded {
		t.Fatalf("expected MonthlyBudgetExceeded=false")
	}
	if len(sum.ByProvider) != 2 {
		t.Fatalf("expected 2 provider breakdowns, got %d", len(sum.ByProvider))
	}
	if len(sum.DailySeries) != 7 {
		t.Fatalf("expected 7 daily points, got %d", len(sum.DailySeries))
	}

	// Clearing finished records must preserve running records
	if err := st.ClearFinishedBillingRecords(); err != nil {
		t.Fatalf("clear finished: %v", err)
	}
	recs, err := st.ListBillingRecords(50)
	if err != nil {
		t.Fatalf("list records: %v", err)
	}
	if len(recs) != 1 || recs[0].NodeID != "node-running-1" {
		t.Fatalf("expected only running record to remain, got %+v", recs)
	}
}
