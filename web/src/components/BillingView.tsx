import { useEffect, useMemo, useState } from 'react'
import {
  AlertTriangle,
  Calendar,
  Cloud,
  Coins,
  Download,
  RefreshCw,
  Save,
  Trash2,
  TrendingUp,
  Wallet,
} from 'lucide-react'
import { apiUrl } from '@/lib/env'
import { getBillingMessages } from '@/lib/billingI18n'
import { cn, formatBytes, formatDateTimeShort, formatUptime } from '@/lib/utils'
import { useI18n, usePhantomRelayStore } from '@/store/usePhantomRelayStore'
import { Button, Input } from '@/components/ui/primitives'

function formatCNY(v: number, digits = 2): string {
  if (!Number.isFinite(v)) return '¥0.00'
  if (v > 0 && v < 0.01 && digits <= 2) return `¥${v.toFixed(4)}`
  return `¥${v.toFixed(digits)}`
}

export function BillingView() {
  const {
    billingSummary,
    billingLoading,
    billingSyncing,
    fetchBillingSummary,
    updateBillingBudget,
    clearBillingHistory,
    syncCloudBilling,
  } = usePhantomRelayStore()
  const { resolvedLanguage } = useI18n()
  const bm = getBillingMessages(resolvedLanguage)

  const [days, setDays] = useState(14)
  const [dailyBudget, setDailyBudget] = useState('')
  const [monthlyBudget, setMonthlyBudget] = useState('')
  const [trafficPrice, setTrafficPrice] = useState('')
  const [statusFilter, setStatusFilter] = useState<'all' | 'running' | 'finished'>('all')
  const [savingBudget, setSavingBudget] = useState(false)

  useEffect(() => {
    fetchBillingSummary(days)
    const timer = window.setInterval(() => {
      fetchBillingSummary(days)
    }, 5000)
    return () => window.clearInterval(timer)
  }, [days, fetchBillingSummary])

  useEffect(() => {
    if (!billingSummary) return
    setDailyBudget(String(billingSummary.budget_daily_cny ?? 0))
    setMonthlyBudget(String(billingSummary.budget_monthly_cny ?? 0))
    setTrafficPrice(String(billingSummary.traffic_price_cny_per_gb ?? 0.8))
  }, [
    billingSummary?.budget_daily_cny,
    billingSummary?.budget_monthly_cny,
    billingSummary?.traffic_price_cny_per_gb,
  ])

  const handleSaveBudget = async () => {
    setSavingBudget(true)
    try {
      await updateBillingBudget({
        budget_daily_cny: Math.max(0, Number(dailyBudget) || 0),
        budget_monthly_cny: Math.max(0, Number(monthlyBudget) || 0),
        traffic_price_cny_per_gb: Math.max(0, Number(trafficPrice) || 0),
      })
    } finally {
      setSavingBudget(false)
    }
  }

  const handleExportCSV = () => {
    window.open(apiUrl('/api/v1/billing/export'), '_blank')
  }

  const filteredRecords = useMemo(() => {
    const list = billingSummary?.records ?? []
    if (statusFilter === 'all') return list
    return list.filter((r) => r.status === statusFilter)
  }, [billingSummary?.records, statusFilter])

  const maxDailyCost = useMemo(() => {
    const series = billingSummary?.daily_series ?? []
    return Math.max(0.01, ...series.map((d) => d.total_cost_cny))
  }, [billingSummary?.daily_series])

  const dailyPct =
    billingSummary && billingSummary.budget_daily_cny > 0
      ? Math.min(100, (billingSummary.today_cost_cny / billingSummary.budget_daily_cny) * 100)
      : 0
  const monthlyPct =
    billingSummary && billingSummary.budget_monthly_cny > 0
      ? Math.min(100, (billingSummary.month_cost_cny / billingSummary.budget_monthly_cny) * 100)
      : 0

  return (
    <div className="flex h-full flex-col overflow-hidden">
      {/* Header */}
      <div className="flex shrink-0 flex-wrap items-center justify-between gap-3 border-b border-border/80 bg-card/40 px-5 py-3.5">
        <div className="flex items-center gap-2.5">
          <div className="flex h-8 w-8 items-center justify-center rounded-lg bg-primary/12 text-primary">
            <Wallet className="h-4 w-4" />
          </div>
          <div>
            <h1 className="text-sm font-semibold tracking-tight text-foreground">{bm.title}</h1>
            <p className="text-[11px] text-muted-foreground">{bm.subtitle}</p>
          </div>
        </div>

        <div className="flex items-center gap-2">
          <div className="flex rounded-md border border-border/80 bg-background/70 p-0.5 text-[11px]">
            {[7, 14, 30].map((d) => (
              <button
                key={d}
                type="button"
                onClick={() => setDays(d)}
                className={cn(
                  'rounded px-2 py-1 font-mono transition-colors cursor-pointer',
                  days === d
                    ? 'bg-primary text-primary-foreground'
                    : 'text-muted-foreground hover:text-foreground',
                )}
              >
                {d}d
              </button>
            ))}
          </div>

          <Button
            variant="default"
            size="sm"
            onClick={() => syncCloudBilling()}
            disabled={billingSyncing}
            title={bm.syncTooltip}
            className="h-7 gap-1.5 text-xs"
          >
            <Cloud className={cn('h-3.5 w-3.5', billingSyncing && 'animate-pulse')} />
            {billingSyncing ? bm.syncing : bm.syncBtn}
          </Button>
          <Button
            variant="outline"
            size="sm"
            onClick={() => fetchBillingSummary(days)}
            disabled={billingLoading}
            className="h-7 gap-1.5 text-xs"
          >
            <RefreshCw className={cn('h-3.5 w-3.5', billingLoading && 'animate-spin')} />
            {bm.refresh}
          </Button>
          <Button variant="outline" size="sm" onClick={handleExportCSV} className="h-7 gap-1.5 text-xs">
            <Download className="h-3.5 w-3.5" />
            CSV
          </Button>
          <Button
            variant="outline"
            size="sm"
            onClick={() => clearBillingHistory()}
            className="h-7 gap-1.5 text-xs text-destructive hover:bg-destructive/10"
          >
            <Trash2 className="h-3.5 w-3.5" />
            {bm.clearHistory}
          </Button>
        </div>
      </div>

      {/* Scrollable Body */}
      <div className="min-h-0 flex-1 space-y-4 overflow-y-auto p-5">
        {/* Budget Exceeded Banner */}
        {(billingSummary?.daily_budget_exceeded || billingSummary?.monthly_budget_exceeded) && (
          <div className="flex items-center gap-2.5 rounded-lg border border-destructive/40 bg-destructive/10 px-4 py-2.5 text-xs text-destructive">
            <AlertTriangle className="h-4 w-4 shrink-0" />
            <span>
              {bm.budgetAlert(
                formatCNY(billingSummary.today_cost_cny),
                formatCNY(billingSummary.budget_daily_cny),
                formatCNY(billingSummary.month_cost_cny),
                formatCNY(billingSummary.budget_monthly_cny),
              )}
            </span>
          </div>
        )}

        {/* Top KPI Cards */}
        <div className="grid grid-cols-1 gap-3 sm:grid-cols-2 xl:grid-cols-4">
          <div className="rounded-xl border border-border/80 bg-card/70 p-4">
            <div className="flex items-center justify-between text-[11px] text-muted-foreground">
              <span>{bm.burnRate}</span>
              <TrendingUp className="h-3.5 w-3.5 text-primary" />
            </div>
            <div className="mt-2 font-mono text-2xl font-semibold tabular-nums text-foreground">
              {formatCNY(billingSummary?.current_hourly_rate_cny ?? 0, 2)}
              <span className="ml-1 text-xs font-normal text-muted-foreground">/h</span>
            </div>
            <div className="mt-1.5 flex items-center justify-between text-[11px] text-muted-foreground">
              <span>
                {bm.running}: {billingSummary?.active_nodes ?? 0}
              </span>
              <span className="font-mono">
                {bm.estDay} {formatCNY(billingSummary?.projected_daily_cny ?? 0)}
              </span>
            </div>
          </div>

          <div className="rounded-xl border border-border/80 bg-card/70 p-4">
            <div className="flex items-center justify-between text-[11px] text-muted-foreground">
              <span>{bm.todaySpend}</span>
              <Calendar className="h-3.5 w-3.5 text-emerald-500" />
            </div>
            <div className="mt-2 font-mono text-2xl font-semibold tabular-nums text-foreground">
              {formatCNY(billingSummary?.today_cost_cny ?? 0)}
            </div>
            {billingSummary && billingSummary.budget_daily_cny > 0 ? (
              <div className="mt-2 space-y-1">
                <div className="h-1.5 w-full overflow-hidden rounded-full bg-muted">
                  <div
                    className={cn(
                      'h-full rounded-full transition-all',
                      billingSummary.daily_budget_exceeded ? 'bg-destructive' : 'bg-emerald-500',
                    )}
                    style={{ width: `${dailyPct}%` }}
                  />
                </div>
                <div className="flex justify-between font-mono text-[10px] text-muted-foreground">
                  <span>{dailyPct.toFixed(0)}%</span>
                  <span>
                    {bm.dailyLimit} {formatCNY(billingSummary.budget_daily_cny)}
                  </span>
                </div>
              </div>
            ) : (
              <div className="mt-1.5 text-[11px] text-muted-foreground">{bm.noDailyCap}</div>
            )}
          </div>

          <div className="rounded-xl border border-border/80 bg-card/70 p-4">
            <div className="flex items-center justify-between text-[11px] text-muted-foreground">
              <span>{bm.monthSpend}</span>
              <Coins className="h-3.5 w-3.5 text-amber-500" />
            </div>
            <div className="mt-2 font-mono text-2xl font-semibold tabular-nums text-foreground">
              {formatCNY(billingSummary?.month_cost_cny ?? 0)}
            </div>
            {billingSummary && billingSummary.budget_monthly_cny > 0 ? (
              <div className="mt-2 space-y-1">
                <div className="h-1.5 w-full overflow-hidden rounded-full bg-muted">
                  <div
                    className={cn(
                      'h-full rounded-full transition-all',
                      billingSummary.monthly_budget_exceeded ? 'bg-destructive' : 'bg-amber-500',
                    )}
                    style={{ width: `${monthlyPct}%` }}
                  />
                </div>
                <div className="flex justify-between font-mono text-[10px] text-muted-foreground">
                  <span>{monthlyPct.toFixed(0)}%</span>
                  <span>
                    {bm.monthlyLimit} {formatCNY(billingSummary.budget_monthly_cny)}
                  </span>
                </div>
              </div>
            ) : (
              <div className="mt-1.5 text-[11px] text-muted-foreground">
                {bm.estMonth} {formatCNY(billingSummary?.projected_monthly_cny ?? 0)}
              </div>
            )}
          </div>

          <div className="rounded-xl border border-border/80 bg-card/70 p-4">
            <div className="flex items-center justify-between text-[11px] text-muted-foreground">
              <span>{bm.allTimeTotal}</span>
              <Wallet className="h-3.5 w-3.5 text-sky-500" />
            </div>
            <div className="mt-2 font-mono text-2xl font-semibold tabular-nums text-foreground">
              {formatCNY(billingSummary?.total_cost_cny ?? 0)}
            </div>
            <div className="mt-1.5 flex items-center justify-between font-mono text-[10px] text-muted-foreground">
              <span>
                {bm.compute} {formatCNY(billingSummary?.total_compute_cost_cny ?? 0)}
              </span>
              <span>
                {bm.traffic} {formatCNY(billingSummary?.total_traffic_cost_cny ?? 0)}
              </span>
            </div>
          </div>
        </div>

        {/* Chart + Provider Breakdown */}
        <div className="grid grid-cols-1 gap-4 lg:grid-cols-3">
          {/* Daily Trend Bar Chart */}
          <div className="rounded-xl border border-border/80 bg-card/70 p-4 lg:col-span-2">
            <div className="mb-3 flex items-center justify-between">
              <div>
                <h2 className="text-xs font-semibold text-foreground">{bm.trendTitle(days)}</h2>
                <p className="text-[11px] text-muted-foreground">{bm.trendSubtitle}</p>
              </div>
              <div className="flex items-center gap-3 text-[10px] text-muted-foreground">
                <span className="flex items-center gap-1">
                  <span className="h-2 w-2 rounded-xs bg-primary" />
                  {bm.compute}
                </span>
                <span className="flex items-center gap-1">
                  <span className="h-2 w-2 rounded-xs bg-emerald-500" />
                  {bm.traffic}
                </span>
              </div>
            </div>

            <div className="flex h-40 items-end gap-1.5 pt-3">
              {(billingSummary?.daily_series ?? []).map((pt) => {
                const totalH = Math.max(4, Math.round((pt.total_cost_cny / maxDailyCost) * 100))
                const trafficShare =
                  pt.total_cost_cny > 0 ? Math.round((pt.traffic_cost_cny / pt.total_cost_cny) * 100) : 0
                return (
                  <div
                    key={pt.date}
                    className="group flex h-full flex-1 flex-col items-center justify-end gap-1"
                    title={`${pt.date}\n${bm.colTotal}: ${formatCNY(pt.total_cost_cny, 4)}\n${bm.compute}: ${formatCNY(pt.compute_cost_cny, 4)}\n${bm.traffic}: ${formatCNY(pt.traffic_cost_cny, 4)} (${formatBytes(pt.bytes_total)})`}
                  >
                    <div className="flex w-full flex-1 items-end">
                      <div
                        className="flex w-full flex-col justify-end overflow-hidden rounded-t bg-primary/80 transition-all group-hover:bg-primary"
                        style={{ height: `${pt.total_cost_cny > 0 ? totalH : 2}%` }}
                      >
                        {trafficShare > 0 && (
                          <div
                            className="w-full bg-emerald-500"
                            style={{ height: `${trafficShare}%` }}
                          />
                        )}
                      </div>
                    </div>
                    <span className="font-mono text-[9px] text-muted-foreground">
                      {pt.date.slice(5)}
                    </span>
                  </div>
                )
              })}
            </div>
          </div>

          {/* Provider Breakdown */}
          <div className="rounded-xl border border-border/80 bg-card/70 p-4">
            <div className="mb-3 flex items-center justify-between">
              <h2 className="text-xs font-semibold text-foreground">{bm.byProvider}</h2>
              <Cloud className="h-3.5 w-3.5 text-muted-foreground" />
            </div>

            {(billingSummary?.by_provider ?? []).length === 0 ? (
              <div className="flex h-36 items-center justify-center text-xs text-muted-foreground">
                {bm.noRecords}
              </div>
            ) : (
              <div className="space-y-2.5">
                {(billingSummary?.by_provider ?? []).map((p) => (
                  <div
                    key={p.provider}
                    className="rounded-lg border border-border/60 bg-background/60 p-2.5"
                  >
                    <div className="flex items-center justify-between">
                      <span className="font-mono text-xs font-semibold uppercase text-foreground">
                        {p.provider}
                      </span>
                      <span className="font-mono text-xs font-semibold text-primary">
                        {formatCNY(p.total_cost_cny)}
                      </span>
                    </div>
                    <div className="mt-1 flex items-center justify-between text-[10px] text-muted-foreground">
                      <span>
                        {bm.nodes}: {p.node_count} ({p.active_count} {bm.active})
                      </span>
                      <span className="font-mono">{formatUptime(p.duration_sec)}</span>
                    </div>
                    <div className="mt-0.5 flex items-center justify-between font-mono text-[10px] text-muted-foreground">
                      <span>
                        {bm.traffic}: {formatBytes(p.bytes_tx + p.bytes_rx)}
                      </span>
                      <span>
                        {formatCNY(p.compute_cost_cny)} + {formatCNY(p.traffic_cost_cny)}
                      </span>
                    </div>
                  </div>
                ))}
              </div>
            )}
          </div>
        </div>

        {/* Cloud Official Bills & Real-Time Balances */}
        <div className="rounded-xl border border-border/80 bg-card/70 p-4">
          <div className="mb-3 flex flex-wrap items-center justify-between gap-2">
            <div>
              <h2 className="text-xs font-semibold text-foreground">{bm.officialTitle}</h2>
              <p className="text-[11px] text-muted-foreground">{bm.officialSubtitle}</p>
            </div>
            <span className="font-mono text-[10px] text-muted-foreground">{bm.officialHint}</span>
          </div>

          {(billingSummary?.cloud_bills ?? []).length === 0 ? (
            <div className="rounded-lg border border-dashed border-border/70 bg-background/40 px-4 py-5 text-center text-xs text-muted-foreground">
              {bm.officialEmpty}
            </div>
          ) : (
            <div className="grid grid-cols-1 gap-3 md:grid-cols-2 xl:grid-cols-3">
              {(billingSummary?.cloud_bills ?? []).map((cb) => (
                <div
                  key={cb.account_id}
                  className="rounded-lg border border-border/70 bg-background/60 p-3"
                >
                  <div className="flex items-center justify-between gap-2">
                    <div className="min-w-0">
                      <div className="truncate text-xs font-semibold text-foreground">
                        {cb.account_name}
                      </div>
                      <div className="font-mono text-[10px] uppercase text-muted-foreground">
                        {cb.provider} · {cb.billing_cycle} · {cb.source}
                      </div>
                    </div>
                    <span className="shrink-0 font-mono text-[10px] text-muted-foreground">
                      {formatDateTimeShort(cb.synced_at, resolvedLanguage)}
                    </span>
                  </div>

                  <div className="mt-2.5 grid grid-cols-2 gap-2 rounded-md bg-muted/30 p-2 font-mono text-[11px]">
                    <div>
                      <div className="font-sans text-[10px] text-muted-foreground">{bm.balance}</div>
                      <div className="font-semibold text-emerald-600 dark:text-emerald-400">
                        {cb.available_balance != null
                          ? `${cb.available_balance.toFixed(2)} ${cb.currency}`
                          : '--'}
                      </div>
                    </div>
                    <div>
                      <div className="font-sans text-[10px] text-muted-foreground">
                        {bm.officialMtd}
                      </div>
                      <div className="font-semibold text-foreground">
                        {cb.month_official_cost.toFixed(2)} {cb.currency}
                        {cb.currency !== 'CNY' && (
                          <span className="ml-1 text-[10px] font-normal text-muted-foreground">
                            (≈{formatCNY(cb.month_official_cost_cny)})
                          </span>
                        )}
                      </div>
                    </div>
                  </div>

                  {cb.error && (
                    <div className="mt-2 rounded bg-destructive/10 px-2 py-1 text-[10px] text-destructive">
                      {cb.error}
                    </div>
                  )}
                </div>
              ))}
            </div>
          )}
        </div>

        {/* Budget & Pricing Settings */}
        <div className="rounded-xl border border-border/80 bg-card/70 p-4">
          <div className="flex flex-wrap items-end gap-3">
            <div className="min-w-[140px] flex-1">
              <label className="mb-1 block text-[11px] font-medium text-muted-foreground">
                {bm.dailyBudgetLabel}
              </label>
              <Input
                type="number"
                step="1"
                min="0"
                value={dailyBudget}
                onChange={(e) => setDailyBudget(e.target.value)}
                className="h-8 font-mono text-xs"
              />
            </div>
            <div className="min-w-[140px] flex-1">
              <label className="mb-1 block text-[11px] font-medium text-muted-foreground">
                {bm.monthlyBudgetLabel}
              </label>
              <Input
                type="number"
                step="5"
                min="0"
                value={monthlyBudget}
                onChange={(e) => setMonthlyBudget(e.target.value)}
                className="h-8 font-mono text-xs"
              />
            </div>
            <div className="min-w-[140px] flex-1">
              <label className="mb-1 block text-[11px] font-medium text-muted-foreground">
                {bm.trafficRateLabel}
              </label>
              <Input
                type="number"
                step="0.05"
                min="0"
                value={trafficPrice}
                onChange={(e) => setTrafficPrice(e.target.value)}
                className="h-8 font-mono text-xs"
              />
            </div>
            <Button
              size="sm"
              onClick={handleSaveBudget}
              disabled={savingBudget}
              className="h-8 gap-1.5 text-xs"
            >
              <Save className="h-3.5 w-3.5" />
              {bm.saveBudget}
            </Button>
          </div>
        </div>

        {/* Detailed Billing Ledger Table */}
        <div className="rounded-xl border border-border/80 bg-card/70">
          <div className="flex flex-wrap items-center justify-between gap-2 border-b border-border/70 px-4 py-3">
            <h2 className="text-xs font-semibold text-foreground">
              {bm.ledgerTitle} ({filteredRecords.length})
            </h2>
            <div className="flex rounded-md border border-border/80 bg-background/70 p-0.5 text-[11px]">
              {(['all', 'running', 'finished'] as const).map((st) => (
                <button
                  key={st}
                  type="button"
                  onClick={() => setStatusFilter(st)}
                  className={cn(
                    'rounded px-2.5 py-1 transition-colors cursor-pointer',
                    statusFilter === st
                      ? 'bg-primary text-primary-foreground'
                      : 'text-muted-foreground hover:text-foreground',
                  )}
                >
                  {st === 'all'
                    ? bm.filterAll
                    : st === 'running'
                      ? bm.filterRunning
                      : bm.filterFinished}
                </button>
              ))}
            </div>
          </div>

          <div className="overflow-x-auto">
            <table className="w-full text-left text-xs">
              <thead>
                <tr className="border-b border-border/60 bg-muted/30 text-[10px] uppercase tracking-wider text-muted-foreground">
                  <th className="px-4 py-2 font-medium">{bm.colNodeIp}</th>
                  <th className="px-3 py-2 font-medium">{bm.colProviderRegion}</th>
                  <th className="px-3 py-2 font-medium">{bm.colStatus}</th>
                  <th className="px-3 py-2 font-medium">{bm.colStarted}</th>
                  <th className="px-3 py-2 font-medium">{bm.colDuration}</th>
                  <th className="px-3 py-2 font-medium">{bm.colTraffic}</th>
                  <th className="px-3 py-2 text-right font-medium">{bm.colCompute}</th>
                  <th className="px-3 py-2 text-right font-medium">{bm.colTrafficCost}</th>
                  <th className="px-4 py-2 text-right font-medium">{bm.colTotal}</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-border/50 font-mono text-[11px]">
                {filteredRecords.length === 0 ? (
                  <tr>
                    <td colSpan={9} className="px-4 py-8 text-center font-sans text-xs text-muted-foreground">
                      {bm.emptyLedger}
                    </td>
                  </tr>
                ) : (
                  filteredRecords.map((r) => (
                    <tr key={r.node_id} className="hover:bg-accent/40">
                      <td className="px-4 py-2">
                        <div className="font-medium text-foreground">{r.node_name}</div>
                        <div className="text-[10px] text-muted-foreground">{r.public_ip || '--'}</div>
                      </td>
                      <td className="px-3 py-2">
                        <div className="flex items-center gap-1.5">
                          <span className="uppercase text-foreground">{r.provider}</span>
                          {r.is_spot && (
                            <span className="rounded bg-amber-500/15 px-1 py-0.5 text-[9px] text-amber-600 dark:text-amber-400">
                              SPOT
                            </span>
                          )}
                          {r.price_source && r.price_source !== 'config-estimate' && (
                            <span
                              title={r.price_source}
                              className="rounded bg-sky-500/15 px-1 py-0.5 text-[9px] text-sky-600 dark:text-sky-400"
                            >
                              {bm.liveBadge}
                            </span>
                          )}
                        </div>
                        <div className="text-[10px] text-muted-foreground">{r.region}</div>
                      </td>
                      <td className="px-3 py-2">
                        <span
                          className={cn(
                            'inline-flex items-center gap-1 rounded-full px-2 py-0.5 text-[10px]',
                            r.status === 'running'
                              ? 'bg-emerald-500/15 text-emerald-600 dark:text-emerald-400'
                              : 'bg-muted text-muted-foreground',
                          )}
                        >
                          <span
                            className={cn(
                              'h-1.5 w-1.5 rounded-full',
                              r.status === 'running' ? 'bg-emerald-500 animate-pulse' : 'bg-muted-foreground/60',
                            )}
                          />
                          {r.status === 'running' ? bm.statusRunning : bm.statusFinished}
                        </span>
                      </td>
                      <td className="px-3 py-2 text-muted-foreground">
                        {formatDateTimeShort(r.started_at, resolvedLanguage)}
                      </td>
                      <td className="px-3 py-2 text-foreground">{formatUptime(r.duration_sec)}</td>
                      <td className="px-3 py-2 text-muted-foreground">
                        {formatBytes(r.bytes_tx)} / {formatBytes(r.bytes_rx)}
                      </td>
                      <td className="px-3 py-2 text-right text-muted-foreground">
                        {formatCNY(r.compute_cost_cny, 4)}
                      </td>
                      <td className="px-3 py-2 text-right text-muted-foreground">
                        {formatCNY(r.traffic_cost_cny, 4)}
                      </td>
                      <td className="px-4 py-2 text-right font-semibold text-foreground">
                        {formatCNY(r.total_cost_cny, 4)}
                      </td>
                    </tr>
                  ))
                )}
              </tbody>
            </table>
          </div>
        </div>
      </div>
    </div>
  )
}
