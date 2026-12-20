package pool

import (
	"context"
	"fmt"
	"time"

	"phantomrelay/internal/cloud"
	"phantomrelay/internal/model"
	"phantomrelay/internal/store"
)

// Reaper periodically audits all enabled cloud accounts by Tag (managed-by=phantomrelay)
// and terminates orphaned or expired instances/EIPs to guarantee zero runaway billing.
type Reaper struct {
	store     *store.Store
	providers *cloud.Registry
	emit      func(level, category, nodeID, msg string)
}

func NewReaper(st *store.Store, reg *cloud.Registry, emit func(level, category, nodeID, msg string)) *Reaper {
	return &Reaper{store: st, providers: reg, emit: emit}
}

func (r *Reaper) Start(ctx context.Context) {
	// Immediate audit on startup to clean up leftovers from previous crashes/power-offs
	go r.SweepOnce(ctx)

	ticker := time.NewTicker(3 * time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			r.SweepOnce(ctx)
		}
	}
}

func (r *Reaper) SweepOnce(ctx context.Context) (int, error) {
	return r.SweepOnceWithOptions(ctx, false)
}

// SweepOnceWithOptions audits cloud accounts by Tag (managed-by=phantomrelay) and reaps
// orphaned/expired instances and idle EIPs. When includeDisabled is true (manual audit /
// emergency teardown), disabled real cloud accounts with credentials are also audited so
// temporarily disabled accounts never hide forgotten billing resources.
func (r *Reaper) SweepOnceWithOptions(ctx context.Context, includeDisabled bool) (int, error) {
	accounts, err := r.store.ListAccounts(true)
	if err != nil {
		return 0, err
	}
	nodes, err := r.store.ListNodes(false)
	if err != nil {
		return 0, err
	}
	knownInstances := make(map[string]model.Node, len(nodes))
	for _, n := range nodes {
		if n.InstanceID != "" {
			knownInstances[n.InstanceID] = n
		}
	}

	reaped := 0
	now := time.Now()
	for _, acc := range accounts {
		if !acc.Enabled {
			if !includeDisabled || acc.Provider == model.ProviderLocalSim || acc.AccessKeyID == "" {
				continue
			}
		}
		prov, err := r.providers.Get(acc.Provider)
		if err != nil {
			continue
		}
		managed, err := prov.ListManagedInstances(ctx, acc)
		if err != nil {
			continue
		}
		for _, inst := range managed {
			// Never touch instances that are already terminating or still booting
			switch inst.Status {
			case "TERMINATING", "SHUTDOWN", "PENDING", "STARTING", "Stopping", "Stopped":
				continue
			}
			knownNode, tracked := knownInstances[inst.InstanceID]
			effectiveExpire := inst.ExpireAt
			// If locally tracked & actively renewed, honor the newer local AutoReleaseAt so
			// cloud accounts without tag-write permission never get live nodes prematurely killed.
			if tracked && knownNode.Status == model.StatusActive && knownNode.AutoReleaseAt.After(effectiveExpire) {
				effectiveExpire = knownNode.AutoReleaseAt
			}
			expired := !effectiveExpire.IsZero() && now.After(effectiveExpire)
			// Never kill a tracked node that is actively draining during graceful rotation (10m safety cap)
			if tracked && knownNode.Status == model.StatusDraining && (!expired || now.Sub(effectiveExpire) < 10*time.Minute) {
				continue
			}
			// Grace period: avoid killing a freshly provisioned VM before CreateInstance saves InstanceID to SQLite
			if !tracked && !expired && !inst.CreatedAt.IsZero() && now.Sub(inst.CreatedAt) < 3*time.Minute {
				continue
			}
			if !tracked || expired {
				reason := "孤儿实例(未在本机活跃池中)"
				if expired {
					reason = "已超过 AutoRelease TTL 租期"
				}
				if err := prov.DestroyInstance(ctx, acc, inst.Region, inst.InstanceID, inst.EIPID); err != nil {
					r.emit("error", "reaper", "", fmt.Sprintf("清理 %s/%s 失败: %v", acc.Provider, inst.InstanceID, err))
				} else {
					reaped++
					r.emit("warn", "reaper", "", fmt.Sprintf("Reaper 已回收 %s 实例 %s (%s) — 原因: %s", acc.Provider, inst.InstanceID, inst.PublicIP, reason))
				}
			}
		}

		// Also sweep any unattached/idle EIPs tagged managed-by=phantomrelay
		if eipReaper, ok := prov.(cloud.OrphanEIPReaper); ok {
			if eipCount, rErr := eipReaper.ReapOrphanEIPs(ctx, acc); rErr == nil && eipCount > 0 {
				reaped += eipCount
				r.emit("warn", "reaper", "", fmt.Sprintf("Reaper 已清理 %s 账号 %s 名下 %d 个闲置未绑定 EIP（防止持续扣费）", acc.Provider, acc.Name, eipCount))
			}
		}
	}
	return reaped, nil
}
