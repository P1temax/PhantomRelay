package pool

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"phantomrelay/internal/model"
)

func rotationIntervalDuration(cfg model.PoolConfig) time.Duration {
	mins := cfg.RotationIntervalMinutes
	if mins < 5 {
		mins = 5
	}
	return time.Duration(mins) * time.Minute
}

func rotationDrainDuration(cfg model.PoolConfig) time.Duration {
	sec := cfg.RotationDrainTimeoutSec
	if sec < 5 {
		sec = 5
	}
	return time.Duration(sec) * time.Second
}

func (m *Manager) rotationLoop(ctx context.Context) {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			m.RotateOnce(ctx)
		}
	}
}

// SyncRotationSchedules recalculates or clears NextRotateAt for all active nodes
// whenever rotation settings are updated by the user.
func (m *Manager) SyncRotationSchedules() {
	m.rotateMu.Lock()
	defer m.rotateMu.Unlock()

	cfg, err := m.store.GetPoolConfig()
	if err != nil {
		return
	}
	nodes, err := m.store.ListNodes(false)
	if err != nil {
		return
	}
	m.syncRotationSchedulesLocked(cfg, nodes)
}

func (m *Manager) syncRotationSchedulesLocked(cfg model.PoolConfig, nodes []model.Node) {
	now := time.Now()
	if !cfg.RotationEnabled {
		for _, n := range nodes {
			if n.NextRotateAt != nil {
				n.NextRotateAt = nil
				_ = m.store.UpsertNode(n)
			}
		}
		return
	}

	interval := rotationIntervalDuration(cfg)
	var active []model.Node
	for _, n := range nodes {
		if n.Status == model.StatusActive {
			active = append(active, n)
		}
	}
	if len(active) == 0 {
		return
	}

	// Deterministic ordering by Priority ASC, CreatedAt ASC for smooth staggering
	sort.Slice(active, func(i, j int) bool {
		if active[i].Priority != active[j].Priority {
			return active[i].Priority < active[j].Priority
		}
		return active[i].CreatedAt.Before(active[j].CreatedAt)
	})

	step := interval / time.Duration(len(active))
	if step < 30*time.Second {
		step = 30 * time.Second
	}

	for idx, n := range active {
		changed := false
		if n.NextRotateAt == nil || n.NextRotateAt.IsZero() {
			// Stagger initial schedules evenly across [step, interval] so nodes never expire in a thundering herd.
			offset := step * time.Duration(idx+1)
			if offset > interval {
				offset = interval
			}
			t := now.Add(offset)
			n.NextRotateAt = &t
			changed = true
		} else if n.NextRotateAt.After(now.Add(interval + time.Minute)) {
			// If user shortened RotationIntervalMinutes, pull existing far-future schedules in smoothly.
			offset := step * time.Duration(idx+1)
			if offset > interval {
				offset = interval
			}
			t := now.Add(offset)
			n.NextRotateAt = &t
			changed = true
		}
		if changed {
			_ = m.store.UpsertNode(n)
		}
	}
}

// RotateOnce evaluates whether any active node has reached its scheduled NextRotateAt
// and executes a single serial Adaptive Hybrid Rotation cycle. Returns true if a rotation ran.
func (m *Manager) RotateOnce(ctx context.Context) bool {
	cfg, err := m.store.GetPoolConfig()
	if err != nil {
		return false
	}
	nodes, err := m.store.ListNodes(false)
	if err != nil {
		return false
	}

	m.rotateMu.Lock()
	m.syncRotationSchedulesLocked(cfg, nodes)
	if !cfg.RotationEnabled || m.rotating {
		m.rotateMu.Unlock()
		return false
	}

	// Reload nodes after schedule sync so we inspect up-to-date NextRotateAt values
	nodes, err = m.store.ListNodes(false)
	if err != nil {
		m.rotateMu.Unlock()
		return false
	}

	now := time.Now()
	var activeCount int
	var overdue *model.Node
	for i := range nodes {
		n := &nodes[i]
		if n.Status != model.StatusActive {
			continue
		}
		activeCount++
		if n.NextRotateAt != nil && !n.NextRotateAt.IsZero() && !now.Before(*n.NextRotateAt) {
			if overdue == nil || n.NextRotateAt.Before(*overdue.NextRotateAt) {
				cp := *n
				overdue = &cp
			}
		}
	}

	if overdue == nil || m.rotatingNodes[overdue.ID] {
		m.rotateMu.Unlock()
		return false
	}

	m.rotating = true
	m.rotatingNodes[overdue.ID] = true
	m.rotateMu.Unlock()

	defer func() {
		m.rotateMu.Lock()
		m.rotating = false
		delete(m.rotatingNodes, overdue.ID)
		m.rotateMu.Unlock()
	}()

	m.executeNodeRotation(ctx, cfg, *overdue, activeCount)
	return true
}

func (m *Manager) executeNodeRotation(ctx context.Context, cfg model.PoolConfig, target model.Node, activeCount int) {
	mode := cfg.RotationMode
	if mode == "" {
		mode = model.RotationModeAuto
	}

	useSwapEIP := false
	switch mode {
	case model.RotationModeSwapEIP:
		if activeCount <= 1 {
			m.Emit("warn", "reconciler", target.ID, "当前仅 1 个活跃节点，为避免断网空窗，定时轮换由 [EIP热换] 自动升级为「先建后毁」整机替换")
			useSwapEIP = false
		} else {
			useSwapEIP = true
		}
	case model.RotationModeRecreateVM:
		useSwapEIP = false
	case model.RotationModeAuto:
		// Adaptive Hybrid: use zero-surge Drain+SwapEIP when >= 2 active nodes exist (other nodes cover traffic),
		// and automatically upgrade to Make-Before-Break VM recreation when N == 1 so there is zero outage window.
		useSwapEIP = activeCount >= 2
	}

	if useSwapEIP {
		if err := m.rotateBySwapEIP(ctx, cfg, &target); err == nil {
			return
		} else {
			m.Emit("warn", "reconciler", target.ID, fmt.Sprintf("定时轮换 [EIP热换] 失败 (%v)，自动回退为「先建后毁」整机轮换", err))
		}
	}

	_ = m.rotateByRecreateVM(ctx, cfg, target)
}

func (m *Manager) rotateBySwapEIP(ctx context.Context, cfg model.PoolConfig, target *model.Node) error {
	acc, err := m.store.GetAccount(target.AccountID, true)
	if err != nil {
		return fmt.Errorf("load account: %w", err)
	}
	prov, err := m.providers.Get(target.Provider)
	if err != nil {
		return err
	}

	drainTimeout := rotationDrainDuration(cfg)
	m.Emit("info", "reconciler", target.ID, fmt.Sprintf("定时轮换 [EIP热换]: 节点 %s (%s) 进入优雅排空 (最长等待 %ds)...", target.Name, target.PublicIP, int(drainTimeout.Seconds())))

	// Snapshot stats before draining
	oldIP := target.PublicIP
	prevConns, prevTx, prevRx := target.TotalConns, target.BytesTx, target.BytesRx
	if slot := m.pool.Get(target.ID); slot != nil {
		prevConns = slot.TotalConns.Load()
		prevTx = slot.BytesTx.Load()
		prevRx = slot.BytesRx.Load()
	}

	// Tell ReconcileOnce this node is temporarily draining for an in-place EIP swap so it doesn't launch an extra VM
	m.reconcileMu.Lock()
	m.swappingCount++
	m.reconcileMu.Unlock()
	defer func() {
		m.reconcileMu.Lock()
		if m.swappingCount > 0 {
			m.swappingCount--
		}
		m.reconcileMu.Unlock()
	}()

	// Step 1: Detach from routing pool and wait for in-flight TCP/UDP connections to finish cleanly
	target.Status = model.StatusDraining
	_ = m.store.UpsertNode(*target)
	m.pool.DrainAndRemove(target.ID, drainTimeout)

	// Step 2: Swap EIP on cloud provider (keeps the same VM running)
	swapCtx, cancel := context.WithTimeout(ctx, 90*time.Second)
	newIP, newEIPID, newPort, swapErr := prov.SwapEIP(swapCtx, acc, *target)
	cancel()
	if swapErr != nil {
		return swapErr
	}

	// Step 3: Record IP history & persist updated EIP while still StatusDraining (so fallback cleanup tracks the new EIP)
	_ = m.store.FinishIPRecord(*target, oldIP, "swapped", "定时轮换 EIP 热换", prevConns, prevTx, prevRx)

	target.PublicIP = newIP
	target.EIPAllocationID = newEIPID
	if target.Provider != model.ProviderLocalSim {
		target.DialHost = newIP
	}
	if newPort > 0 {
		target.ListenPort = newPort
	}
	_ = m.store.UpsertNode(*target)
	_ = m.store.UpdateBillingRecordIP(target.ID, newIP)

	// Step 4: Verify new EIP reachability BEFORE re-attaching into OutboundPool so traffic never hits an unrouted EIP
	probeWait := 1 * time.Second
	if target.Provider == model.ProviderLocalSim {
		probeWait = 150 * time.Millisecond
	}
	rtt, ready := m.probeNewNodeReadiness(ctx, *target, 5, probeWait)
	if !ready {
		return fmt.Errorf("new EIP %s:%d readiness probe timed out", target.DialHost, target.ListenPort)
	}

	// Step 5: Re-attach verified outbound slot to active routing pool
	target.Status = model.StatusActive
	target.LatencyMs = rtt
	target.LastError = ""
	target.LastHealthAt = time.Now()
	nextAt := time.Now().Add(rotationIntervalDuration(cfg))
	target.NextRotateAt = &nextAt

	if err := m.pool.AddOrReplace(*target); err != nil {
		target.Status = model.StatusDraining
		return fmt.Errorf("re-attach outbound after EIP swap: %w", err)
	}
	if slot := m.pool.Get(target.ID); slot != nil {
		slot.SetLatencyMs(rtt)
	}

	_ = m.store.UpsertNode(*target)
	_ = m.store.RecordIPStart(*target, "定时轮换 EIP 新 IP")
	m.Emit("success", "reconciler", target.ID, fmt.Sprintf("定时轮换 [EIP热换] 完成: 节点 %s 出口 IP 已切换 %s -> %s (延迟 %dms，下次轮换 %s)", target.Name, oldIP, newIP, rtt, nextAt.Format("15:04:05")))
	return nil
}

func (m *Manager) replaceNodeMakeBeforeBreak(ctx context.Context, cfg model.PoolConfig, target model.Node, isBanTriggered bool, reasonPrefix string) (*model.Node, error) {
	acc, err := m.pickRotationAccount(target)
	if err != nil {
		return nil, err
	}

	// Tell ReconcileOnce to allow 1 temporary surge node so it never scales down during replacement
	m.reconcileMu.Lock()
	m.surgeCount++
	m.reconcileMu.Unlock()
	defer func() {
		m.reconcileMu.Lock()
		if m.surgeCount > 0 {
			m.surgeCount--
		}
		m.reconcileMu.Unlock()
	}()

	// Step 1: Provision replacement VM inheriting target's Priority AND Region slot
	// (only joins OutboundPool after TCP readiness probe passes)
	regionOverride := ""
	if trimmed := strings.TrimSpace(target.Region); trimmed != "" {
		if acc.ID == target.AccountID || accountSupportsRegion(*acc, trimmed) {
			regionOverride = trimmed
		}
	}
	newNode, err := m.provisionNodeWithOptions(ctx, cfg, *acc, target.Priority, regionOverride, nil)
	if err != nil {
		return nil, err
	}

	// Step 2: Persist BanCount on old node if ban-triggered so TerminateNodeWithDrain records "banned" IP history
	if isBanTriggered {
		_ = m.store.UpsertNode(target)
	}

	// Step 3: New node is now StatusActive and live in OutboundPool; gracefully drain & destroy old node
	drainTimeout := rotationDrainDuration(cfg)
	_ = m.TerminateNodeWithDrain(ctx, target.ID, fmt.Sprintf("%s (由 %s 接管)", reasonPrefix, newNode.Name), drainTimeout)
	return newNode, nil
}

func (m *Manager) rotateByRecreateVM(ctx context.Context, cfg model.PoolConfig, target model.Node) error {
	m.Emit("info", "reconciler", target.ID, fmt.Sprintf("定时轮换 [先建后毁]: 为节点 %s (%s) 拉起替代新机 (Surge+1，保持服务 0 中断)...", target.Name, target.PublicIP))

	newNode, err := m.replaceNodeMakeBeforeBreak(ctx, cfg, target, false, "定时轮换先建后毁替换")
	if err != nil {
		m.Emit("error", "reconciler", target.ID, fmt.Sprintf("定时轮换 [先建后毁] 替代节点拉起失败 (%v)，保留旧节点 %s 继续服务 (安全回滚)", err, target.Name))
		m.backoffNodeRotation(cfg, target, err)
		return err
	}

	m.Emit("success", "reconciler", newNode.ID, fmt.Sprintf("定时轮换 [先建后毁] 完成: 新节点 %s (%s) 已接管槽位，旧节点 %s 已安全销毁", newNode.Name, newNode.PublicIP, target.Name))
	return nil
}

func (m *Manager) pickRotationAccount(target model.Node) (*model.CloudAccount, error) {
	// Prefer the same cloud account if it is still enabled (bypassing MaxInstances by +1 for surge replacement)
	if acc, err := m.store.GetAccount(target.AccountID, true); err == nil && acc.Enabled {
		return &acc, nil
	}
	accounts, err := m.store.ListAccounts(true)
	if err != nil {
		return nil, err
	}
	var enabled []model.CloudAccount
	for _, a := range accounts {
		if a.Enabled {
			enabled = append(enabled, a)
		}
	}
	if len(enabled) == 0 {
		return nil, fmt.Errorf("no enabled cloud accounts available for rotation")
	}
	nodes, _ := m.store.ListNodes(false)
	// If original account was disabled, prefer another enabled account that supports target.Region
	if targetRegion := strings.TrimSpace(target.Region); targetRegion != "" {
		if picked, anyConfigured := pickAccountForRegion(enabled, nodes, targetRegion); picked != nil {
			return picked, nil
		} else if anyConfigured {
			for i := range enabled {
				if accountSupportsRegion(enabled[i], targetRegion) {
					return &enabled[i], nil
				}
			}
		}
	}
	if picked := pickWeightedAccount(enabled, nodes); picked != nil {
		return picked, nil
	}
	return &enabled[0], nil
}

func (m *Manager) backoffNodeRotation(cfg model.PoolConfig, target model.Node, rotErr error) {
	backoff := 5 * time.Minute
	if half := rotationIntervalDuration(cfg) / 2; half < backoff {
		backoff = half
	}
	nextAt := time.Now().Add(backoff)
	target.NextRotateAt = &nextAt
	target.LastError = fmt.Sprintf("轮换回退重试: %v", rotErr)

	// If target was drained before an EIP-swap failure, restore it to active pool only if still reachable
	if target.Status == model.StatusDraining {
		if rtt, ok := probeNodeReadiness(context.Background(), target, 2, 300*time.Millisecond); ok {
			target.Status = model.StatusActive
			target.LatencyMs = rtt
			if m.pool.AddOrReplace(target) == nil {
				if slot := m.pool.Get(target.ID); slot != nil {
					slot.SetLatencyMs(rtt)
				}
			}
		} else {
			target.Status = model.StatusTainted
		}
	}
	_ = m.store.UpsertNode(target)
}
