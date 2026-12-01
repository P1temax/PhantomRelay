import { useState } from 'react'
import { AnimatePresence, motion } from 'motion/react'
import {
  Activity,
  ChevronDown,
  ChevronUp,
  Eraser,
  Pause,
  Play,
  Radio,
  ScrollText,
  Terminal,
} from 'lucide-react'
import { useI18n, usePhantomRelayStore } from '@/store/usePhantomRelayStore'
import { Badge, Button } from '@/components/ui/primitives'
import { cn, formatBytes, formatTimeShort, formatUptime } from '@/lib/utils'

const LEVEL_STYLES: Record<string, string> = {
  info: 'text-sky-500',
  success: 'text-emerald-500',
  warn: 'text-amber-500',
  error: 'text-destructive',
}

export function TelemetryPanel() {
  const {
    wsConnected,
    drawerOpen,
    toggleDrawer,
    telemetryTab,
    setTelemetryTab,
    snapshot,
    auditPaused,
    toggleAuditPaused,
    clearTraffic,
  } = usePhantomRelayStore()
  const { t, resolvedLanguage } = useI18n()
  const [catFilter, setCatFilter] = useState<string>('all')

  const connections = snapshot?.recent_connections ?? []
  const events = (snapshot?.recent_events ?? []).filter(
    (e) => catFilter === 'all' || e.category === catFilter,
  )

  return (
    <div className="shrink-0 border-t border-border/80 bg-card/75 backdrop-blur-sm">
      {/* Collapsible Console Drawer */}
      <AnimatePresence initial={false}>
        {drawerOpen && (
          <motion.div
            initial={{ height: 0, opacity: 0 }}
            animate={{ height: 224, opacity: 1 }}
            exit={{ height: 0, opacity: 0 }}
            transition={{ duration: 0.18, ease: 'easeOut' }}
            className="flex flex-col overflow-hidden border-b border-border/70 bg-background/95"
          >
            {/* Drawer Toolbar */}
            <div className="flex items-center justify-between border-b border-border/70 px-3 py-1.5">
              <div className="flex items-center gap-1 rounded-md bg-muted/60 p-0.5">
                {[
                  { id: 'traffic' as const, label: t.telemetry.tabTraffic, icon: Activity, count: connections.length },
                  { id: 'events' as const, label: t.telemetry.tabEvents, icon: ScrollText, count: events.length },
                ].map((tab) => {
                  const Icon = tab.icon
                  const active = telemetryTab === tab.id
                  return (
                    <button
                      key={tab.id}
                      onClick={() => setTelemetryTab(tab.id)}
                      className={cn(
                        'relative flex items-center gap-1.5 rounded px-2.5 py-1 text-[11px] font-medium transition-colors cursor-pointer',
                        active ? 'text-foreground' : 'text-muted-foreground hover:text-foreground',
                      )}
                    >
                      {active && (
                        <motion.div
                          layoutId="nova-telemetry-tab"
                          transition={{ type: 'spring', stiffness: 480, damping: 36 }}
                          className="absolute inset-0 rounded bg-background shadow-xs border border-border/70"
                        />
                      )}
                      <Icon className="relative z-10 h-3 w-3" />
                      <span className="relative z-10">{tab.label}</span>
                      <span className="relative z-10 font-mono text-[10px] text-muted-foreground">
                        {tab.count}
                      </span>
                    </button>
                  )
                })}
              </div>

              {telemetryTab === 'traffic' ? (
                <div className="flex items-center gap-1">
                  <Button variant="ghost" size="sm" onClick={toggleAuditPaused} className="h-6 px-2 text-[10px]">
                    {auditPaused ? (
                      <Play className="h-3 w-3 text-emerald-500" />
                    ) : (
                      <Pause className="h-3 w-3 text-amber-500" />
                    )}
                    {auditPaused ? t.telemetry.resume : t.telemetry.pause}
                  </Button>
                  <Button variant="ghost" size="sm" onClick={clearTraffic} className="h-6 px-2 text-[10px]">
                    <Eraser className="h-3 w-3" />
                    {t.telemetry.clear}
                  </Button>
                </div>
              ) : (
                <div className="flex items-center gap-1">
                  {['all', 'reconciler', 'cloud', 'gateway', 'health', 'reaper'].map((cat) => (
                    <button
                      key={cat}
                      onClick={() => setCatFilter(cat)}
                      className={cn(
                        'rounded px-1.5 py-0.5 text-[10px] font-mono transition-colors cursor-pointer',
                        catFilter === cat
                          ? 'bg-primary/15 text-primary font-semibold'
                          : 'text-muted-foreground hover:bg-accent',
                      )}
                    >
                      {cat}
                    </button>
                  ))}
                </div>
              )}
            </div>

            {/* Drawer Body */}
            <div className="flex-1 overflow-y-auto font-mono text-[11px]">
              {telemetryTab === 'traffic' ? (
                connections.length === 0 ? (
                  <div className="flex h-full flex-col items-center justify-center gap-1.5 text-muted-foreground">
                    <Radio className="h-4 w-4 opacity-40" />
                    <span className="font-sans text-xs">{t.telemetry.emptyTraffic}</span>
                  </div>
                ) : (
                  <div className="divide-y divide-border/50">
                    {connections.map((rec) => (
                      <div
                        key={rec.id}
                        className="flex items-center gap-2 px-3 py-1.5 hover:bg-accent/35"
                      >
                        <span
                          className={cn(
                            'h-1.5 w-1.5 shrink-0 rounded-full',
                            rec.status === 'active'
                              ? 'bg-emerald-500 animate-pulse'
                              : rec.status === 'ok'
                                ? 'bg-emerald-500/60'
                                : 'bg-destructive',
                          )}
                        />
                        <span className="shrink-0 text-[10px] text-muted-foreground tabular-nums">
                          {formatTimeShort(rec.timestamp, resolvedLanguage)}
                        </span>
                        <Badge
                          variant={rec.inbound === 'socks5-udp' ? 'info' : 'secondary'}
                          className="shrink-0 text-[10px]"
                        >
                          {rec.inbound}
                        </Badge>
                        <span className="min-w-[130px] flex-1 truncate text-foreground">
                          {rec.target_addr}
                          {rec.sni && rec.sni !== rec.target_addr.split(':')[0] && (
                            <span className="ml-1.5 text-sky-500">[{rec.sni}]</span>
                          )}
                        </span>
                        <span className="hidden shrink-0 text-muted-foreground sm:inline">
                          → {rec.node_name || '--'} ({rec.exit_ip || '--'})
                        </span>
                        <span className="shrink-0 text-[10px] text-muted-foreground tabular-nums">
                          {formatBytes(rec.bytes_tx + rec.bytes_rx)} ·{' '}
                          {rec.status === 'active' ? 'LIVE' : `${rec.duration_ms}ms`}
                        </span>
                      </div>
                    ))}
                  </div>
                )
              ) : events.length === 0 ? (
                <div className="flex h-full items-center justify-center font-sans text-xs text-muted-foreground">
                  {t.telemetry.emptyEvents}
                </div>
              ) : (
                <div className="divide-y divide-border/50">
                  {events.map((ev) => (
                    <div
                      key={ev.id}
                      className="flex items-start gap-2 px-3 py-1.5 hover:bg-accent/35"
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
                      <span className="min-w-0 flex-1 font-sans text-[11px] text-foreground/90 leading-relaxed">
                        {ev.message}
                      </span>
                    </div>
                  ))}
                </div>
              )}
            </div>
          </motion.div>
        )}
      </AnimatePresence>

      {/* Compact 30px Bottom Status Bar */}
      <div className="flex h-[30px] items-center justify-between px-3.5 text-[11px] text-muted-foreground select-none">
        <div className="flex items-center gap-3.5 font-mono text-[10px]">
          <span className="inline-flex items-center gap-1.5 font-sans text-[11px]">
            <span
              className={cn(
                'h-1.5 w-1.5 rounded-full',
                wsConnected ? 'bg-emerald-500' : 'bg-destructive animate-pulse',
              )}
            />
            <span className={wsConnected ? 'text-foreground/80' : 'text-destructive'}>
              {wsConnected ? t.app.wsOnline : t.app.wsReconnecting}
            </span>
          </span>
          <span className="text-border">|</span>
          <span>
            {t.app.activeNodesShort(snapshot?.active_nodes ?? 0, snapshot?.desired_nodes ?? 0)}
          </span>
          <span className="hidden sm:inline">
            {t.app.connsShort(snapshot?.total_active_conns ?? 0)}
          </span>
          <span className="hidden md:inline">
            {t.app.uptime(formatUptime(snapshot?.uptime_sec ?? 0))}
          </span>
        </div>

        <button
          onClick={toggleDrawer}
          className="inline-flex items-center gap-1.5 rounded px-2 py-0.5 text-[11px] text-muted-foreground transition-colors hover:bg-accent hover:text-foreground cursor-pointer"
        >
          <Terminal className="h-3 w-3" />
          <span>{drawerOpen ? t.app.drawerCollapse : t.app.drawerExpand}</span>
          {drawerOpen ? <ChevronDown className="h-3 w-3" /> : <ChevronUp className="h-3 w-3" />}
        </button>
      </div>
    </div>
  )
}
