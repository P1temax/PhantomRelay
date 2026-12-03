package pool

import (
	"context"
	"fmt"
	"math/rand"
	"sort"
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

	reconcileMu sync.Mutex
	inFlight    int
	surgeCount  int
	rotateMu    sync.Mutex
	rotating    bool
	startedAt   time.Time
}

func NewManager(st *store.Store, reg *cloud.Registry, obPool *gateway.OutboundPool, gw *gateway.MixedGateway, onEvent EventHook) *Manager {
	m := &Manager{
		store:     st,
		providers: reg,
		pool:      obPool,
		gw:        gw,
		onEvent:   onEvent,
		startedAt: time.Now(),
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
		// Local-sim nodes do not survive process restarts; mark destroyed so Reconciler spins fresh ones cleanly.
		if n.Provider == model.ProviderLocalSim {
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

func (m *Manager) resumeCheckingNode(node model.Node) {
	if err := m.pool.AddOrReplace(node); err != nil {
		node.Status = model.StatusFailed
		node.LastError = fmt.Sprintf("重启恢复 Outbound 失败: %v", err)
		_ = m.store.UpsertNode(node)
		return
	}
	attempts := 20
	if time.Since(node.CreatedAt) > 5*time.Minute {
		attempts = 3
	}
	var latMs int64
	ready := false
	for i := 0; i < attempts; i++ {
		if slot := m.pool.Get(node.ID); slot != nil {
			if rtt, err := slot.ProbeTCPPort(context.Background()); err == nil {
				latMs = rtt
				ready = true
				break
			}
		}
		time.Sleep(3 * time.Second)
	}
	if !ready {
		m.pool.DrainAndRemove(node.ID, 2*time.Second)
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
	_ = m.store.UpsertNode(node)
	_ = m.store.RecordIPStart(node, "重启恢复就绪")
	if slot := m.pool.Get(node.ID); slot != nil {
		slot.SetLatencyMs(latMs)
	}
	m.Emit("success", "reconciler", node.ID, fmt.Sprintf("节点 %s 重启恢复上线 [出口IP: %s | 延迟: %dms]", node.Name, node.PublicIP, latMs))
}

func (m *Manager) handleLocalIPChanged(oldIP, newIP string) {
	cfg, err := m.store.GetPoolConfig()
	if err != nil || !cfg.AutoSyncPublicIP {
		return
	}
	m.Emit("warn", "security", "", fmt.Sprintf("检测到本机出口公网 IP 变更: %s -> %s，正在同步云主机安全组 /32 白名单", oldIP, newIP))
	accounts, err := m.store.ListAccounts(true)
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	for _, acc := range accounts {
		if !acc.Enabled || acc.Provider == model.ProviderLocalSim {
			continue
		}
		prov, err := m.providers.Get(acc.Provider)
		if err != nil {
			continue
		}
		for _, region := range acc.Regions {
			if err := prov.SyncSecurityGroup(ctx, acc, region, oldIP, newIP); err != nil {
				m.Emit("error", "security", "", fmt.Sprintf("安全组同步失败 (%s/%s): %v", acc.Provider, region, err))
			} else {
				m.Emit("success", "security", "", fmt.Sprintf("安全组已锁定至 %s/32 (%s/%s)", newIP, acc.Provider, region))
			}
		}
	}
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

	// Clean up tainted/failed nodes asynchronously
	for _, bad := range taintedOrFailed {
		nodeCopy := bad
		go m.TerminateNode(context.Background(), nodeCopy.ID, "节点异常/熔断自动清理")
	}

	current := len(healthyOrBooting) + m.inFlight
	desired := cfg.DesiredReplicas
	if desired < 0 {
		desired = 0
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
			acc := pickWeightedAccount(enabledAccs, projectedNodes)
			if acc == nil {
				break
			}
			projectedNodes = append(projectedNodes, model.Node{
				AccountID: acc.ID,
				Status:    model.StatusCreating,
			})
			m.inFlight++
			go m.provisionNode(ctx, cfg, *acc)
		}
	} else if len(healthyOrBooting) > desired+m.surgeCount {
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

func (m *Manager) provisionNode(ctx context.Context, cfg model.PoolConfig, acc model.CloudAccount) {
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
	_, _ = m.provisionNodeWithPriority(ctx, cfg, acc, -1, releaseInFlight)
}

func (m *Manager) provisionNodeWithPriority(ctx context.Context, cfg model.PoolConfig, acc model.CloudAccount, priorityOverride int, onPersisted func()) (*model.Node, error) {
	region := "cn-hangzhou"
	if len(acc.Regions) > 0 {
		region = acc.Regions[rand.Intn(len(acc.Regions))]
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
	m.Emit("info", "cloud", nodeID, fmt.Sprintf("云主机已创建 [%s | %s:%d | 地域: %s | 白名单: %s/32]，等待 cloud-init 启动 sing-box...", node.InstanceID, node.PublicIP, node.ListenPort, node.Region, m.LocalPublicIP()))

	// Register sing-box Outbound into gateway memory pool & verify connectivity
	if err := m.pool.AddOrReplace(node); err != nil {
		node.Status = model.StatusFailed
		node.LastError = fmt.Sprintf("初始化 sing-box Outbound 失败: %v", err)
		_ = m.store.UpsertNode(node)
		m.Emit("error", "gateway", nodeID, node.LastError)
		return nil, err
	}

	// Probe node readiness (for real cloud VMs wait for cloud-init; for local-sim immediate)
	ready := false
	maxProbeAttempts := 65
	probeInterval := 3 * time.Second
	if acc.Provider == model.ProviderLocalSim {
		maxProbeAttempts = 3
		probeInterval = 300 * time.Millisecond
	}
	var latMs int64
	for attempt := 0; attempt < maxProbeAttempts; attempt++ {
		if slot := m.pool.Get(node.ID); slot != nil {
			rtt, pErr := slot.ProbeTCPPort(context.Background())
			if pErr == nil {
				latMs = rtt
				ready = true
				break
			}
		}
		time.Sleep(probeInterval)
	}

	if !ready {
		m.pool.DrainAndRemove(node.ID, 2*time.Second)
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
	_ = m.store.UpsertNode(node)
	_ = m.store.RecordIPStart(node, "新建节点")
	if slot := m.pool.Get(node.ID); slot != nil {
		slot.SetLatencyMs(latMs)
	}
	m.Emit("success", "reconciler", nodeID, fmt.Sprintf("节点 %s 上线就绪 [出口IP: %s | 协议: %s | 延迟: %dms]", nodeName, node.PublicIP, node.Protocol, latMs))
	return &node, nil
}

func (m *Manager) SwapNodeIP(ctx context.Context, nodeID string, isBanTriggered bool) (*model.Node, error) {
	nodes, err := m.store.ListNodes(false)
	if err != nil {
		return nil, err
	}
	var target *model.Node
	for i := range nodes {
		if nodes[i].ID == nodeID {
			target = &nodes[i]
			break
		}
	}
	if target == nil {
		return nil, fmt.Errorf("node %s not found", nodeID)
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

	// Fast path: EIP hot swap without recreating VM
	if cfg.SwapEIPFirst {
		oldIP := target.PublicIP
		var prevConns, prevTx, prevRx int64
		if slot := m.pool.Get(nodeID); slot != nil {
			prevConns = slot.TotalConns.Load()
			prevTx = slot.BytesTx.Load()
			prevRx = slot.BytesRx.Load()
		}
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
			target.Status = model.StatusActive
			target.LastError = ""
			if err := m.pool.AddOrReplace(*target); err != nil {
				return nil, err
			}
			_ = m.store.UpsertNode(*target)
			_ = m.store.RecordIPStart(*target, newNote)
			_ = m.store.UpdateBillingRecordIP(target.ID, newIP)
			m.Emit("success", "cloud", nodeID, fmt.Sprintf("节点 %s EIP 热替换完成: %s -> %s (0 中断热插拔)", target.Name, oldIP, newIP))
			return target, nil
		}
		m.Emit("warn", "cloud", nodeID, fmt.Sprintf("EIP 热替换不可用 (%v)，回退为整机销毁重建", swapErr))
	}

	// Fallback: terminate and let Reconciler spin up a brand new VM
	termReason := "换血销毁重建"
	if isBanTriggered {
		termReason = "蓝队封禁销毁重建"
	}
	go m.TerminateNode(context.Background(), nodeID, termReason)
	return target, nil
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
	_, _ = m.reaper.SweepOnce(ctx)
	return count, nil
}

func (m *Manager) RunReaper(ctx context.Context) (int, error) {
	return m.reaper.SweepOnce(ctx)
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
		rtt, err := slot.ProbeTCPPort(ctx)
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
	if bSum, err := m.BillingSummary(1, 1); err == nil {
		todayCost = bSum.TodayCostCNY
		totalCost = bSum.TotalCostCNY
	}

	return model.DashboardSnapshot{
		Timestamp:           time.Now(),
		PoolConfig:          cfg,
		Nodes:               nodes,
		ActiveNodes:         activeCount,
		DesiredNodes:        cfg.DesiredReplicas,
		TotalActiveConns:    activeConns,
		TotalRequests:       totalReqs,
		TotalUDPSessions:    totalUDP,
		TotalBytesTx:        bytesTx,
		TotalBytesRx:        bytesRx,
		RequestsPerSec:      rps,
		LocalPublicIP:       m.LocalPublicIP(),
		GatewayListenAddr:   m.gw.ListenAddr(),
		EstimatedHourlyCost: estHourlyCost,
		TodayCostCNY:        todayCost,
		TotalCostCNY:        totalCost,
		UptimeSec:           m.UptimeSeconds(),
		RecentConnections:   recentConns,
		RecentEvents:        events,
	}
}

func pickWeightedAccount(accs []model.CloudAccount, existingNodes []model.Node) *model.CloudAccount {
	counts := make(map[string]int)
	for _, n := range existingNodes {
		if n.Status != model.StatusDestroyed && n.Status != model.StatusFailed {
			counts[n.AccountID]++
		}
	}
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
