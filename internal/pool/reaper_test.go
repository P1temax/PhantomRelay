package pool_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"phantomrelay/internal/cloud"
	"phantomrelay/internal/crypto"
	"phantomrelay/internal/model"
	"phantomrelay/internal/pool"
	"phantomrelay/internal/store"
)

type stubCloudProvider struct {
	ptype     model.ProviderType
	listErr   error
	instances []cloud.ManagedInstance

	mu        sync.Mutex
	destroyed []string
}

func (s *stubCloudProvider) Type() model.ProviderType { return s.ptype }
func (s *stubCloudProvider) CreateInstance(ctx context.Context, req cloud.ProvisionRequest) (*cloud.ProvisionResult, error) {
	return nil, errors.New("not implemented")
}
func (s *stubCloudProvider) DestroyInstance(ctx context.Context, acc model.CloudAccount, region, instanceID, eipID string) error {
	s.mu.Lock()
	s.destroyed = append(s.destroyed, instanceID)
	s.mu.Unlock()
	return nil
}
func (s *stubCloudProvider) SwapEIP(ctx context.Context, acc model.CloudAccount, node model.Node) (string, string, int, error) {
	return "", "", 0, errors.New("not implemented")
}
func (s *stubCloudProvider) RenewLease(ctx context.Context, acc model.CloudAccount, region, instanceID string, newReleaseAt time.Time) error {
	return nil
}
func (s *stubCloudProvider) SyncSecurityGroup(ctx context.Context, acc model.CloudAccount, region, oldIP, newIP string) error {
	return nil
}
func (s *stubCloudProvider) ListManagedInstances(ctx context.Context, acc model.CloudAccount) ([]cloud.ManagedInstance, error) {
	if s.listErr != nil {
		return nil, s.listErr
	}
	return s.instances, nil
}

func TestReaperGracePeriodOrphansExpiryAndIsolation(t *testing.T) {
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
	// Account 1: enabled AWS stub
	_ = st.UpsertAccount(model.CloudAccount{
		ID: "acc-aws", Name: "AWS", Provider: model.ProviderAWS,
		AccessKeyID: "k1", AccessKeySecret: "s1", Regions: []string{"ap-northeast-1"}, Enabled: true,
	})
	// Account 2: enabled Aliyun stub that returns API error (must not block AWS reaping)
	_ = st.UpsertAccount(model.CloudAccount{
		ID: "acc-ali-err", Name: "AliErr", Provider: model.ProviderAliyun,
		AccessKeyID: "k2", AccessKeySecret: "s2", Regions: []string{"cn-shanghai"}, Enabled: true,
	})
	// Account 3: disabled Tencent stub (must be skipped)
	_ = st.UpsertAccount(model.CloudAccount{
		ID: "acc-tx-off", Name: "TxOff", Provider: model.ProviderTencent,
		AccessKeyID: "k3", AccessKeySecret: "s3", Regions: []string{"ap-shanghai"}, Enabled: false,
	})

	// Seed 2 tracked nodes in SQLite
	_ = st.UpsertNode(model.Node{
		ID: "nd-live", Name: "live", AccountID: "acc-aws", Provider: model.ProviderAWS,
		Region: "ap-northeast-1", InstanceID: "i-tracked-healthy", Status: model.StatusActive,
		AutoReleaseAt: now.Add(time.Hour),
	})
	_ = st.UpsertNode(model.Node{
		ID: "nd-exp", Name: "exp", AccountID: "acc-aws", Provider: model.ProviderAWS,
		Region: "ap-northeast-1", InstanceID: "i-tracked-expired", Status: model.StatusActive,
		AutoReleaseAt: now.Add(-10 * time.Minute),
	})

	awsStub := &stubCloudProvider{
		ptype: model.ProviderAWS,
		instances: []cloud.ManagedInstance{
			// 1. Tracked & not expired -> KEEP
			{InstanceID: "i-tracked-healthy", Region: "ap-northeast-1", Status: "running", CreatedAt: now.Add(-20 * time.Minute), ExpireAt: now.Add(time.Hour)},
			// 2. Tracked & expired -> REAP
			{InstanceID: "i-tracked-expired", Region: "ap-northeast-1", Status: "running", CreatedAt: now.Add(-2 * time.Hour), ExpireAt: now.Add(-5 * time.Minute)},
			// 3. Untracked & freshly booted (< 3m grace period) -> KEEP
			{InstanceID: "i-fresh-grace", Region: "ap-northeast-1", Status: "running", CreatedAt: now.Add(-90 * time.Second), ExpireAt: now.Add(time.Hour)},
			// 4. Untracked & old orphan (> 3m) -> REAP
			{InstanceID: "i-old-orphan", Region: "ap-northeast-1", Status: "running", CreatedAt: now.Add(-15 * time.Minute), ExpireAt: now.Add(time.Hour)},
			// 5. Already terminating / pending / stopping -> SKIP
			{InstanceID: "i-terminating", Region: "ap-northeast-1", Status: "TERMINATING", CreatedAt: now.Add(-30 * time.Minute)},
			{InstanceID: "i-pending", Region: "ap-northeast-1", Status: "PENDING", CreatedAt: now.Add(-30 * time.Minute)},
			{InstanceID: "i-stopping", Region: "ap-northeast-1", Status: "Stopping", CreatedAt: now.Add(-30 * time.Minute)},
		},
	}
	aliErrStub := &stubCloudProvider{
		ptype:   model.ProviderAliyun,
		listErr: errors.New("simulated cloud API timeout"),
	}
	txOffStub := &stubCloudProvider{
		ptype: model.ProviderTencent,
		instances: []cloud.ManagedInstance{
			{InstanceID: "i-disabled-account", Region: "ap-shanghai", Status: "RUNNING", CreatedAt: now.Add(-1 * time.Hour)},
		},
	}

	reg := cloud.NewRegistry(awsStub, aliErrStub, txOffStub)
	var events []string
	reaper := pool.NewReaper(st, reg, func(level, category, nodeID, msg string) {
		events = append(events, level+":"+msg)
	})

	reaped, err := reaper.SweepOnce(context.Background())
	if err != nil {
		t.Fatalf("SweepOnce failed: %v", err)
	}
	if reaped != 2 {
		t.Fatalf("expected exactly 2 reaped instances, got %d (destroyed=%v)", reaped, awsStub.destroyed)
	}

	gotSet := make(map[string]bool)
	for _, id := range awsStub.destroyed {
		gotSet[id] = true
	}
	if !gotSet["i-tracked-expired"] || !gotSet["i-old-orphan"] {
		t.Fatalf("expected i-tracked-expired and i-old-orphan to be reaped, got %v", awsStub.destroyed)
	}
	if gotSet["i-fresh-grace"] {
		t.Fatalf("reaper killed freshly booted instance within 3m grace period!")
	}
	if len(txOffStub.destroyed) != 0 {
		t.Fatalf("reaper touched disabled account instances: %v", txOffStub.destroyed)
	}
	if len(events) != 2 {
		t.Fatalf("expected 2 reaper audit events, got %d", len(events))
	}
}
