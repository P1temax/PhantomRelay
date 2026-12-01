import { useEffect, useMemo, useState } from 'react'
import { AnimatePresence, motion } from 'motion/react'
import {
  Activity,
  CheckSquare,
  Copy,
  Eraser,
  Globe,
  Pause,
  Play,
  Radio,
  RefreshCw,
  RotateCcw,
  ScrollText,
  Search,
  Square,
  Trash2,
} from 'lucide-react'
import { useI18n, usePhantomRelayStore } from '@/store/usePhantomRelayStore'
import { Badge, Button, Card, Input, Select } from '@/components/ui/primitives'
import { cn, formatBytes, formatDateTimeShort, formatTimeShort } from '@/lib/utils'

async function copyTextToClipboard(text: string): Promise<boolean> {
  if (typeof navigator !== 'undefined' && navigator.clipboard?.writeText) {
    try {
      await navigator.clipboard.writeText(text)
      return true
    } catch {
      // Fallback for WKWebView / non-secure contexts
    }
  }
  if (typeof document === 'undefined') return false
  try {
    const ta = document.createElement('textarea')
    ta.value = text
    ta.style.position = 'fixed'
    ta.style.opacity = '0'
    ta.style.pointerEvents = 'none'
    document.body.appendChild(ta)
    ta.focus()
    ta.select()
    const ok = document.execCommand('copy')
    document.body.removeChild(ta)
    return ok
  } catch {
    return false
  }
}

const LEVEL_STYLES: Record<string, string> = {
  info: 'text-sky-500',
  success: 'text-emerald-500',
  warn: 'text-amber-500',
  error: 'text-destructive',
}

export function LiveAuditView({ mode = 'traffic' }: { mode?: 'traffic' | 'ips' | 'events' }) {
  const {
    snapshot,
    ipHistory,
    auditPaused,
    toggleAuditPaused,
    clearTraffic,
    swapNodeIP,
    fetchIPHistory,
    deleteIPHistory,
    clearIPHistory,
    pushToast,
  } = usePhantomRelayStore()
  const { t, resolvedLanguage } = useI18n()

  const viewMode = mode
  const [query, setQuery] = useState('')
  const [inboundFilter, setInboundFilter] = useState('all')
  const [statusFilter, setStatusFilter] = useState('all')
  const [catFilter, setCatFilter] = useState('all')
  const [expandedId, setExpandedId] = useState<string | null>(null)

  // IP history filters & bulk selection
  const [ipQuery, setIpQuery] = useState('')
  const [ipProviderFilter, setIpProviderFilter] = useState('all')
  const [ipRegionFilter, setIpRegionFilter] = useState('all')
  const [ipStatusFilter, setIpStatusFilter] = useState('all')
  const [ipTimeFilter, setIpTimeFilter] = useState<'all' | '1h' | 'today' | '24h' | '7d'>('all')
  const [selectedIpIds, setSelectedIpIds] = useState<Set<number>>(() => new Set())

  useEffect(() => {
    if (viewMode === 'ips') {
      fetchIPHistory()
    }
  }, [viewMode, fetchIPHistory])

  const ipRegions = useMemo(() => {
    const set = new Set<string>()
    for (const item of ipHistory) {
      if (item.region) set.add(item.region)
    }
    return Array.from(set).sort()
  }, [ipHistory])

  const records = snapshot?.recent_connections ?? []
  const allEvents = snapshot?.recent_events ?? []

  const filtered = useMemo(() => {
    const q = query.trim().toLowerCase()
    return records.filter((rec) => {
      if (inboundFilter !== 'all' && rec.inbound !== inboundFilter) return false
      if (statusFilter !== 'all' && rec.status !== statusFilter) return false
      if (!q) return true
      const haystack = [
        rec.target_addr,
        rec.sni,
        rec.http_url,
        rec.http_method,
        rec.user_agent,
        rec.node_name,
        rec.exit_ip,
        rec.route_user,
        rec.protocol_hint,
        rec.client_addr,
      ]
        .filter(Boolean)
        .join(' ')
        .toLowerCase()
      return haystack.includes(q)
    })
  }, [records, query, inboundFilter, statusFilter])

  const filteredIPs = useMemo(() => {
    const q = ipQuery.trim().toLowerCase()
    const now = Date.now()
    const todayStart = new Date()
    todayStart.setHours(0, 0, 0, 0)
    const todayMs = todayStart.getTime()

    return ipHistory.filter((item) => {
      if (ipProviderFilter !== 'all' && item.provider !== ipProviderFilter) return false
      if (ipRegionFilter !== 'all' && item.region !== ipRegionFilter) return false
      if (ipStatusFilter !== 'all' && item.status !== ipStatusFilter) return false
      if (ipTimeFilter !== 'all') {
        const ts = Date.parse(item.last_used_at || item.first_seen_at)
        if (!Number.isNaN(ts)) {
          if (ipTimeFilter === '1h' && now - ts > 3600_000) return false
          if (ipTimeFilter === 'today' && ts < todayMs) return false
          if (ipTimeFilter === '24h' && now - ts > 24 * 3600_000) return false
          if (ipTimeFilter === '7d' && now - ts > 7 * 24 * 3600_000) return false
        }
      }
      if (!q) return true
      const haystack = [item.ip, item.node_name, item.region, item.provider, item.instance_id, item.note]
        .filter(Boolean)
        .join(' ')
        .toLowerCase()
      return haystack.includes(q)
    })
  }, [ipHistory, ipQuery, ipProviderFilter, ipRegionFilter, ipStatusFilter, ipTimeFilter])

  const uniqueFilteredIPs = useMemo(() => {
    const seen = new Set<string>()
    const out: string[] = []
    for (const item of filteredIPs) {
      if (item.ip && !seen.has(item.ip)) {
        seen.add(item.ip)
        out.push(item.ip)
      }
    }
    return out
  }, [filteredIPs])

  const selectedFilteredIPs = useMemo(() => {
    const seen = new Set<string>()
    const out: string[] = []
    for (const item of filteredIPs) {
      if (selectedIpIds.has(item.id) && item.ip && !seen.has(item.ip)) {
        seen.add(item.ip)
        out.push(item.ip)
      }
    }
    return out
  }, [filteredIPs, selectedIpIds])

  const selectedFilteredCount = useMemo(
    () => filteredIPs.filter((item) => selectedIpIds.has(item.id)).length,
    [filteredIPs, selectedIpIds],
  )
  const allFilteredSelected = filteredIPs.length > 0 && selectedFilteredCount === filteredIPs.length
  const hasActiveIPFilters =
    ipQuery.trim() !== '' ||
    ipProviderFilter !== 'all' ||
    ipRegionFilter !== 'all' ||
    ipStatusFilter !== 'all' ||
    ipTimeFilter !== 'all'

  const toggleSelectIP = (id: number) => {
    setSelectedIpIds((prev) => {
      const next = new Set(prev)
      if (next.has(id)) next.delete(id)
      else next.add(id)
      return next
    })
  }

  const toggleSelectAllFiltered = () => {
    if (allFilteredSelected) {
      setSelectedIpIds((prev) => {
        const next = new Set(prev)
        for (const item of filteredIPs) next.delete(item.id)
        return next
      })
    } else {
      setSelectedIpIds((prev) => {
        const next = new Set(prev)
        for (const item of filteredIPs) next.add(item.id)
        return next
      })
    }
  }

  const resetIPFilters = () => {
    setIpQuery('')
    setIpProviderFilter('all')
    setIpRegionFilter('all')
    setIpStatusFilter('all')
    setIpTimeFilter('all')
  }

  const filteredEvents = useMemo(
    () => allEvents.filter((ev) => catFilter === 'all' || ev.category === catFilter),
    [allEvents, catFilter],
  )

  const activeCount = useMemo(
    () => records.filter((r) => r.status === 'active').length,
    [records],
  )

  const ipStatusMeta = (status: string) => {
    switch (status) {
      case 'active':
        return { label: t.audit.ipStatusActive, variant: 'success' as const, dot: 'bg-emerald-500' }
      case 'swapped':
        return { label: t.audit.ipStatusSwapped, variant: 'info' as const, dot: 'bg-sky-500' }
      case 'banned':
        return { label: t.audit.ipStatusBanned, variant: 'destructive' as const, dot: 'bg-destructive' }
      default:
        return { label: t.audit.ipStatusReleased, variant: 'outline' as const, dot: 'bg-muted-foreground/50' }
    }
  }

  const copyBulkIPs = async () => {
    const targetIPs = selectedFilteredIPs.length > 0 ? selectedFilteredIPs : uniqueFilteredIPs
    if (targetIPs.length === 0) {
      pushToast(t.audit.ipNoneToCopyToast, 'default')
      return
    }
    await copyTextToClipboard(targetIPs.join('\n'))
    pushToast(t.audit.ipCopiedAllToast(targetIPs.length), 'success')
  }

  return (
    <div className="flex h-full flex-col overflow-hidden">
      <div className="mx-auto flex h-full w-full max-w-5xl flex-col gap-4 overflow-hidden p-5">
        {/* Clean Standalone Page Header */}
        <div className="flex flex-wrap items-center justify-between gap-3">
          <div className="flex items-center gap-2.5">
            {viewMode === 'traffic' ? (
              <Activity className="h-4 w-4 text-primary" />
            ) : viewMode === 'ips' ? (
              <Globe className="h-4 w-4 text-primary" />
            ) : (
              <ScrollText className="h-4 w-4 text-primary" />
            )}
            <h1 className="text-base font-semibold tracking-tight text-foreground">
              {viewMode === 'traffic'
                ? t.nav.audit.label
                : viewMode === 'ips'
                  ? t.nav['ip-history'].label
                  : t.nav.events.label}
            </h1>
          </div>

          {viewMode === 'traffic' ? (
            <div className="flex items-center gap-2">
              <Badge variant={auditPaused ? 'warn' : 'success'} className="font-mono text-[10px]">
                {auditPaused ? t.audit.pausedBadge : t.audit.statsBadge(activeCount, records.length)}
              </Badge>
              <Button variant="outline" size="sm" onClick={toggleAuditPaused}>
                {auditPaused ? (
                  <Play className="h-3 w-3 text-emerald-500" />
                ) : (
                  <Pause className="h-3 w-3 text-amber-500" />
                )}
                {auditPaused ? t.audit.resumeBtn : t.audit.pauseBtn}
              </Button>
              <Button variant="outline" size="sm" onClick={clearTraffic}>
                <Eraser className="h-3 w-3" />
                {t.audit.clearBtn}
              </Button>
            </div>
          ) : viewMode === 'ips' ? (
            <div className="flex flex-wrap items-center gap-1.5">
              <Badge variant="outline" className="font-mono text-[10px]">
                {t.audit.ipStatsBadge(uniqueFilteredIPs.length, filteredIPs.length)}
              </Badge>
              <Button
                variant={selectedFilteredIPs.length > 0 ? 'default' : 'outline'}
                size="sm"
                onClick={() => void copyBulkIPs()}
              >
                <Copy className="h-3 w-3" />
                {selectedFilteredIPs.length > 0
                  ? t.audit.copySelectedIps(selectedFilteredIPs.length)
                  : t.audit.copyFilteredIps(uniqueFilteredIPs.length)}
              </Button>
              <Button variant="outline" size="sm" onClick={fetchIPHistory}>
                <RefreshCw className="h-3 w-3" />
                {t.audit.refreshIps}
              </Button>
              <Button
                variant="outline"
                size="sm"
                onClick={() => {
                  setSelectedIpIds(new Set())
                  void clearIPHistory()
                }}
              >
                <Eraser className="h-3 w-3" />
                {t.audit.clearIps}
              </Button>
            </div>
          ) : (
            <div className="flex items-center gap-1">
              {['all', 'reconciler', 'cloud', 'gateway', 'health', 'reaper'].map((cat) => (
                <button
                  key={cat}
                  onClick={() => setCatFilter(cat)}
                  className={cn(
                    'rounded-md px-2 py-1 font-mono text-[11px] transition-colors cursor-pointer',
                    catFilter === cat
                      ? 'bg-primary/15 text-primary font-semibold'
                      : 'text-muted-foreground hover:bg-accent hover:text-foreground',
                  )}
                >
                  {cat}
                </button>
              ))}
            </div>
          )}
        </div>

        {viewMode === 'traffic' ? (
          <>
            {/* Compact Filter Bar */}
            <div className="flex flex-wrap items-center gap-2">
              <div className="relative flex-1 min-w-[220px]">
                <Search className="pointer-events-none absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-muted-foreground" />
                <Input
                  value={query}
                  onChange={(e) => setQuery(e.target.value)}
                  placeholder={t.audit.searchPlaceholder}
                  className="pl-8 font-mono"
                />
              </div>

              <Select
                value={inboundFilter}
                onChange={(e) => setInboundFilter(e.target.value)}
                className="w-36"
              >
                <option value="all">{t.audit.allInbounds}</option>
                <option value="http">{t.audit.inboundHttp}</option>
                <option value="https-connect">HTTPS CONNECT</option>
                <option value="socks5-tcp">SOCKS5 TCP</option>
                <option value="socks5-udp">SOCKS5 UDP</option>
                <option value="tun-tcp">TUN TCP</option>
                <option value="tun-udp">TUN UDP</option>
              </Select>

              <Select
                value={statusFilter}
                onChange={(e) => setStatusFilter(e.target.value)}
                className="w-36"
              >
                <option value="all">{t.audit.allStatuses}</option>
                <option value="active">{t.audit.statusActive}</option>
                <option value="ok">{t.audit.statusOk}</option>
                <option value="error">{t.audit.statusError}</option>
                <option value="blocked">{t.audit.statusBlocked}</option>
              </Select>
            </div>

            {/* Clean Live Stream Table */}
            <Card className="flex-1 min-h-0 overflow-y-auto border-border/80 bg-card/75">
              {filtered.length === 0 ? (
                <div className="flex h-full flex-col items-center justify-center gap-2 py-16 text-muted-foreground">
                  <Radio className="h-6 w-6 opacity-35" />
                  <span className="text-xs">{t.audit.empty}</span>
                </div>
              ) : (
                <div className="divide-y divide-border/60 font-mono text-[11px]">
                  {filtered.map((rec) => {
                    const expanded = expandedId === rec.id
                    const isActive = rec.status === 'active'
                    const isErr = rec.status === 'error' || rec.status === 'blocked'
                    return (
                      <div key={rec.id} className="transition-colors hover:bg-accent/25">
                        <div
                          onClick={() => setExpandedId(expanded ? null : rec.id)}
                          className="flex items-center gap-2.5 px-3.5 py-2.5 cursor-pointer"
                        >
                          <span
                            className={cn(
                              'h-2 w-2 shrink-0 rounded-full',
                              isActive
                                ? 'bg-emerald-500 animate-pulse'
                                : isErr
                                  ? 'bg-destructive'
                                  : 'bg-muted-foreground/45',
                            )}
                          />
                          <span className="shrink-0 text-[10px] text-muted-foreground tabular-nums">
                            {formatTimeShort(rec.timestamp, resolvedLanguage)}
                          </span>

                          <Badge
                            variant={rec.inbound === 'socks5-udp' ? 'info' : 'secondary'}
                            className="text-[10px]"
                          >
                            {rec.inbound}
                          </Badge>

                          <div className="min-w-0 flex-1 truncate">
                            <span className="font-medium text-foreground">{rec.target_addr}</span>
                            {rec.sni && rec.sni !== rec.target_addr.split(':')[0] && (
                              <span className="ml-2 text-sky-500">{rec.sni}</span>
                            )}
                            {rec.http_method && (
                              <span className="ml-2 text-amber-500">
                                {rec.http_method} {rec.http_url || '/'}
                                {rec.http_status ? ` [${rec.http_status}]` : ''}
                              </span>
                            )}
                          </div>

                          <span className="hidden shrink-0 text-muted-foreground lg:inline">
                            {rec.node_name || '--'} · {rec.exit_ip || '--'}
                          </span>

                          <span className="shrink-0 text-[10px] text-muted-foreground tabular-nums">
                            {formatBytes(rec.bytes_tx + rec.bytes_rx)} ·{' '}
                            {isActive ? 'LIVE' : `${rec.duration_ms}ms`}
                          </span>
                        </div>

                        <AnimatePresence>
                          {expanded && (
                            <motion.div
                              initial={{ height: 0, opacity: 0 }}
                              animate={{ height: 'auto', opacity: 1 }}
                              exit={{ height: 0, opacity: 0 }}
                              transition={{ duration: 0.14 }}
                              className="overflow-hidden"
                            >
                              <div className="mx-3.5 mb-3 grid grid-cols-2 gap-3 rounded-lg border border-border/60 bg-muted/30 p-3 text-[11px] sm:grid-cols-4">
                                <div>
                                  <div className="text-[10px] text-muted-foreground">
                                    {t.audit.clientAddr}
                                  </div>
                                  <div className="mt-0.5 truncate text-foreground">
                                    {rec.client_addr}
                                  </div>
                                </div>
                                <div>
                                  <div className="text-[10px] text-muted-foreground">
                                    {t.audit.routeMode}
                                  </div>
                                  <div className="mt-0.5 truncate text-foreground">
                                    {rec.route_mode} {rec.route_user ? `(${rec.route_user})` : ''}
                                  </div>
                                </div>
                                <div>
                                  <div className="text-[10px] text-muted-foreground">
                                    {t.audit.exitNodeIp}
                                  </div>
                                  <div className="mt-0.5 truncate text-foreground">
                                    {rec.node_name || '--'} · {rec.exit_ip || '--'}
                                  </div>
                                </div>
                                <div>
                                  <div className="text-[10px] text-muted-foreground">
                                    {t.audit.sniffSni}
                                  </div>
                                  <div className="mt-0.5 truncate text-foreground">
                                    {rec.sni || '--'} ({rec.protocol_hint || 'tcp'})
                                  </div>
                                </div>
                                {rec.http_url && (
                                  <div className="col-span-2">
                                    <div className="text-[10px] text-muted-foreground">
                                      {t.audit.httpPath}
                                    </div>
                                    <div className="mt-0.5 truncate text-foreground">
                                      {rec.http_method} {rec.http_url}
                                    </div>
                                  </div>
                                )}
                                {rec.user_agent && (
                                  <div className="col-span-2">
                                    <div className="text-[10px] text-muted-foreground">
                                      User-Agent
                                    </div>
                                    <div className="mt-0.5 truncate text-foreground">
                                      {rec.user_agent}
                                    </div>
                                  </div>
                                )}
                                {rec.error && (
                                  <div className="col-span-full rounded bg-destructive/10 px-2.5 py-1.5 text-destructive">
                                    {t.audit.errorDetail(rec.error)}
                                  </div>
                                )}
                                <div className="col-span-full flex items-center justify-end gap-1.5 pt-1">
                                  <Button
                                    variant="outline"
                                    size="sm"
                                    onClick={() => {
                                      navigator.clipboard.writeText(rec.sni || rec.target_addr)
                                      pushToast(t.toast.targetCopied, 'success')
                                    }}
                                  >
                                    <Copy className="h-3 w-3" />
                                    {t.audit.copyTarget}
                                  </Button>
                                  {rec.node_id && (
                                    <Button
                                      variant="outline"
                                      size="sm"
                                      onClick={() => swapNodeIP(rec.node_id)}
                                    >
                                      <RefreshCw className="h-3 w-3" />
                                      {t.audit.swapNodeIp}
                                    </Button>
                                  )}
                                </div>
                              </div>
                            </motion.div>
                          )}
                        </AnimatePresence>
                      </div>
                    )
                  })}
                </div>
              )}
            </Card>
          </>
        ) : viewMode === 'ips' ? (
          <>
            {/* Used IP History Filter Bar */}
            <div className="flex flex-wrap items-center gap-2">
              <div className="relative flex-1 min-w-[200px]">
                <Search className="pointer-events-none absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-muted-foreground" />
                <Input
                  value={ipQuery}
                  onChange={(e) => setIpQuery(e.target.value)}
                  placeholder={t.audit.ipSearchPlaceholder}
                  className="pl-8 font-mono"
                />
              </div>

              <Select
                value={ipProviderFilter}
                onChange={(e) => setIpProviderFilter(e.target.value)}
                className="w-32"
              >
                <option value="all">{t.audit.allProviders}</option>
                <option value="tencent">{t.nodes.provider.tencent}</option>
                <option value="aliyun">{t.nodes.provider.aliyun}</option>
                <option value="aws">{t.nodes.provider.aws}</option>
                <option value="local-sim">{t.nodes.provider['local-sim']}</option>
              </Select>

              <Select
                value={ipRegionFilter}
                onChange={(e) => setIpRegionFilter(e.target.value)}
                className="w-36"
              >
                <option value="all">{t.audit.allRegions}</option>
                {ipRegions.map((reg) => (
                  <option key={reg} value={reg}>
                    {reg}
                  </option>
                ))}
              </Select>

              <Select
                value={ipStatusFilter}
                onChange={(e) => setIpStatusFilter(e.target.value)}
                className="w-28"
              >
                <option value="all">{t.audit.allStatuses}</option>
                <option value="active">{t.audit.ipStatusActive}</option>
                <option value="swapped">{t.audit.ipStatusSwapped}</option>
                <option value="released">{t.audit.ipStatusReleased}</option>
                <option value="banned">{t.audit.ipStatusBanned}</option>
              </Select>

              <Select
                value={ipTimeFilter}
                onChange={(e) =>
                  setIpTimeFilter(e.target.value as 'all' | '1h' | 'today' | '24h' | '7d')
                }
                className="w-32"
              >
                <option value="all">{t.audit.timeAll}</option>
                <option value="1h">{t.audit.time1h}</option>
                <option value="today">{t.audit.timeToday}</option>
                <option value="24h">{t.audit.time24h}</option>
                <option value="7d">{t.audit.time7d}</option>
              </Select>

              {hasActiveIPFilters && (
                <Button variant="ghost" size="sm" onClick={resetIPFilters}>
                  <RotateCcw className="h-3 w-3" />
                  {t.audit.resetFilters}
                </Button>
              )}
            </div>

            {/* Bulk Selection Bar */}
            {filteredIPs.length > 0 && (
              <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-border/70 bg-muted/35 px-3 py-1.5 text-[11px]">
                <button
                  type="button"
                  onClick={toggleSelectAllFiltered}
                  className="inline-flex items-center gap-1.5 font-medium text-foreground hover:text-primary cursor-pointer"
                >
                  {allFilteredSelected ? (
                    <CheckSquare className="h-3.5 w-3.5 text-primary" />
                  ) : (
                    <Square className="h-3.5 w-3.5 text-muted-foreground" />
                  )}
                  <span>{t.audit.selectAllFiltered(filteredIPs.length)}</span>
                </button>
                {selectedFilteredCount > 0 && (
                  <div className="flex items-center gap-2">
                    <span className="font-mono text-primary">
                      {t.audit.selectedCount(selectedFilteredCount)}
                    </span>
                    <button
                      type="button"
                      onClick={() => setSelectedIpIds(new Set())}
                      className="text-muted-foreground hover:text-foreground cursor-pointer"
                    >
                      {t.accounts.regionsClear}
                    </button>
                  </div>
                )}
              </div>
            )}

            {/* Persisted Used Exit IPs List */}
            <Card className="flex-1 min-h-0 overflow-y-auto border-border/80 bg-card/75">
              {filteredIPs.length === 0 ? (
                <div className="flex h-full flex-col items-center justify-center gap-2 py-16 text-muted-foreground">
                  <Globe className="h-6 w-6 opacity-35" />
                  <span className="text-xs">{t.audit.ipEmpty}</span>
                </div>
              ) : (
                <div className="divide-y divide-border/60 font-mono text-[11px]">
                  {filteredIPs.map((item) => {
                    const meta = ipStatusMeta(item.status)
                    const provLabel =
                      t.nodes.provider[item.provider as keyof typeof t.nodes.provider] ||
                      item.provider
                    const checked = selectedIpIds.has(item.id)
                    return (
                      <div
                        key={item.id}
                        className={cn(
                          'group flex flex-wrap items-center gap-x-3 gap-y-1.5 px-3.5 py-2.5 transition-colors hover:bg-accent/25',
                          checked && 'bg-primary/5',
                        )}
                      >
                        <button
                          type="button"
                          onClick={() => toggleSelectIP(item.id)}
                          className="shrink-0 text-muted-foreground hover:text-primary cursor-pointer"
                        >
                          {checked ? (
                            <CheckSquare className="h-3.5 w-3.5 text-primary" />
                          ) : (
                            <Square className="h-3.5 w-3.5" />
                          )}
                        </button>

                        <span className={cn('h-2 w-2 shrink-0 rounded-full', meta.dot)} />

                        <button
                          onClick={() => {
                            void copyTextToClipboard(item.ip)
                            pushToast(t.toast.exitIpCopied(item.ip), 'success')
                          }}
                          title={t.nodes.copyExitIpTitle}
                          className="inline-flex items-center gap-1.5 font-semibold text-foreground hover:text-primary cursor-pointer"
                        >
                          <span>{item.ip}</span>
                          <Copy className="h-3 w-3 opacity-0 transition-opacity group-hover:opacity-70" />
                        </button>

                        <Badge variant={meta.variant} className="text-[10px]">
                          {meta.label}
                        </Badge>

                        <span className="font-sans text-[11px] text-muted-foreground">
                          {provLabel} · {item.region}
                        </span>

                        <span className="hidden text-[10px] text-muted-foreground md:inline">
                          {item.node_name}
                        </span>

                        {item.note && (
                          <span className="hidden truncate font-sans text-[11px] text-muted-foreground/80 xl:inline">
                            · {item.note}
                          </span>
                        )}

                        <div className="ml-auto flex items-center gap-3 text-[10px] text-muted-foreground tabular-nums">
                          <span>{t.audit.ipConns(item.total_conns)}</span>
                          <span className="hidden sm:inline">
                            ↑{formatBytes(item.bytes_tx)} ↓{formatBytes(item.bytes_rx)}
                          </span>
                          <span>
                            {formatDateTimeShort(item.first_seen_at, resolvedLanguage)}
                            {item.released_at
                              ? ` → ${formatTimeShort(item.released_at, resolvedLanguage)}`
                              : ''}
                          </span>
                          <Button
                            variant="ghost"
                            size="icon"
                            className="h-6 w-6 text-muted-foreground/60 hover:text-destructive"
                            onClick={() => deleteIPHistory(item.id)}
                          >
                            <Trash2 className="h-3 w-3" />
                          </Button>
                        </div>
                      </div>
                    )
                  })}
                </div>
              )}
            </Card>
          </>
        ) : (
          <Card className="flex-1 min-h-0 overflow-y-auto border-border/80 bg-card/75">
            {filteredEvents.length === 0 ? (
              <div className="flex h-full items-center justify-center py-16 text-xs text-muted-foreground">
                {t.telemetry.emptyEvents}
              </div>
            ) : (
              <div className="divide-y divide-border/60 font-mono text-[11px]">
                {filteredEvents.map((ev) => (
                  <div
                    key={ev.id}
                    className="flex items-start gap-2.5 px-3.5 py-2 hover:bg-accent/25"
                  >
                    <span className="shrink-0 text-[10px] text-muted-foreground tabular-nums">
                      {formatTimeShort(ev.timestamp, resolvedLanguage)}
                    </span>
                    <span
                      className={cn(
                        'w-16 shrink-0 text-[10px] font-semibold uppercase',
                        LEVEL_STYLES[ev.level] || 'text-muted-foreground',
                      )}
                    >
                      [{ev.category}]
                    </span>
                    <span className="min-w-0 flex-1 font-sans text-xs text-foreground/90 leading-relaxed">
                      {ev.message}
                    </span>
                  </div>
                ))}
              </div>
            )}
          </Card>
        )}
      </div>
    </div>
  )
}
