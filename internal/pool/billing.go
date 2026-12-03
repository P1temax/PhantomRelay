package pool

import (
	"context"
	"fmt"
	"sort"
	"sync"
	"time"

	"phantomrelay/internal/cloud"
	"phantomrelay/internal/model"
	"phantomrelay/internal/store"
)

func trafficPriceForProvider(provider model.ProviderType, cfg model.PoolConfig) float64 {
	if provider == model.ProviderLocalSim {
		return 0
	}
	if cfg.TrafficPriceCNYPerGB > 0 {
		return cfg.TrafficPriceCNYPerGB
	}
	return 0.8
}

func (m *Manager) startBillingForNode(ctx context.Context, node model.Node, accountName string, cfg model.PoolConfig) {
	var acc *model.CloudAccount
	if loaded, err := m.store.GetAccount(node.AccountID, true); err == nil {
		acc = &loaded
		if accountName == "" {
			accountName = loaded.Name
		}
	}
	startedAt := node.CreatedAt
	if startedAt.IsZero() {
		startedAt = time.Now()
	}

	hourlyCost := node.HourlyCostCNY
	trafficPrice := trafficPriceForProvider(node.Provider, cfg)
	priceSource := "config-estimate"

	// Plan 1: Auto-fetch real-time compute/traffic price from cloud provider API on creation
	if acc != nil && node.Provider != model.ProviderLocalSim {
		if prov, err := m.providers.Get(node.Provider); err == nil {
			if quoter, ok := prov.(cloud.PriceQuoter); ok {
				qCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
				quote, qErr := quoter.QuoteInstancePrice(qCtx, *acc, node.Region, node.IsSpot)
				cancel()
				if qErr == nil && quote != nil && quote.HourlyPriceCNY > 0 {
					hourlyCost = quote.HourlyPriceCNY
					priceSource = quote.Source
					if quote.TrafficPriceCNYPerGB > 0 {
						trafficPrice = quote.TrafficPriceCNYPerGB
					}
					if node.HourlyCostCNY != hourlyCost {
						node.HourlyCostCNY = hourlyCost
						_ = m.store.UpsertNode(node)
					}
				}
			}
		}
	}

	_ = m.store.StartBillingRecord(model.BillingRecord{
		NodeID:               node.ID,
		NodeName:             node.Name,
		AccountID:            node.AccountID,
		AccountName:          accountName,
		Provider:             node.Provider,
		Region:               node.Region,
		InstanceID:           node.InstanceID,
		PublicIP:             node.PublicIP,
		IsSpot:               node.IsSpot,
		HourlyCostCNY:        hourlyCost,
		TrafficPriceCNYPerGB: trafficPrice,
		PriceSource:          priceSource,
		StartedAt:            startedAt,
		Status:               "running",
	})
}

// SyncCloudBilling queries all enabled real cloud accounts for live balances and official monthly bills.
func (m *Manager) SyncCloudBilling(ctx context.Context) ([]model.CloudBillSnapshot, error) {
	accs, err := m.store.ListAccounts(true)
	if err != nil {
		return nil, err
	}
	cycle := time.Now().Format("2006-01")

	var targets []model.CloudAccount
	for _, a := range accs {
		if !a.Enabled || a.Provider == model.ProviderLocalSim {
			continue
		}
		targets = append(targets, a)
	}
	if len(targets) == 0 {
		return m.store.ListCloudBillSnapshots()
	}

	var wg sync.WaitGroup
	var mu sync.Mutex
	results := make([]model.CloudBillSnapshot, 0, len(targets))

	for _, acc := range targets {
		acc := acc
		wg.Add(1)
		go func() {
			defer wg.Done()
			prov, pErr := m.providers.Get(acc.Provider)
			if pErr != nil {
				return
			}
			fetcher, ok := prov.(cloud.BillingFetcher)
			if !ok {
				return
			}
			fCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
			snap, fErr := fetcher.FetchCloudBilling(fCtx, acc, cycle)
			cancel()
			if fErr != nil {
				snap = &model.CloudBillSnapshot{
					AccountID:    acc.ID,
					AccountName:  acc.Name,
					Provider:     acc.Provider,
					Currency:     "CNY",
					BillingCycle: cycle,
					SyncedAt:     time.Now(),
					Error:        fErr.Error(),
				}
			}
			if snap != nil {
				_ = m.store.UpsertCloudBillSnapshot(*snap)
				mu.Lock()
				results = append(results, *snap)
				mu.Unlock()
			}
		}()
	}
	wg.Wait()

	m.Emit("info", "billing", "", fmt.Sprintf("已同步 %d 个云账号的官方账单与余额快照 (%s)", len(results), cycle))
	return m.store.ListCloudBillSnapshots()
}

// BillingSummary computes live + historical cost analytics, provider breakdown,
// daily cost trend, and budget alert flags.
func (m *Manager) BillingSummary(days, limit int) (model.BillingSummary, error) {
	if days <= 0 || days > 90 {
		days = 14
	}
	if limit <= 0 || limit > 1000 {
		limit = 200
	}

	cfg, _ := m.store.GetPoolConfig()
	records, err := m.store.ListBillingRecords(1000)
	if err != nil {
		return model.BillingSummary{}, err
	}

	now := time.Now()
	todayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	monthStart := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, now.Location())

	summary := model.BillingSummary{
		Currency:             "CNY",
		BudgetDailyCNY:       cfg.BudgetDailyCNY,
		BudgetMonthlyCNY:     cfg.BudgetMonthlyCNY,
		TrafficPriceCNYPerGB: cfg.TrafficPriceCNYPerGB,
	}

	// Build daily buckets for the last `days` calendar days
	dailyMap := make(map[string]*model.BillingDailyPoint, days)
	dailyKeys := make([]string, 0, days)
	for i := days - 1; i >= 0; i-- {
		d := todayStart.AddDate(0, 0, -i).Format("2006-01-02")
		dailyKeys = append(dailyKeys, d)
		dailyMap[d] = &model.BillingDailyPoint{Date: d}
	}

	provMap := make(map[model.ProviderType]*model.BillingProviderBreakdown)

	for i := range records {
		rec := &records[i]
		endTime := now
		if rec.Status == "running" {
			// Merge live traffic counters from gateway outbound pool
			if slot := m.pool.Get(rec.NodeID); slot != nil {
				rec.BytesTx = slot.BytesTx.Load()
				rec.BytesRx = slot.BytesRx.Load()
			}
			durSec := int64(now.Sub(rec.StartedAt).Seconds())
			if durSec < 0 {
				durSec = 0
			}
			rec.DurationSec = durSec
			rec.ComputeCostCNY, rec.TrafficCostCNY, rec.TotalCostCNY = store.ComputeBillingCosts(
				rec.DurationSec, rec.HourlyCostCNY, rec.BytesTx, rec.BytesRx, rec.TrafficPriceCNYPerGB,
			)
			summary.CurrentHourlyRateCNY += rec.HourlyCostCNY
			summary.ActiveNodes++
		} else if rec.EndedAt != nil {
			endTime = *rec.EndedAt
		}

		summary.TotalRecords++
		summary.TotalComputeCostCNY += rec.ComputeCostCNY
		summary.TotalTrafficCostCNY += rec.TrafficCostCNY
		summary.TotalCostCNY += rec.TotalCostCNY
		summary.TotalBytesTx += rec.BytesTx
		summary.TotalBytesRx += rec.BytesRx
		summary.TotalDurationSec += rec.DurationSec

		// Attribute cost proportionally across calendar days if a node spans midnight
		if !endTime.Before(todayStart) {
			todayRatio := overlapRatio(rec.StartedAt, endTime, todayStart, now)
			summary.TodayCostCNY += rec.TotalCostCNY * todayRatio
		}
		if !endTime.Before(monthStart) {
			monthRatio := overlapRatio(rec.StartedAt, endTime, monthStart, now)
			summary.MonthCostCNY += rec.TotalCostCNY * monthRatio
		}

		// Provider breakdown
		pb, ok := provMap[rec.Provider]
		if !ok {
			pb = &model.BillingProviderBreakdown{Provider: rec.Provider}
			provMap[rec.Provider] = pb
		}
		pb.NodeCount++
		if rec.Status == "running" {
			pb.ActiveCount++
		}
		pb.DurationSec += rec.DurationSec
		pb.BytesTx += rec.BytesTx
		pb.BytesRx += rec.BytesRx
		pb.ComputeCostCNY += rec.ComputeCostCNY
		pb.TrafficCostCNY += rec.TrafficCostCNY
		pb.TotalCostCNY += rec.TotalCostCNY

		// Daily series attribution
		for _, dayKey := range dailyKeys {
			dayStart, _ := time.ParseInLocation("2006-01-02", dayKey, now.Location())
			dayEnd := dayStart.AddDate(0, 0, 1)
			ratio := overlapRatio(rec.StartedAt, endTime, dayStart, dayEnd)
			if ratio > 0 {
				pt := dailyMap[dayKey]
				pt.ComputeCostCNY += rec.ComputeCostCNY * ratio
				pt.TrafficCostCNY += rec.TrafficCostCNY * ratio
				pt.TotalCostCNY += rec.TotalCostCNY * ratio
				pt.NodeCount++
				pt.BytesTotal += int64(float64(rec.BytesTx+rec.BytesRx) * ratio)
			}
		}
	}

	summary.ProjectedDailyCNY = summary.CurrentHourlyRateCNY * 24
	summary.ProjectedMonthlyCNY = summary.CurrentHourlyRateCNY * 24 * 30
	if summary.BudgetDailyCNY > 0 && summary.TodayCostCNY >= summary.BudgetDailyCNY {
		summary.DailyBudgetExceeded = true
	}
	if summary.BudgetMonthlyCNY > 0 && summary.MonthCostCNY >= summary.BudgetMonthlyCNY {
		summary.MonthlyBudgetExceeded = true
	}

	summary.ByProvider = make([]model.BillingProviderBreakdown, 0, len(provMap))
	for _, pb := range provMap {
		summary.ByProvider = append(summary.ByProvider, *pb)
	}
	sort.Slice(summary.ByProvider, func(i, j int) bool {
		if summary.ByProvider[i].TotalCostCNY != summary.ByProvider[j].TotalCostCNY {
			return summary.ByProvider[i].TotalCostCNY > summary.ByProvider[j].TotalCostCNY
		}
		return summary.ByProvider[i].Provider < summary.ByProvider[j].Provider
	})

	summary.DailySeries = make([]model.BillingDailyPoint, 0, len(dailyKeys))
	for _, k := range dailyKeys {
		summary.DailySeries = append(summary.DailySeries, *dailyMap[k])
	}

	if cloudBills, cbErr := m.store.ListCloudBillSnapshots(); cbErr == nil {
		summary.CloudBills = cloudBills
	} else {
		summary.CloudBills = []model.CloudBillSnapshot{}
	}

	if len(records) > limit {
		summary.Records = records[:limit]
	} else {
		summary.Records = records
	}
	return summary, nil
}

// overlapRatio returns the fraction of [start, end] that falls inside [winStart, winEnd].
func overlapRatio(start, end, winStart, winEnd time.Time) float64 {
	if end.Before(start) {
		end = start
	}
	if end.Equal(start) {
		if !start.Before(winStart) && start.Before(winEnd) {
			return 1.0
		}
		return 0
	}
	oStart := start
	if winStart.After(oStart) {
		oStart = winStart
	}
	oEnd := end
	if winEnd.Before(oEnd) {
		oEnd = winEnd
	}
	if !oEnd.After(oStart) {
		return 0
	}
	return oEnd.Sub(oStart).Seconds() / end.Sub(start).Seconds()
}
