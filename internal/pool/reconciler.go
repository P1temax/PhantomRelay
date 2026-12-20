package pool

import (
	"context"
	"fmt"
	"math/rand"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"phantomrelay/internal/cloud"
	"phantomrelay/internal/crypto"
	"phantomrelay/internal/gateway"
	"phantomrelay/internal/model"
	"phantomrelay/internal/store"
)

type EventHook func(ev model.AuditEvent)

type provisionIntent struct {
	AccountID string
	Region    string
	Priority  int // < 0 means auto-assign next priority
}

// Manager orchestrates the desired-state Reconciler, active HealthChecker,
// Lease Renewer, EIP rotation, and emergency teardown.
type Manager struct {
	store     *store.Store
	providers *cloud.Registry
	pool      *gateway.OutboundPool
	gw        *gateway.MixedGateway
	ipWatcher *PublicIPWatcher
	reaper    *Reaper

	onEvent EventHook

	reconcileMu       sync.Mutex
	inFlight          int
	surgeCount        int
	swappingCount     int
	pendingSlots      []provisionIntent
	replacedBadNodes  map[string]bool
	rotateMu          sync.Mutex
	rotating          bool
	rotatingNodes     map[string]bool
	lastBudgetAlertAt time.Time
	startedAt         time.Time
}

func NewManager(st *store.Store, reg *cloud.Registry, obPool *gateway.OutboundPool, gw *gateway.MixedGateway, onEvent EventHook) *Manager {
	m := &Manager{
		store:            st,
		providers:        reg,
		pool:             obPool,
		gw:               gw,
		onEvent:          onEvent,
		replacedBadNodes: make(map[string]bool),
		rotatingNodes:    make(map[string]bool),
		startedAt:        time.Now(),
	}
	m.ipWatcher = NewPublicIPWatcher(m.handleLocalIPChanged)
	m.reaper = NewReaper(st, reg, m.Emit)
	return m
}

func (m *Manager) Emit(level, category, nodeID, msg string) {
	ev, err := m.store.AppendEvent(level, category, nodeID, msg)
	if err == nil && m.onEvent != nil {
		m.onEvent(ev)
	}
}

func (m *Manager) LocalPublicIP() string {
	return m.ipWatcher.CurrentIP()
}

func (m *Manager) EgressSnapshot() EgressSnapshot {
	return m.ipWatcher.CurrentSnapshot()
}

func (m *Manager) DesiredIngressCIDRs(cfg model.PoolConfig) []string {
	snap := m.ipWatcher.CurrentSnapshot()
	return cloud.BuildDesiredCIDRs(
		snap.DirectIPv4,
		snap.OverseasIPv4,
		snap.DirectIPv6,
		cfg.SyncIPv6Ingress,
		cfg.ExtraAllowedCIDRs,
	)
}

type SecurityGroupSyncReport struct {
	Egress        EgressSnapshot `json:"egress"`
	AllowedCIDRs  []string       `json:"allowed_cidrs"`
	SyncedTargets int            `json:"synced_targets"`
	FailedTargets int            `json:"failed_targets"`
	Errors        []string       `json:"errors,omitempty"`
}

func (m *Manager) UptimeSeconds() int64 {
	return int64(time.Since(m.startedAt).Seconds())
}

func (m *Manager) CheckAccount(ctx context.Context, accountID string) (*cloud.AccountCheckResult, error) {
	acc, err := m.store.GetAccount(accountID, true)
	if err != nil {
		return nil, fmt.Errorf("load account: %w", err)
	}
	if acc.Provider == model.ProviderLocalSim {
		return &cloud.AccountCheckResult{
			OK:       true,
			Provider: string(acc.Provider),
			Message:  "本地 sing-box 仿真沙箱运行就绪（无需云端 AK/SK）",
		}, nil
	}
	prov, err := m.providers.Get(acc.Provider)
	if err != nil {
		return nil, err
	}
	checker, ok := prov.(cloud.AccountChecker)
	if !ok {
		return &cloud.AccountCheckResult{
			OK:       true,
			Provider: string(acc.Provider),
			Message:  "该云厂商暂不支持自动余额查询，请创建测试节点验证权限",
		}, nil
	}
	res, err := checker.CheckAccount(ctx, acc)
	if err != nil {
		return nil, err
	}
	if res.OK {
		if sc, ok := prov.(cloud.SpotChecker); ok {
			region := ""
			if len(acc.Regions) > 0 {
				region = acc.Regions[0]
			}
			if spotRes, sErr := sc.CheckSpotEligibility(ctx, acc, region); sErr == nil && spotRes != nil {
				res.SpotCheck = spotRes
			}
		}
		msg := fmt.Sprintf("云账号校验通过: %s (%s)", acc.Name, acc.Provider)
		if res.AvailableAmount != nil {
			msg += fmt.Sprintf(" · 可用余额 %.2f %s", *res.AvailableAmount, res.Currency)
		}
		m.Emit("success", "cloud", "", msg)
	} else {
		m.Emit("error", "cloud", "", fmt.Sprintf("云账号校验失败 (%s): %s", acc.Name, res.Message))
	}
	return res, nil
}

func (m *Manager) CheckAccountSpot(ctx context.Context, req model.CloudAccount, region string) (*cloud.SpotCheckResult, error) {
	acc := req
	if acc.ID != "" {
		if existing, err := m.store.GetAccount(acc.ID, true); err == nil {
			if acc.Provider == "" {
				acc.Provider = existing.Provider
			}
			if acc.AccessKeyID == "" {
				acc.AccessKeyID = existing.AccessKeyID
			}
			if acc.AccessKeySecret == "" {
				acc.AccessKeySecret = existing.AccessKeySecret
			}
			if len(acc.Regions) == 0 {
				acc.Regions = existing.Regions
			}
			if acc.InstanceType == "" {
				acc.InstanceType = existing.InstanceType
			}
			if acc.ImageID == "" {
				acc.ImageID = existing.ImageID
			}
		}
	}
	if region == "" && len(acc.Regions) > 0 {
		region = acc.Regions[0]
	}
	prov, err := m.providers.Get(acc.Provider)
	if err != nil {
		return nil, err
	}
	sc, ok := prov.(cloud.SpotChecker)
	if !ok {
		return &cloud.SpotCheckResult{
			Supported: false,
			Region:    region,
			Message:   fmt.Sprintf("云厂商 %s 暂不支持抢占式实例检测", acc.Provider),
		}, nil
	}
	return sc.CheckSpotEligibility(ctx, acc, region)
}

func (m *Manager) ListProviderRegions(ctx context.Context, req model.CloudAccount) ([]cloud.RegionInfo, error) {
	acc := req
	if acc.ID != "" {
		if existing, err := m.store.GetAccount(acc.ID, true); err == nil {
			if acc.Provider == "" {
				acc.Provider = existing.Provider
			}
			if acc.AccessKeyID == "" {
				acc.AccessKeyID = existing.AccessKeyID
			}
			if acc.AccessKeySecret == "" {
				acc.AccessKeySecret = existing.AccessKeySecret
			}
		}
	}
	prov, err := m.providers.Get(acc.Provider)
	if err != nil {
		return nil, err
	}
	lister, ok := prov.(cloud.RegionLister)
	if !ok {
		return nil, fmt.Errorf("云厂商 %s 暂不支持自动拉取可用地域", acc.Provider)
	}
	return lister.ListRegions(ctx, acc)
}

func (m *Manager) Start(ctx context.Context) {
	// Restore existing persisted non-destroyed nodes (e.g. real cloud nodes surviving restart)
	m.restoreExistingNodes()

	// Synchronously probe egress IPs with a short timeout before starting reconciler so initial
	// VM provisioning never falls back to 127.0.0.1/32 due to a startup race.
	initCtx, initCancel := context.WithTimeout(ctx, 3500*time.Millisecond)
	m.ipWatcher.RefreshSilent(initCtx)
	initCancel()

	// If cloud nodes survived restart and auto-sync is on, reconcile SG rules against current egress IPs.
	if cfg, err := m.store.GetPoolConfig(); err == nil && cfg.AutoSyncPublicIP {
		if nodes, nErr := m.store.ListNodes(false); nErr == nil {
			hasCloudNode := false
			for _, n := range nodes {
				if n.Provider != model.ProviderLocalSim && n.Status != model.StatusDestroyed && n.Status != model.StatusFailed {
					hasCloudNode = true
					break
				}
			}
			if hasCloudNode {
				go func() {
					syncCtx, cancel := context.WithTimeout(ctx, 25*time.Second)
					defer cancel()
					m.SyncAllSecurityGroups(syncCtx, false)
				}()
			}
		}
	}

	go m.ipWatcher.Start(ctx)
	go m.reaper.Start(ctx)
	go m.reconcileLoop(ctx)
	go m.healthLoop(ctx)
	go m.leaseRenewLoop(ctx)
	go m.rotationLoop(ctx)
}

func (m *Manager) restoreExistingNodes() {
	nodes, err := m.store.ListNodes(false)
	if err != nil {
		return
	}
	cfg, _ := m.store.GetPoolConfig()
	for _, n := range nodes {
		// Local-sim nodes do not survive process restarts; mark destroyed so Reconciler spins fresh ones cleanly,
		// while preserving each node's region/account slot across restarts.
		if n.Provider == model.ProviderLocalSim {
			if n.Status != model.StatusDestroyed && n.Status != model.StatusFailed {
				m.reconcileMu.Lock()
				m.pendingSlots = append(m.pendingSlots, provisionIntent{
					AccountID: n.AccountID,
					Region:    n.Region,
					Priority:  n.Priority,
				})
				m.reconcileMu.Unlock()
			}
			n.Status = model.StatusDestroyed
			_ = m.store.UpsertNode(n)
			_ = m.store.FinishIPRecord(n, n.PublicIP, "released", "进程重启释放", n.TotalConns, n.BytesTx, n.BytesRx)
			_ = m.store.FinishBillingRecord(n.ID, time.Now(), n.BytesTx, n.BytesRx, "finished", "进程重启释放")
			continue
		}
		switch n.Status {
		case model.StatusActive:
			if err := m.pool.AddOrReplace(n); err != nil {
				n.Status = model.StatusTainted
				n.LastError = err.Error()
				_ = m.store.UpsertNode(n)
			} else {
				_ = m.store.RecordIPStart(n, "重启恢复")
				nodeCopy := n
				go m.startBillingForNode(context.Background(), nodeCopy, "", cfg)
			}
		case model.StatusChecking, model.StatusBooting:
			if n.PublicIP != "" && n.ListenPort > 0 {
				nodeCopy := n
				go m.resumeCheckingNode(nodeCopy)
			} else {
				n.Status = model.StatusFailed
				n.LastError = "进程重启时节点尚未就绪，自动清理补位"
				_ = m.store.UpsertNode(n)
			}
		case model.StatusPending, model.StatusCreating, model.StatusDraining, model.StatusTerminating:
			// Interrupted mid-lifecycle across restart; mark failed so Reconciler cleans up and replaces it.
			n.Status = model.StatusFailed
			n.LastError = "进程重启中断节点生命周期，自动清理补位"
			_ = m.store.UpsertNode(n)
		}
	}
}

func probeNodeReadiness(ctx context.Context, node model.Node, attempts int, interval time.Duration) (int64, bool) {
	host := node.DialHost
	if host == "" {
		host = node.PublicIP
	}
	if attempts < 1 {
		attempts = 1
	}
	for i := 0; i < attempts; i++ {
		if ctx.Err() != nil {
			return 0, false
		}
		if rtt, err := gateway.ProbeTCPPort(ctx, host, node.ListenPort); err == nil {
			return rtt, true
		}
		if i+1 < attempts {
			select {
			case <-ctx.Done():
				return 0, false
			case <-time.After(interval):
			}
		}
	}
	return 0, false
}

func (m *Manager) probeNewNodeReadiness(ctx context.Context, node model.Node, attempts int, interval time.Duration) (int64, bool) {
	if node.Protocol != model.ProtocolHysteria2 {
		return probeNodeReadiness(ctx, node, attempts, interval)
	}
	// Hysteria2 is UDP/QUIC-only: attach as StatusChecking (ready=false, hidden from ActiveSlots)
	// so ProbeHealth can exercise the real QUIC tunnel before exposing the node to live routing.
	checkingNode := node
	checkingNode.Status = model.StatusChecking
	if err := m.pool.AddOrReplace(checkingNode); err != nil {
		return 0, false
	}
	if attempts < 1 {
		attempts = 1
	}
	for i := 0; i < attempts; i++ {
		if ctx.Err() != nil {
			m.pool.DrainAndRemove(node.ID, time.Second)
			return 0, false
		}
		if slot := m.pool.Get(node.ID); slot != nil {
			if rtt, err := slot.ProbeHealth(ctx, false); err == nil {
				return rtt, true
			}
		}
		if i+1 < attempts {
			select {
			case <-ctx.Done():
				m.pool.DrainAndRemove(node.ID, time.Second)
				return 0, false
			case <-time.After(interval):
			}
		}
	}
	m.pool.DrainAndRemove(node.ID, time.Second)
	return 0, false
}

func (m *Manager) resumeCheckingNode(node model.Node) {
	attempts := 20
	if time.Since(node.CreatedAt) > 5*time.Minute {
		attempts = 3
	}
	// Probe readiness (TCP or Hysteria2 QUIC) BEFORE exposing the outbound slot to gateway routing
	latMs, ready := m.probeNewNodeReadiness(context.Background(), node, attempts, 3*time.Second)
	if !ready {
		node.Status = model.StatusFailed
		node.LastError = "重启后探活仍不可达，自动清理补位"
		_ = m.store.UpsertNode(node)
		m.Emit("warn", "health", node.ID, fmt.Sprintf("节点 %s (%s) 重启恢复探活失败，已标记清理补位", node.Name, node.PublicIP))
		return
	}
	cfg, _ := m.store.GetPoolConfig()
	node.Status = model.StatusActive
	node.LatencyMs = latMs
	node.LastHealthAt = time.Now()
	node.LastError = ""
	if cfg.RotationEnabled && node.NextRotateAt == nil {
		t := time.Now().Add(rotationIntervalDuration(cfg))
		node.NextRotateAt = &t
	}
	if err := m.pool.AddOrReplace(node); err != nil {
		node.Status = model.StatusFailed
		node.LastError = fmt.Sprintf("重启恢复 Outbound 失败: %v", err)
		_ = m.store.UpsertNode(node)
		return
	}
	_ = m.store.UpsertNode(node)
	_ = m.store.RecordIPStart(node, "重启恢复就绪")
	if slot := m.pool.Get(node.ID); slot != nil {
		slot.SetLatencyMs(latMs)
	}
	m.Emit("success", "reconciler", node.ID, fmt.Sprintf("节点 %s 重启恢复上线 [出口IP: %s | 延迟: %dms]", node.Name, node.PublicIP, latMs))
}

func (m *Manager) handleLocalIPChanged(oldSnap, newSnap EgressSnapshot) {
	cfg, err := m.store.GetPoolConfig()
	if err != nil || !cfg.AutoSyncPublicIP {
		return
	}
	oldCIDRs := cloud.BuildDesiredCIDRs(oldSnap.DirectIPv4, oldSnap.OverseasIPv4, oldSnap.DirectIPv6, cfg.SyncIPv6Ingress, cfg.ExtraAllowedCIDRs)
	newCIDRs := cloud.BuildDesiredCIDRs(newSnap.DirectIPv4, newSnap.OverseasIPv4, newSnap.DirectIPv6, cfg.SyncIPv6Ingress, cfg.ExtraAllowedCIDRs)
	if len(newCIDRs) == 0 || strings.Join(oldCIDRs, ",") == strings.Join(newCIDRs, ",") {
		return
	}
	m.Emit("warn", "security", "", fmt.Sprintf("检测到本机出口公网 IP 变更，正在同步云主机安全组白名单 [%s]", strings.Join(newCIDRs, ", ")))
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	m.SyncAllSecurityGroups(ctx, false)
}

// SyncAllSecurityGroups refreshes egress IPs (when refreshFirst is true) and concurrently
// reconciles security groups across all enabled real cloud accounts and regions.
func (m *Manager) SyncAllSecurityGroups(ctx context.Context, refreshFirst bool) SecurityGroupSyncReport {
	if refreshFirst {
		rCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		m.ipWatcher.RefreshSilent(rCtx)
		cancel()
	}
	cfg, _ := m.store.GetPoolConfig()
	snap := m.ipWatcher.CurrentSnapshot()
	desiredCIDRs := m.DesiredIngressCIDRs(cfg)
	report := SecurityGroupSyncReport{
		Egress:       snap,
		AllowedCIDRs: desiredCIDRs,
	}
	if len(desiredCIDRs) == 0 {
		return report
	}
	accounts, err := m.store.ListAccounts(true)
	if err != nil {
		report.Errors = append(report.Errors, err.Error())
		return report
	}

	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, acc := range accounts {
		if !acc.Enabled || acc.Provider == model.ProviderLocalSim {
			continue
		}
		prov, pErr := m.providers.Get(acc.Provider)
		if pErr != nil {
			continue
		}
		for _, region := range acc.Regions {
			wg.Add(1)
			go func(a model.CloudAccount, reg string, p cloud.Provider) {
				defer wg.Done()
				subCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
				defer cancel()
				var syncErr error
				if cidrSyncer, ok := p.(cloud.SecurityGroupCIDRSyncer); ok {
					syncErr = cidrSyncer.SyncSecurityGroupCIDRs(subCtx, a, reg, desiredCIDRs)
				} else {
					syncErr = p.SyncSecurityGroup(subCtx, a, reg, "", snap.DirectIPv4)
				}
				mu.Lock()
				defer mu.Unlock()
				if syncErr != nil {
					report.FailedTargets++
					msg := fmt.Sprintf("安全组同步失败 (%s/%s): %v", a.Provider, reg, syncErr)
					report.Errors = append(report.Errors, msg)
					m.Emit("error", "security", "", msg)
				} else {
					report.SyncedTargets++
					m.Emit("success", "security", "", fmt.Sprintf("安全组白名单已对齐 [%s] (%s/%s)", strings.Join(desiredCIDRs, ", "), a.Provider, reg))
				}
			}(acc, region, prov)
		}
	}
	wg.Wait()
	return report
}

func (m *Manager) reconcileLoop(ctx context.Context) {
	// Immediate reconcile on startup
	m.ReconcileOnce(ctx)
	ticker := time.NewTicker(3 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			m.ReconcileOnce(ctx)
		}
	}
}

func (m *Manager) ReconcileOnce(ctx context.Context) {
	m.reconcileMu.Lock()
	defer m.reconcileMu.Unlock()

	cfg, err := m.store.GetPoolConfig()
	if err != nil {
		return
	}
	nodes, err := m.store.ListNodes(false)
	if err != nil {
		return
	}

	var healthyOrBooting []model.Node
	var taintedOrFailed []model.Node
	now := time.Now()
	for _, n := range nodes {
		switch n.Status {
		case model.StatusPending, model.StatusCreating, model.StatusBooting, model.StatusChecking:
			// Watchdog: if a node stays stuck in creating/booting/checking for >6 minutes without progress,
			// mark it failed so it gets terminated and replaced automatically.
			if !n.UpdatedAt.IsZero() && now.Sub(n.UpdatedAt) > 6*time.Minute {
				n.Status = model.StatusFailed
				n.LastError = "节点启动/探活超时卡死，自动清理补位"
				_ = m.store.UpsertNode(n)
				m.Emit("warn", "health", n.ID, fmt.Sprintf("节点 %s (%s) 长时间卡在启动/探活状态，自动清理补位", n.Name, n.PublicIP))
				taintedOrFailed = append(taintedOrFailed, n)
				continue
			}
			healthyOrBooting = append(healthyOrBooting, n)
		case model.StatusActive:
			healthyOrBooting = append(healthyOrBooting, n)
		case model.StatusTainted, model.StatusFailed:
			taintedOrFailed = append(taintedOrFailed, n)
		}
	}

	// Prune stale entries from replacedBadNodes and preserve region/account intents for newly failed/tainted nodes
	liveIDs := make(map[string]struct{}, len(nodes))
	for _, n := range nodes {
		liveIDs[n.ID] = struct{}{}
	}
	for id := range m.replacedBadNodes {
		if _, exists := liveIDs[id]; !exists {
			delete(m.replacedBadNodes, id)
		}
	}

	// Clean up tainted/failed nodes asynchronously and remember their exact region/account/priority for replacement
	for _, bad := range taintedOrFailed {
		if !m.replacedBadNodes[bad.ID] {
			m.replacedBadNodes[bad.ID] = true
			if bad.Region != "" || bad.AccountID != "" {
				m.pendingSlots = append(m.pendingSlots, provisionIntent{
					AccountID: bad.AccountID,
					Region:    bad.Region,
					Priority:  bad.Priority,
				})
			}
		}
		nodeCopy := bad
		go m.TerminateNode(context.Background(), nodeCopy.ID, "节点异常/熔断自动清理")
	}

	current := len(healthyOrBooting) + m.inFlight + m.swappingCount
	desired := cfg.DesiredReplicas
	if desired < 0 {
		desired = 0
	}

	// Budget hard-guard enforcement: block scale-out or auto-destroy when daily/monthly cap is exceeded.
	if cfg.BudgetDailyCNY > 0 || cfg.BudgetMonthlyCNY > 0 {
		if bSum, bErr := m.BillingSummary(1, 1); bErr == nil && (bSum.DailyBudgetExceeded || bSum.MonthlyBudgetExceeded) {
			switch cfg.BudgetGuardAction {
			case "auto-destroy":
				if desired > 0 || len(healthyOrBooting) > 0 {
					m.Emit("error", "reaper", "", fmt.Sprintf("预算超限触发硬熔断（日消费 ¥%.2f / 月消费 ¥%.2f），自动归零并销毁全部托管节点！", bSum.TodayCostCNY, bSum.MonthCostCNY))
					go func() {
						dCtx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
						defer cancel()
						_, _ = m.EmergencyDestroyAll(dCtx)
					}()
				}
				return
			case "block-scale":
				if current < desired {
					if time.Since(m.lastBudgetAlertAt) > time.Minute {
						m.lastBudgetAlertAt = time.Now()
						m.Emit("warn", "reconciler", "", fmt.Sprintf("预算已超限（日消费 ¥%.2f / 月消费 ¥%.2f），已触发熔断阻止自动扩容", bSum.TodayCostCNY, bSum.MonthCostCNY))
					}
					return
				}
			}
		}
	}

	if current < desired {
		deficit := desired - current
		accounts, err := m.store.ListAccounts(true)
		if err != nil {
			return
		}
		var enabledAccs []model.CloudAccount
		for _, a := range accounts {
			if a.Enabled {
				enabledAccs = append(enabledAccs, a)
			}
		}
		if len(enabledAccs) == 0 {
			return
		}
		// Limit burst provisioning to 4 per tick for smooth rate control
		if deficit > 4 {
			deficit = 4
		}
		projectedNodes := make([]model.Node, len(nodes), len(nodes)+deficit)
		copy(projectedNodes, nodes)
		for i := 0; i < deficit; i++ {
			var intent provisionIntent
			hasIntent := false
			if len(m.pendingSlots) > 0 {
				intent = m.pendingSlots[0]
				m.pendingSlots = m.pendingSlots[1:]
				hasIntent = true
			}

			var acc *model.CloudAccount
			region := ""
			priority := -1
			if hasIntent {
				if intent.Priority >= 0 {
					priority = intent.Priority
				}
				region = strings.TrimSpace(intent.Region)
				if intent.AccountID != "" {
					acc = pickAccountByID(enabledAccs, projectedNodes, intent.AccountID)
					if acc == nil && accountExistsIn(enabledAccs, intent.AccountID) {
						// Account is enabled but temporarily at MaxInstances (e.g. failed node still terminating);
						// keep the region-pinned intent queued for the next tick.
						m.pendingSlots = append([]provisionIntent{intent}, m.pendingSlots...)
						break
					}
				}
				if acc == nil && region != "" {
					var anyConfigured bool
					acc, anyConfigured = pickAccountForRegion(enabledAccs, projectedNodes, region)
					if acc == nil && anyConfigured {
						m.pendingSlots = append([]provisionIntent{intent}, m.pendingSlots...)
						break
					}
				}
				if acc == nil {
					// Original account/region no longer enabled; fall back so pool never permanently deadlocks
					region = ""
					acc = pickWeightedAccount(enabledAccs, projectedNodes)
				}
			} else {
				acc = pickWeightedAccount(enabledAccs, projectedNodes)
			}
			if acc == nil {
				break
			}
			if region == "" {
				region = defaultRegionForAccount(*acc)
			}
			projectedNodes = append(projectedNodes, model.Node{
				AccountID: acc.ID,
				Region:    region,
				Status:    model.StatusCreating,
			})
			m.inFlight++
			go m.provisionNodeWithIntent(ctx, cfg, *acc, region, priority)
		}
	} else {
		if len(m.pendingSlots) > 0 {
			m.pendingSlots = nil
		}
		if len(healthyOrBooting) > desired+m.surgeCount {
			// Graceful scale down: pick lowest priority (largest Priority value) or oldest active nodes.
			// Respect m.surgeCount so temporary Make-Before-Break replacement nodes are never scaled down prematurely.
			excess := len(healthyOrBooting) - (desired + m.surgeCount)
			sort.Slice(healthyOrBooting, func(i, j int) bool {
				if healthyOrBooting[i].Priority != healthyOrBooting[j].Priority {
					return healthyOrBooting[i].Priority > healthyOrBooting[j].Priority
				}
				return healthyOrBooting[i].CreatedAt.Before(healthyOrBooting[j].CreatedAt)
			})
			for i := 0; i < excess && i < len(healthyOrBooting); i++ {
				targetID := healthyOrBooting[i].ID
				go m.TerminateNode(context.Background(), targetID, "缩容至用户期望副本数")
			}
		}
	}
}

// AddNodes explicitly provisions count new nodes pinned to the user-selected region
// (and optional cloud account), bumping DesiredReplicas atomically.
func (m *Manager) AddNodes(ctx context.Context, accountID, region string, count int) (int, string, int, error) {
	if count < 1 {
		count = 1
	}
	if count > 20 {
		count = 20
	}
	accountID = strings.TrimSpace(accountID)
	region = strings.TrimSpace(region)

	accounts, err := m.store.ListAccounts(true)
	if err != nil {
		return 0, "", 0, err
	}
	var enabledAccs []model.CloudAccount
	for _, a := range accounts {
		if a.Enabled {
			enabledAccs = append(enabledAccs, a)
		}
	}
	if len(enabledAccs) == 0 {
		return 0, "", 0, fmt.Errorf("当前没有已启用的云账号，请先在多云凭证中启用至少一个账号")
	}

	m.reconcileMu.Lock()
	nodes, err := m.store.ListNodes(false)
	if err != nil {
		m.reconcileMu.Unlock()
		return 0, "", 0, err
	}
	counts := activeAccountCounts(nodes)
	for _, p := range m.pendingSlots {
		if p.AccountID != "" {
			counts[p.AccountID]++
		}
	}

	resolvedRegion := region
	if accountID != "" {
		var chosen *model.CloudAccount
		for i := range enabledAccs {
			if enabledAccs[i].ID == accountID {
				chosen = &enabledAccs[i]
				break
			}
		}
		if chosen == nil {
			m.reconcileMu.Unlock()
			return 0, "", 0, fmt.Errorf("指定的云账号不存在或未启用")
		}
		if resolvedRegion == "" {
			resolvedRegion = defaultRegionForAccount(*chosen)
		}
		if chosen.MaxInstances > 0 && counts[chosen.ID]+count > chosen.MaxInstances {
			m.reconcileMu.Unlock()
			return 0, "", 0, fmt.Errorf("云账号 %s 实例上限为 %d，当前已有 %d 台，无法再新增 %d 台", chosen.Name, chosen.MaxInstances, counts[chosen.ID], count)
		}
	} else {
		if resolvedRegion == "" {
			m.reconcileMu.Unlock()
			return 0, "", 0, fmt.Errorf("请选择要创建节点的目标地域")
		}
		var matching []model.CloudAccount
		for _, a := range enabledAccs {
			if accountSupportsRegion(a, resolvedRegion) {
				matching = append(matching, a)
			}
		}
		if len(matching) == 0 {
			m.reconcileMu.Unlock()
			return 0, "", 0, fmt.Errorf("当前没有已启用的云账号配置了地域 %s", resolvedRegion)
		}
		remainingCap := 0
		unlimited := false
		for _, a := range matching {
			if a.MaxInstances <= 0 {
				unlimited = true
				break
			}
			if rem := a.MaxInstances - counts[a.ID]; rem > 0 {
				remainingCap += rem
			}
		}
		if !unlimited && remainingCap < count {
			m.reconcileMu.Unlock()
			return 0, "", 0, fmt.Errorf("地域 %s 可用实例配额不足（剩余 %d 台，请求新增 %d 台）", resolvedRegion, remainingCap, count)
		}
	}

	cfg, err := m.store.GetPoolConfig()
	if err != nil {
		m.reconcileMu.Unlock()
		return 0, "", 0, err
	}
	if (cfg.BudgetDailyCNY > 0 || cfg.BudgetMonthlyCNY > 0) &&
		(cfg.BudgetGuardAction == "block-scale" || cfg.BudgetGuardAction == "auto-destroy") {
		if bSum, bErr := m.BillingSummary(1, 1); bErr == nil && (bSum.DailyBudgetExceeded || bSum.MonthlyBudgetExceeded) {
			m.reconcileMu.Unlock()
			return 0, "", 0, fmt.Errorf("已触发预算超限保护（日消费 ¥%.2f / 月消费 ¥%.2f），已阻止新增节点", bSum.TodayCostCNY, bSum.MonthCostCNY)
		}
	}
	if cfg.DesiredReplicas+count > 100 {
		m.reconcileMu.Unlock()
		return 0, "", 0, fmt.Errorf("期望节点总数不能超过 100 台")
	}

	cfg.DesiredReplicas += count
	if err := m.store.SavePoolConfig(cfg); err != nil {
		m.reconcileMu.Unlock()
		return 0, "", 0, err
	}
	for i := 0; i < count; i++ {
		m.pendingSlots = append(m.pendingSlots, provisionIntent{
			AccountID: accountID,
			Region:    resolvedRegion,
			Priority:  -1,
		})
	}
	m.reconcileMu.Unlock()

	m.gw.UpdateConfig(cfg)
	m.Emit("info", "reconciler", "", fmt.Sprintf("用户新增 %d 台节点 [目标地域: %s]，期望规模更新为 %d 台", count, resolvedRegion, cfg.DesiredReplicas))
	go m.ReconcileOnce(context.Background())
	go m.SyncRotationSchedules()
	return count, resolvedRegion, cfg.DesiredReplicas, nil
}

// QueueScaleIntents records explicit region/account preferences when scaling up via /pool/scale,
// or trims excess queued intents when scaling down.
func (m *Manager) QueueScaleIntents(accountID, region string, delta int) {
	accountID = strings.TrimSpace(accountID)
	region = strings.TrimSpace(region)
	m.reconcileMu.Lock()
	defer m.reconcileMu.Unlock()
	if delta > 0 && (accountID != "" || region != "") {
		for i := 0; i < delta; i++ {
			m.pendingSlots = append(m.pendingSlots, provisionIntent{
				AccountID: accountID,
				Region:    region,
				Priority:  -1,
			})
		}
	} else if delta < 0 && len(m.pendingSlots) > 0 {
		keep := len(m.pendingSlots) + delta
		if keep < 0 {
			keep = 0
		}
		m.pendingSlots = m.pendingSlots[:keep]
	}
}

// RemoveNodeAndShrink permanently removes a specific node and decrements DesiredReplicas by 1
// so Reconciler does not spin up a replacement.
func (m *Manager) RemoveNodeAndShrink(ctx context.Context, nodeID string) error {
	m.reconcileMu.Lock()
	nodes, err := m.store.ListNodes(false)
	if err != nil {
		m.reconcileMu.Unlock()
		return err
	}
	var target *model.Node
	for i := range nodes {
		if nodes[i].ID == nodeID {
			target = &nodes[i]
			break
		}
	}
	if target == nil || target.Status == model.StatusTerminating || target.Status == model.StatusDestroyed {
		m.reconcileMu.Unlock()
		return nil
	}
	if cfg, cfgErr := m.store.GetPoolConfig(); cfgErr == nil {
		if cfg.DesiredReplicas > 0 {
			cfg.DesiredReplicas--
			_ = m.store.SavePoolConfig(cfg)
			m.gw.UpdateConfig(cfg)
		}
		if cfg.DesiredReplicas == 0 {
			m.pendingSlots = nil
		}
	}
	m.reconcileMu.Unlock()
	return m.TerminateNode(ctx, nodeID, "用户移除节点并缩容")
}

// DeleteNodeAndPreserveRegion terminates a manually deleted node while queueing its
// original region/account/priority so the replacement spun by Reconciler stays in the same region.
func (m *Manager) DeleteNodeAndPreserveRegion(ctx context.Context, nodeID string) error {
	if nodes, err := m.store.ListNodes(false); err == nil {
		for _, n := range nodes {
			if n.ID == nodeID && n.Status != model.StatusTerminating && n.Status != model.StatusDestroyed {
				if n.Region != "" || n.AccountID != "" {
					m.reconcileMu.Lock()
					m.pendingSlots = append(m.pendingSlots, provisionIntent{
						AccountID: n.AccountID,
						Region:    n.Region,
						Priority:  n.Priority,
					})
					m.reconcileMu.Unlock()
				}
				break
			}
		}
	}
	return m.TerminateNode(ctx, nodeID, "用户手动销毁节点")
}

func (m *Manager) provisionNodeWithIntent(ctx context.Context, cfg model.PoolConfig, acc model.CloudAccount, regionOverride string, priorityOverride int) {
	var once sync.Once
	releaseInFlight := func() {
		once.Do(func() {
			m.reconcileMu.Lock()
			if m.inFlight > 0 {
				m.inFlight--
			}
			m.reconcileMu.Unlock()
		})
	}
	defer releaseInFlight()
	_, _ = m.provisionNodeWithOptions(ctx, cfg, acc, priorityOverride, regionOverride, releaseInFlight)
}

func (m *Manager) provisionNodeWithOptions(ctx context.Context, cfg model.PoolConfig, acc model.CloudAccount, priorityOverride int, regionOverride string, onPersisted func()) (*model.Node, error) {
	region := strings.TrimSpace(regionOverride)
	if region == "" {
		region = defaultRegionForAccount(acc)
	}

	nodeID := "nd-" + uuid.NewString()[:8]
	nodeName := fmt.Sprintf("rp-%s-%s", shortProvider(acc.Provider), nodeID[3:7])
	port := crypto.RandomHighPort()
	cred := generateCredentialForProtocol(cfg.Protocol)
	releaseAt := time.Now().Add(time.Duration(maxInt(cfg.DefaultTTLMinutes, 30)) * time.Minute)

	nextPriority := priorityOverride
	if nextPriority < 0 {
		existing, _ := m.store.ListNodes(false)
		nextPriority = len(existing)
	}

	node := model.Node{
		ID:            nodeID,
		Name:          nodeName,
		AccountID:     acc.ID,
		Provider:      acc.Provider,
		Region:        region,
		ListenPort:    port,
		Protocol:      cfg.Protocol,
		Credential:    cred,
		Status:        model.StatusCreating,
		Priority:      nextPriority,
		IsSpot:        acc.SpotEnabled,
		HourlyCostCNY: acc.HourlyCostCNY,
		AutoReleaseAt: releaseAt,
		CreatedAt:     time.Now(),
	}
	_ = m.store.UpsertNode(node)
	// Node is now persisted as StatusCreating in SQLite and counted in healthyOrBooting;
	// release inFlight immediately so ReconcileOnce never double-counts booting/checking nodes.
	if onPersisted != nil {
		onPersisted()
	}
	m.Emit("info", "reconciler", nodeID, fmt.Sprintf("开始拉起节点 %s (%s/%s, 协议=%s, 定时释放=%s)", nodeName, acc.Provider, region, cfg.Protocol, releaseAt.Format("15:04:05")))

	prov, err := m.providers.Get(acc.Provider)
	if err != nil {
		node.Status = model.StatusFailed
		node.LastError = err.Error()
		_ = m.store.UpsertNode(node)
		m.Emit("error", "cloud", nodeID, err.Error())
		return nil, err
	}

	if acc.Provider != model.ProviderLocalSim && m.ipWatcher.CurrentSnapshot().DirectIPv4 == "" {
		rCtx, rCancel := context.WithTimeout(ctx, 3500*time.Millisecond)
		m.ipWatcher.RefreshSilent(rCtx)
		rCancel()
	}
	allowedCIDRs := m.DesiredIngressCIDRs(cfg)

	provCtx, cancel := context.WithTimeout(ctx, 90*time.Second)
	res, err := prov.CreateInstance(provCtx, cloud.ProvisionRequest{
		Account:       acc,
		NodeName:      nodeName,
		Region:        region,
		Protocol:      cfg.Protocol,
		ListenPort:    port,
		Credential:    cred,
		Multiplex:     cfg.MultiplexEnabled,
		UoT:           cfg.UoTEnabled,
		MirrorURL:     cfg.SingBoxMirrorURL,
		LocalPublicIP: m.LocalPublicIP(),
		AllowedCIDRs:  allowedCIDRs,
		AutoReleaseAt: releaseAt,
		PoolName:      cfg.PoolName,
	})
	cancel()
	if err != nil {
		node.Status = model.StatusFailed
		node.LastError = err.Error()
		_ = m.store.UpsertNode(node)
		m.Emit("error", "cloud", nodeID, fmt.Sprintf("创建云主机 %s 失败: %v", nodeName, err))
		return nil, err
	}

	node.InstanceID = res.InstanceID
	node.EIPAllocationID = res.EIPAllocationID
	node.PublicIP = res.PublicIP
	node.DialHost = res.DialHost
	node.ListenPort = res.ListenPort
	node.Region = res.Region
	node.Status = model.StatusChecking
	_ = m.store.UpsertNode(node)
	m.startBillingForNode(ctx, node, acc.Name, cfg)
	whitelistDisplay := strings.Join(allowedCIDRs, ", ")
	if whitelistDisplay == "" {
		whitelistDisplay = m.LocalPublicIP() + "/32"
	}
	m.Emit("info", "cloud", nodeID, fmt.Sprintf("云主机已创建 [%s | %s:%d | 地域: %s | 白名单: %s]，等待 cloud-init 启动 sing-box...", node.InstanceID, node.PublicIP, node.ListenPort, node.Region, whitelistDisplay))

	// Probe node readiness BEFORE registering into OutboundPool so unready StatusChecking
	// nodes never receive live TCP/UDP traffic while cloud-init is still starting sing-box.
	maxProbeAttempts := 65
	probeInterval := 3 * time.Second
	if acc.Provider == model.ProviderLocalSim {
		maxProbeAttempts = 3
		probeInterval = 300 * time.Millisecond
	}
	latMs, ready := m.probeNewNodeReadiness(ctx, node, maxProbeAttempts, probeInterval)
	if !ready {
		node.Status = model.StatusFailed
		node.LastError = "节点健康检查超时，sing-box 端口不可达"
		_ = m.store.UpsertNode(node)
		m.Emit("error", "health", nodeID, fmt.Sprintf("节点 %s (%s) 启动超时，等待清理补位", nodeName, node.PublicIP))
		return nil, fmt.Errorf("node %s readiness probe timed out", nodeName)
	}

	node.Status = model.StatusActive
	node.LatencyMs = latMs
	node.LastHealthAt = time.Now()
	node.LastError = ""
	if cfg.RotationEnabled {
		nextAt := time.Now().Add(rotationIntervalDuration(cfg))
		node.NextRotateAt = &nextAt
	}
	if err := m.pool.AddOrReplace(node); err != nil {
		node.Status = model.StatusFailed
		node.LastError = fmt.Sprintf("初始化 sing-box Outbound 失败: %v", err)
		_ = m.store.UpsertNode(node)
		m.Emit("error", "gateway", nodeID, node.LastError)
		return nil, err
	}
	_ = m.store.UpsertNode(node)
	_ = m.store.RecordIPStart(node, "新建节点")
	if slot := m.pool.Get(node.ID); slot != nil {
		slot.SetLatencyMs(latMs)
	}
	m.Emit("success", "reconciler", nodeID, fmt.Sprintf("节点 %s 上线就绪 [出口IP: %s | 协议: %s | 延迟: %dms]", nodeName, node.PublicIP, node.Protocol, latMs))
	return &node, nil
}

func (m *Manager) SwapNodeIP(ctx context.Context, nodeID string, isBanTriggered bool) (*model.Node, error) {
	m.rotateMu.Lock()
	if m.rotatingNodes[nodeID] {
		m.rotateMu.Unlock()
		return nil, fmt.Errorf("node %s is already rotating or swapping IP", nodeID)
	}
	m.rotatingNodes[nodeID] = true
	m.rotateMu.Unlock()
	defer func() {
		m.rotateMu.Lock()
		delete(m.rotatingNodes, nodeID)
		m.rotateMu.Unlock()
	}()

	nodes, err := m.store.ListNodes(false)
	if err != nil {
		return nil, err
	}
	var target *model.Node
	activeCount := 0
	for i := range nodes {
		if nodes[i].Status == model.StatusActive {
			activeCount++
		}
		if nodes[i].ID == nodeID {
			target = &nodes[i]
		}
	}
	if target == nil {
		return nil, fmt.Errorf("node %s not found", nodeID)
	}
	switch target.Status {
	case model.StatusDraining, model.StatusTerminating, model.StatusDestroyed:
		return nil, fmt.Errorf("node %s is in status %s and cannot swap IP", nodeID, target.Status)
	}

	cfg, _ := m.store.GetPoolConfig()
	acc, err := m.store.GetAccount(target.AccountID, true)
	if err != nil {
		return nil, err
	}
	prov, err := m.providers.Get(target.Provider)
	if err != nil {
		return nil, err
	}

	if isBanTriggered {
		target.BanCount++
		m.Emit("warn", "health", nodeID, fmt.Sprintf("节点 %s (%s) 被标记封禁/风控，触发极速换血...", target.Name, target.PublicIP))
	}

	termReason := "手动换血先建后毁替换"
	if isBanTriggered {
		termReason = "蓝队封禁先建后毁替换"
	}

	// Single-node zero-outage guard: when <= 1 active node exists, never do in-place EIP swap
	// or break-before-make destroy; always use Make-Before-Break (Surge+1) so traffic never drops.
	if activeCount <= 1 || !cfg.SwapEIPFirst {
		if activeCount <= 1 && cfg.SwapEIPFirst {
			m.Emit("info", "reconciler", nodeID, fmt.Sprintf("当前仅 %d 个活跃节点，为避免断网空窗，节点 %s (%s) 自动启用「先建后毁」(Surge+1) 零中断换 IP...", activeCount, target.Name, target.PublicIP))
		}
		newNode, repErr := m.replaceNodeMakeBeforeBreak(ctx, cfg, *target, isBanTriggered, termReason)
		if repErr != nil {
			m.Emit("error", "reconciler", nodeID, fmt.Sprintf("节点 %s 先建后毁替代机拉起失败 (%v)，已保留旧节点继续服务", target.Name, repErr))
			return nil, repErr
		}
		m.Emit("success", "reconciler", newNode.ID, fmt.Sprintf("节点先建后毁换 IP 完成: 新节点 %s (%s) 已接管槽位，旧节点 %s 已排空销毁", newNode.Name, newNode.PublicIP, target.Name))
		return newNode, nil
	}

	// Fast path (activeCount >= 2 && SwapEIPFirst): Drain in-flight conns -> SwapEIP -> Probe -> Re-attach
	oldIP := target.PublicIP
	prevConns, prevTx, prevRx := target.TotalConns, target.BytesTx, target.BytesRx
	if slot := m.pool.Get(nodeID); slot != nil {
		prevConns = slot.TotalConns.Load()
		prevTx = slot.BytesTx.Load()
		prevRx = slot.BytesRx.Load()
	}

	m.reconcileMu.Lock()
	m.swappingCount++
	m.reconcileMu.Unlock()
	swapCountReleased := false
	releaseSwapCount := func() {
		if swapCountReleased {
			return
		}
		swapCountReleased = true
		m.reconcileMu.Lock()
		if m.swappingCount > 0 {
			m.swappingCount--
		}
		m.reconcileMu.Unlock()
	}
	defer releaseSwapCount()

	drainTimeout := rotationDrainDuration(cfg)
	target.Status = model.StatusDraining
	_ = m.store.UpsertNode(*target)
	m.pool.DrainAndRemove(nodeID, drainTimeout)

	newIP, newEIPID, newPort, swapErr := prov.SwapEIP(ctx, acc, *target)
	if swapErr == nil {
		oldStatus := "swapped"
		oldNote := "EIP 热替换"
		newNote := "EIP 热替换新 IP"
		if isBanTriggered {
			oldStatus = "banned"
			oldNote = "蓝队封禁换血"
			newNote = "封禁换血新 IP"
		}
		_ = m.store.FinishIPRecord(*target, oldIP, oldStatus, oldNote, prevConns, prevTx, prevRx)

		target.PublicIP = newIP
		target.EIPAllocationID = newEIPID
		if target.Provider != model.ProviderLocalSim {
			target.DialHost = newIP
		}
		if newPort > 0 {
			target.ListenPort = newPort
		}
		// Persist new IP/EIP while still StatusDraining so Reaper and fallback DestroyInstance see the updated EIP
		_ = m.store.UpsertNode(*target)
		_ = m.store.UpdateBillingRecordIP(target.ID, newIP)

		// Probe new EIP reachability BEFORE re-attaching into OutboundPool
		probeWait := 1 * time.Second
		if target.Provider == model.ProviderLocalSim {
			probeWait = 150 * time.Millisecond
		}
		if rtt, ready := m.probeNewNodeReadiness(ctx, *target, 5, probeWait); ready {
			target.Status = model.StatusActive
			target.LatencyMs = rtt
			target.LastHealthAt = time.Now()
			target.LastError = ""
			if err := m.pool.AddOrReplace(*target); err != nil {
				swapErr = fmt.Errorf("re-attach outbound after EIP swap: %w", err)
			} else {
				if slot := m.pool.Get(target.ID); slot != nil {
					slot.SetLatencyMs(rtt)
				}
				_ = m.store.UpsertNode(*target)
				_ = m.store.RecordIPStart(*target, newNote)
				m.Emit("success", "cloud", nodeID, fmt.Sprintf("节点 %s EIP 热替换完成: %s -> %s (延迟 %dms，优雅排空 0 中断)", target.Name, oldIP, newIP, rtt))
				return target, nil
			}
		} else {
			swapErr = fmt.Errorf("new EIP %s:%d readiness probe timed out", target.DialHost, target.ListenPort)
		}
	}

	m.Emit("warn", "cloud", nodeID, fmt.Sprintf("EIP 热替换失败 (%v)，自动回退为「先建后毁」整机替换", swapErr))
	releaseSwapCount()

	newNode, repErr := m.replaceNodeMakeBeforeBreak(ctx, cfg, *target, isBanTriggered, termReason)
	if repErr != nil {
		// If SwapEIP failed before changing IP and node was not banned, try to restore old node to active pool
		if !isBanTriggered && target.PublicIP == oldIP {
			if rtt, ok := probeNodeReadiness(context.Background(), *target, 2, 300*time.Millisecond); ok {
				target.Status = model.StatusActive
				target.LatencyMs = rtt
				target.LastError = fmt.Sprintf("换 IP 回退恢复: %v", repErr)
				if m.pool.AddOrReplace(*target) == nil {
					_ = m.store.UpsertNode(*target)
				}
			}
		}
		return nil, repErr
	}
	return newNode, nil
}

func (m *Manager) TerminateNode(ctx context.Context, nodeID, reason string) error {
	drainTimeout := 5 * time.Second
	if cfg, err := m.store.GetPoolConfig(); err == nil && cfg.RotationDrainTimeoutSec > 0 {
		drainTimeout = time.Duration(cfg.RotationDrainTimeoutSec) * time.Second
	}
	return m.TerminateNodeWithDrain(ctx, nodeID, reason, drainTimeout)
}

func (m *Manager) TerminateNodeWithDrain(ctx context.Context, nodeID, reason string, drainTimeout time.Duration) error {
	nodes, err := m.store.ListNodes(false)
	if err != nil {
		return err
	}
	var target *model.Node
	for i := range nodes {
		if nodes[i].ID == nodeID {
			target = &nodes[i]
			break
		}
	}
	if target == nil || target.Status == model.StatusTerminating || target.Status == model.StatusDestroyed {
		return nil
	}

	target.Status = model.StatusDraining
	_ = m.store.UpsertNode(*target)
	m.Emit("info", "reconciler", nodeID, fmt.Sprintf("节点 %s (%s) 进入优雅下线 Draining (最长等待 %ds) — 原因: %s", target.Name, target.PublicIP, int(drainTimeout.Seconds()), reason))

	// Snapshot live stats before removing outbound slot
	finalConns, finalTx, finalRx := target.TotalConns, target.BytesTx, target.BytesRx
	if slot := m.pool.Get(nodeID); slot != nil {
		finalConns = slot.TotalConns.Load()
		finalTx = slot.BytesTx.Load()
		finalRx = slot.BytesRx.Load()
	}

	// Detach from gateway routing immediately; wait up to drainTimeout for active TCP/UDP conns to drain
	m.pool.DrainAndRemove(nodeID, drainTimeout)

	target.Status = model.StatusTerminating
	_ = m.store.UpsertNode(*target)

	acc, accErr := m.store.GetAccount(target.AccountID, true)
	if accErr == nil && target.InstanceID != "" {
		if prov, pErr := m.providers.Get(target.Provider); pErr == nil {
			dCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
			if err := prov.DestroyInstance(dCtx, acc, target.Region, target.InstanceID, target.EIPAllocationID); err != nil {
				m.Emit("error", "cloud", nodeID, fmt.Sprintf("销毁云实例 %s 失败: %v", target.InstanceID, err))
			}
			cancel()
		}
	}

	target.Status = model.StatusDestroyed
	target.ActiveConns = 0
	target.TotalConns = finalConns
	target.BytesTx = finalTx
	target.BytesRx = finalRx
	_ = m.store.UpsertNode(*target)
	ipStatus := "released"
	if target.BanCount > 0 {
		ipStatus = "banned"
	}
	_ = m.store.FinishIPRecord(*target, target.PublicIP, ipStatus, reason, finalConns, finalTx, finalRx)
	_ = m.store.FinishBillingRecord(target.ID, time.Now(), finalTx, finalRx, "finished", reason)
	m.Emit("success", "reconciler", nodeID, fmt.Sprintf("节点 %s (%s) 已彻底销毁并释放资源", target.Name, target.PublicIP))
	return nil
}

// EmergencyDestroyAll immediately zeros DesiredReplicas and destroys every active/booting node.
func (m *Manager) EmergencyDestroyAll(ctx context.Context) (int, error) {
	m.reconcileMu.Lock()
	m.pendingSlots = nil
	m.replacedBadNodes = make(map[string]bool)
	m.reconcileMu.Unlock()

	cfg, err := m.store.GetPoolConfig()
	if err == nil {
		cfg.DesiredReplicas = 0
		_ = m.store.SavePoolConfig(cfg)
	}
	nodes, err := m.store.ListNodes(false)
	if err != nil {
		return 0, err
	}
	m.Emit("warn", "reaper", "", fmt.Sprintf("触发紧急一键销毁！正在释放 %d 个托管节点并归零期望副本数", len(nodes)))

	var wg sync.WaitGroup
	count := 0
	for _, n := range nodes {
		if n.Status == model.StatusDestroyed {
			continue
		}
		count++
		wg.Add(1)
		go func(id string) {
			defer wg.Done()
			_ = m.TerminateNodeWithDrain(ctx, id, "用户触发紧急一键全毁", 2*time.Second)
		}(n.ID)
	}
	wg.Wait()
	_, _ = m.reaper.SweepOnceWithOptions(ctx, true)
	return count, nil
}

func (m *Manager) RunReaper(ctx context.Context) (int, error) {
	return m.reaper.SweepOnce(ctx)
}

func (m *Manager) RunReaperWithOptions(ctx context.Context, includeDisabled bool) (int, error) {
	return m.reaper.SweepOnceWithOptions(ctx, includeDisabled)
}

func (m *Manager) ReorderNodes(orderedIDs []string) error {
	if err := m.store.UpdateNodePriorities(orderedIDs); err != nil {
		return err
	}
	for idx, id := range orderedIDs {
		m.pool.UpdatePriority(id, idx)
	}
	m.Emit("info", "gateway", "", fmt.Sprintf("节点调度优先级顺序已通过拖拽更新 (%d 个节点)", len(orderedIDs)))
	return nil
}

func (m *Manager) healthLoop(ctx context.Context) {
	ticker := time.NewTicker(12 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			m.runHealthChecks(ctx)
		}
	}
}

func (m *Manager) runHealthChecks(ctx context.Context) {
	nodes, err := m.store.ListNodes(false)
	if err != nil {
		return
	}
	for _, n := range nodes {
		if n.Status != model.StatusActive {
			continue
		}
		slot := m.pool.Get(n.ID)
		if slot == nil {
			continue
		}
		round := slot.ProbeRound.Add(1)
		deepCheck := round%5 == 0
		rtt, err := slot.ProbeHealth(ctx, deepCheck)
		// Sync live traffic counters into SQLite
		n.ActiveConns = slot.Limiter.ActiveConns()
		n.TotalConns = slot.TotalConns.Load()
		n.BytesTx = slot.BytesTx.Load()
		n.BytesRx = slot.BytesRx.Load()
		n.UDPPackets = slot.UDPPackets.Load()
		n.ErrorsCount = slot.ErrorsCount.Load()
		n.LastHealthAt = time.Now()
		if err != nil {
			n.LastError = err.Error()
			slot.ConsecutiveFails++
			if slot.ConsecutiveFails >= 3 {
				n.Status = model.StatusTainted
				m.Emit("error", "health", n.ID, fmt.Sprintf("节点 %s 连续 3 次探活失败，已熔断摘除等待补位", n.Name))
				m.pool.DrainAndRemove(n.ID, 2*time.Second)
			}
		} else {
			slot.ConsecutiveFails = 0
			slot.SetLatencyMs(rtt)
			n.LatencyMs = rtt
			n.LastError = ""
		}
		_ = m.store.UpsertNode(n)
		_ = m.store.SyncActiveIPStats(n.ID, n.PublicIP, n.TotalConns, n.BytesTx, n.BytesRx)
	}

	m.evaluatePassiveAutoBan(ctx, nodes)
}

// evaluatePassiveAutoBan inspects rolling 60s error rates across active cloud nodes
// and automatically triggers EIP hot-swap rotation when a single node spikes (>=10 reqs & >=60% error rate),
// while suppressing false positives if all nodes fail simultaneously (local network drop).
func (m *Manager) evaluatePassiveAutoBan(ctx context.Context, nodes []model.Node) {
	type candidate struct {
		node  model.Node
		slot  *gateway.OutboundSlot
		total int64
		errs  int64
		rate  float64
	}
	var activeCloud int
	var severeAll int
	var triggers []candidate
	nowUnix := time.Now().Unix()

	for _, n := range nodes {
		if n.Status != model.StatusActive || n.Provider == model.ProviderLocalSim {
			continue
		}
		slot := m.pool.Get(n.ID)
		if slot == nil || slot.Window == nil {
			continue
		}
		activeCloud++
		total, errs, rate := slot.Window.Stats()
		if total >= 10 && rate >= 0.80 {
			severeAll++
		}
		if total >= 10 && rate >= 0.60 {
			last := slot.LastAutoBanAt.Load()
			if nowUnix-last >= 180 {
				triggers = append(triggers, candidate{node: n, slot: slot, total: total, errs: errs, rate: rate})
			}
		}
	}
	// If >=2 cloud nodes exist and every single one is failing heavily, suspect local ISP/VPN outage, not per-IP ban.
	if activeCloud >= 2 && severeAll == activeCloud {
		return
	}
	for _, c := range triggers {
		prev := c.slot.LastAutoBanAt.Load()
		if !c.slot.LastAutoBanAt.CompareAndSwap(prev, nowUnix) {
			continue
		}
		c.slot.Window.Reset()
		m.Emit("warn", "health", c.node.ID, fmt.Sprintf("被动风控熔断: 节点 %s (%s) 近 60s 失败率 %.0f%% (%d/%d)，自动触发极速换血", c.node.Name, c.node.PublicIP, c.rate*100, c.errs, c.total))
		nodeID := c.node.ID
		go func() {
			swapCtx, cancel := context.WithTimeout(context.Background(), 180*time.Second)
			defer cancel()
			_, _ = m.SwapNodeIP(swapCtx, nodeID, true)
		}()
	}
}

func (m *Manager) ListIPHistory(limit int) ([]model.IPHistoryRecord, error) {
	list, err := m.store.ListIPHistory(limit)
	if err != nil {
		return nil, err
	}
	// Overlay live in-memory traffic stats for currently active IPs
	for i := range list {
		if list[i].Status == "active" {
			if slot := m.pool.Get(list[i].NodeID); slot != nil && slot.Node.PublicIP == list[i].IP {
				list[i].TotalConns = slot.TotalConns.Load()
				list[i].BytesTx = slot.BytesTx.Load()
				list[i].BytesRx = slot.BytesRx.Load()
			}
		}
	}
	return list, nil
}

func (m *Manager) leaseRenewLoop(ctx context.Context) {
	ticker := time.NewTicker(10 * time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			m.renewAllLeases(ctx)
		}
	}
}

func (m *Manager) renewAllLeases(ctx context.Context) {
	cfg, err := m.store.GetPoolConfig()
	if err != nil {
		return
	}
	nodes, err := m.store.ListNodes(false)
	if err != nil {
		return
	}
	renewWindow := time.Duration(maxInt(cfg.LeaseRenewMinutes, 20)) * time.Minute
	ttlDur := time.Duration(maxInt(cfg.DefaultTTLMinutes, 60)) * time.Minute

	for _, n := range nodes {
		if n.Status != model.StatusActive || n.InstanceID == "" {
			continue
		}
		if time.Until(n.AutoReleaseAt) > renewWindow {
			continue
		}
		acc, err := m.store.GetAccount(n.AccountID, true)
		if err != nil {
			continue
		}
		prov, err := m.providers.Get(n.Provider)
		if err != nil {
			continue
		}
		newExp := time.Now().Add(ttlDur)
		if err := prov.RenewLease(ctx, acc, n.Region, n.InstanceID, newExp); err == nil {
			n.AutoReleaseAt = newExp
			_ = m.store.UpsertNode(n)
			m.Emit("info", "cloud", n.ID, fmt.Sprintf("节点 %s 定时释放租约续期成功 -> %s", n.Name, newExp.Format("15:04:05")))
		}
	}
}

func (m *Manager) Snapshot() model.DashboardSnapshot {
	cfg, _ := m.store.GetPoolConfig()
	nodes, _ := m.store.ListNodes(false)
	events, _ := m.store.ListEvents(80)

	// Enrich nodes with real-time in-memory gateway counters
	activeCount := 0
	var estHourlyCost float64
	for i := range nodes {
		if slot := m.pool.Get(nodes[i].ID); slot != nil {
			nodes[i].ActiveConns = slot.Limiter.ActiveConns()
			nodes[i].TotalConns = slot.TotalConns.Load()
			nodes[i].BytesTx = slot.BytesTx.Load()
			nodes[i].BytesRx = slot.BytesRx.Load()
			nodes[i].UDPPackets = slot.UDPPackets.Load()
			nodes[i].ErrorsCount = slot.ErrorsCount.Load()
			if lat := slot.LatencyMs(); lat > 0 {
				nodes[i].LatencyMs = lat
			}
		}
		if nodes[i].Status == model.StatusActive {
			activeCount++
		}
		if nodes[i].Status != model.StatusDestroyed && nodes[i].Status != model.StatusFailed {
			estHourlyCost += nodes[i].HourlyCostCNY
		}
		// Never leak protocol secret to snapshot broadcast unless explicitly requested
		nodes[i].Credential = ""
	}

	activeConns, totalReqs, totalUDP, bytesTx, bytesRx, rps, recentConns := m.gw.Metrics()

	var todayCost, totalCost float64
	budgetTriggered := false
	if bSum, err := m.BillingSummary(1, 1); err == nil {
		todayCost = bSum.TodayCostCNY
		totalCost = bSum.TotalCostCNY
		if (bSum.DailyBudgetExceeded || bSum.MonthlyBudgetExceeded) &&
			(cfg.BudgetGuardAction == "block-scale" || cfg.BudgetGuardAction == "auto-destroy") {
			budgetTriggered = true
		}
	}
	egressSnap := m.ipWatcher.CurrentSnapshot()
	allowedCIDRs := m.DesiredIngressCIDRs(cfg)

	return model.DashboardSnapshot{
		Timestamp:            time.Now(),
		PoolConfig:           cfg,
		Nodes:                nodes,
		ActiveNodes:          activeCount,
		DesiredNodes:         cfg.DesiredReplicas,
		TotalActiveConns:     activeConns,
		TotalRequests:        totalReqs,
		TotalUDPSessions:     totalUDP,
		TotalBytesTx:         bytesTx,
		TotalBytesRx:         bytesRx,
		RequestsPerSec:       rps,
		LocalPublicIP:        m.LocalPublicIP(),
		LocalOverseasIP:      egressSnap.OverseasIPv4,
		LocalPublicIPv6:      egressSnap.DirectIPv6,
		AllowedIngressCIDRs:  allowedCIDRs,
		BudgetGuardTriggered: budgetTriggered,
		GatewayListenAddr:    m.gw.ListenAddr(),
		EstimatedHourlyCost:  estHourlyCost,
		TodayCostCNY:         todayCost,
		TotalCostCNY:         totalCost,
		UptimeSec:            m.UptimeSeconds(),
		RecentConnections:    recentConns,
		RecentEvents:         events,
	}
}

func defaultRegionForAccount(acc model.CloudAccount) string {
	for _, r := range acc.Regions {
		if trimmed := strings.TrimSpace(r); trimmed != "" {
			return trimmed
		}
	}
	switch acc.Provider {
	case model.ProviderTencent:
		return "ap-shanghai"
	case model.ProviderAWS:
		return "ap-northeast-1"
	default:
		return "cn-hangzhou"
	}
}

func accountSupportsRegion(acc model.CloudAccount, region string) bool {
	target := strings.TrimSpace(region)
	if target == "" {
		return false
	}
	for _, r := range acc.Regions {
		if strings.EqualFold(strings.TrimSpace(r), target) {
			return true
		}
	}
	return false
}

func accountExistsIn(accs []model.CloudAccount, accountID string) bool {
	for _, a := range accs {
		if a.ID == accountID {
			return true
		}
	}
	return false
}

func activeAccountCounts(existingNodes []model.Node) map[string]int {
	counts := make(map[string]int)
	for _, n := range existingNodes {
		if n.Status != model.StatusDestroyed && n.Status != model.StatusFailed {
			counts[n.AccountID]++
		}
	}
	return counts
}

func pickAccountByID(accs []model.CloudAccount, existingNodes []model.Node, accountID string) *model.CloudAccount {
	counts := activeAccountCounts(existingNodes)
	for i := range accs {
		if accs[i].ID != accountID {
			continue
		}
		if accs[i].MaxInstances > 0 && counts[accs[i].ID] >= accs[i].MaxInstances {
			return nil
		}
		return &accs[i]
	}
	return nil
}

func pickAccountForRegion(accs []model.CloudAccount, existingNodes []model.Node, region string) (*model.CloudAccount, bool) {
	var matching []model.CloudAccount
	for _, a := range accs {
		if accountSupportsRegion(a, region) {
			matching = append(matching, a)
		}
	}
	if len(matching) == 0 {
		return nil, false
	}
	return pickWeightedAccount(matching, existingNodes), true
}

func pickWeightedAccount(accs []model.CloudAccount, existingNodes []model.Node) *model.CloudAccount {
	counts := activeAccountCounts(existingNodes)
	var eligible []model.CloudAccount
	totalWeight := 0
	for _, a := range accs {
		if a.MaxInstances > 0 && counts[a.ID] >= a.MaxInstances {
			continue
		}
		w := a.Weight
		if w <= 0 {
			w = 1
		}
		eligible = append(eligible, a)
		totalWeight += w
	}
	if len(eligible) == 0 {
		return nil
	}
	r := rand.Intn(totalWeight)
	accWeight := 0
	for i := range eligible {
		w := eligible[i].Weight
		if w <= 0 {
			w = 1
		}
		accWeight += w
		if r < accWeight {
			return &eligible[i]
		}
	}
	return &eligible[0]
}

func shortProvider(p model.ProviderType) string {
	switch p {
	case model.ProviderAliyun:
		return "ali"
	case model.ProviderTencent:
		return "tx"
	case model.ProviderAWS:
		return "aws"
	default:
		return "sim"
	}
}

func generateCredentialForProtocol(p model.ProtocolType) string {
	switch p {
	case model.ProtocolSS2022:
		return crypto.GenerateSS2022PSK()
	case model.ProtocolVLESSTLS:
		return crypto.GenerateUUID()
	default:
		return crypto.GenerateRandomToken(16)
	}
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
