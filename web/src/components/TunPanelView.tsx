import { useEffect, useState } from 'react'
import {
  Copy,
  KeyRound,
  Loader2,
  Network,
  Power,
  PowerOff,
  Save,
  ShieldAlert,
} from 'lucide-react'
import { useI18n, usePhantomRelayStore } from '@/store/usePhantomRelayStore'
import { isTauriRuntime } from '@/lib/env'
import { Badge, Button, Card, Input, Label, Select, Switch } from '@/components/ui/primitives'
import { cn } from '@/lib/utils'
import type { RoutingMode, TUNConfig } from '@/types/api'

export function TunPanelView() {
  const {
    tunStatus,
    tunBusy,
    fetchTUNStatus,
    updateTUNConfig,
    startTUN,
    stopTUN,
    elevateSidecarForTUN,
    pushToast,
  } = usePhantomRelayStore()
  const { t } = useI18n()

  const [cfg, setCfg] = useState<TUNConfig | null>(tunStatus?.config ?? null)
  const [includeText, setIncludeText] = useState('')
  const [excludeText, setExcludeText] = useState('')

  useEffect(() => {
    fetchTUNStatus()
  }, [fetchTUNStatus])

  useEffect(() => {
    if (tunStatus?.config && !cfg) {
      setCfg(tunStatus.config)
      setIncludeText((tunStatus.config.include_cidrs || []).join('\n'))
      setExcludeText((tunStatus.config.exclude_cidrs || []).join('\n'))
    }
  }, [tunStatus, cfg])

  const inTauri = isTauriRuntime()

  const parseLines = (text: string) =>
    text
      .split(/[\n,\s]+/)
      .map((s) => s.trim())
      .filter(Boolean)

  const handleSave = async () => {
    if (!cfg) return
    await updateTUNConfig({
      ...cfg,
      include_cidrs: parseLines(includeText),
      exclude_cidrs: parseLines(excludeText),
    })
  }

  const running = tunStatus?.running ?? false
  const hasPriv = tunStatus?.has_privilege ?? false

  return (
    <div className="h-full overflow-y-auto">
      <div className="mx-auto flex w-full max-w-5xl flex-col gap-4 p-5">
        {/* Unified Hero Status Card */}
        <Card className="border-border/80 bg-card/85 p-4">
          <div className="flex flex-wrap items-center justify-between gap-3">
            <div className="flex items-start gap-3">
              <div
                className={cn(
                  'mt-0.5 flex h-9 w-9 shrink-0 items-center justify-center rounded-lg border',
                  running
                    ? 'border-emerald-500/30 bg-emerald-500/12 text-emerald-500'
                    : 'border-border bg-muted/60 text-muted-foreground',
                )}
              >
                <Network className="h-4 w-4" />
              </div>
              <div>
                <div className="flex flex-wrap items-center gap-2">
                  <h1 className="text-base font-semibold tracking-tight text-foreground">
                    {t.nav.tun.label}
                  </h1>
                  <Badge variant={running ? 'success' : 'outline'} className="font-mono text-[10px]">
                    {running ? t.tun.running(tunStatus?.interface_name || '') : t.tun.stopped}
                  </Badge>
                </div>
                <p className="mt-1 max-w-2xl text-xs text-muted-foreground">{t.tun.subtitle}</p>
              </div>
            </div>

            <div className="flex items-center gap-2">
              {running ? (
                <Button variant="destructive" onClick={stopTUN} disabled={tunBusy}>
                  {tunBusy ? (
                    <Loader2 className="h-3.5 w-3.5 animate-spin" />
                  ) : (
                    <PowerOff className="h-3.5 w-3.5" />
                  )}
                  {t.tun.stopBtn}
                </Button>
              ) : hasPriv ? (
                <Button onClick={startTUN} disabled={tunBusy}>
                  {tunBusy ? (
                    <Loader2 className="h-3.5 w-3.5 animate-spin" />
                  ) : (
                    <Power className="h-3.5 w-3.5" />
                  )}
                  {t.tun.startBtn}
                </Button>
              ) : inTauri ? (
                <Button onClick={elevateSidecarForTUN} disabled={tunBusy}>
                  {tunBusy ? (
                    <Loader2 className="h-3.5 w-3.5 animate-spin" />
                  ) : (
                    <KeyRound className="h-3.5 w-3.5" />
                  )}
                  {t.tun.elevateBtn}
                </Button>
              ) : (
                <Button
                  variant="outline"
                  onClick={() => {
                    navigator.clipboard.writeText('sudo ./bin/phantomrelay --tun')
                    pushToast(t.toast.tunCmdCopied, 'success')
                  }}
                >
                  <Copy className="h-3.5 w-3.5" />
                  {t.tun.copyCmdBtn}
                </Button>
              )}
            </div>
          </div>

          {/* Compact Inline Metrics Strip */}
          <div className="mt-4 grid grid-cols-2 gap-3 border-t border-border/60 pt-3.5 sm:grid-cols-4">
            <div>
              <div className="text-[10px] text-muted-foreground">{t.tun.cardSubnet}</div>
              <div className="mt-0.5 font-mono text-xs font-medium text-foreground">
                {tunStatus?.config.subnet || '172.31.250.1/30'}
              </div>
            </div>
            <div>
              <div className="text-[10px] text-muted-foreground">{t.tun.cardPhysIface}</div>
              <div className="mt-0.5 font-mono text-xs font-medium text-foreground">
                {tunStatus?.physical_interface || 'auto'}
              </div>
            </div>
            <div>
              <div className="text-[10px] text-muted-foreground">{t.tun.cardExcluded}</div>
              <div className="mt-0.5 font-mono text-xs font-medium text-foreground">
                {t.tun.cardExcludedCount((tunStatus?.auto_excluded_nodes?.length ?? 0) + 2)}
              </div>
            </div>
            <div>
              <div className="text-[10px] text-muted-foreground">{t.tun.cardActive}</div>
              <div className="mt-0.5 font-mono text-xs font-medium text-foreground">
                TCP {tunStatus?.tcp_conns ?? 0} · UDP {tunStatus?.udp_sessions ?? 0}
              </div>
            </div>
          </div>
        </Card>

        {/* Slim Privilege Hint */}
        {!hasPriv && !running && (
          <div className="flex items-start gap-2.5 rounded-lg border border-amber-500/30 bg-amber-500/8 px-3.5 py-2.5 text-xs">
            <ShieldAlert className="mt-0.5 h-4 w-4 shrink-0 text-amber-500" />
            <div className="text-muted-foreground">
              <span className="font-medium text-foreground">{t.tun.privTitle} — </span>
              {inTauri ? t.tun.privTauriDesc : t.tun.privBrowserDesc}
            </div>
          </div>
        )}

        {/* Configuration Form */}
        {cfg && (
          <div className="grid grid-cols-1 gap-4 lg:grid-cols-2">
            <Card className="border-border/80 bg-card/75 p-4 space-y-3.5">
              <div className="flex items-center justify-between gap-2">
                <span className="text-xs font-semibold text-foreground">{t.tun.includeTitle}</span>
                <Badge variant={cfg.global_mode ? 'warn' : 'success'} className="text-[10px]">
                  {cfg.global_mode ? t.tun.globalBadge : t.tun.preciseBadge}
                </Badge>
              </div>

              <textarea
                rows={5}
                value={includeText}
                onChange={(e) => setIncludeText(e.target.value)}
                disabled={cfg.global_mode}
                placeholder={t.tun.includePlaceholder}
                className="w-full rounded-md border border-input bg-background p-2.5 font-mono text-xs focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-ring disabled:opacity-50"
              />

              <div className="space-y-1.5">
                <Label>{t.tun.excludeLabel}</Label>
                <textarea
                  rows={3}
                  value={excludeText}
                  onChange={(e) => setExcludeText(e.target.value)}
                  className="w-full rounded-md border border-input bg-background p-2.5 font-mono text-xs focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-ring"
                />
              </div>
            </Card>

            <Card className="border-border/80 bg-card/75 p-4 space-y-3.5">
              <div className="text-xs font-semibold text-foreground">{t.tun.stackTitle}</div>

              <div className="grid grid-cols-2 gap-3">
                <div className="space-y-1.5">
                  <Label>{t.tun.routeModeLabel}</Label>
                  <Select
                    value={cfg.route_mode}
                    onChange={(e) => setCfg({ ...cfg, route_mode: e.target.value as RoutingMode })}
                  >
                    <option value="dst-ip-hash">{t.tun.routeOptHash}</option>
                    <option value="rr">{t.tun.routeOptRr}</option>
                    <option value="priority">{t.tun.routeOptPriority}</option>
                    <option value="latency">{t.tun.routeOptLatency}</option>
                  </Select>
                </div>

                <div className="space-y-1.5">
                  <Label>{t.tun.stackLabel}</Label>
                  <Select
                    value={cfg.stack}
                    onChange={(e) =>
                      setCfg({ ...cfg, stack: e.target.value as 'system' | 'mixed' | 'gvisor' })
                    }
                  >
                    <option value="system">{t.tun.stackSystem}</option>
                    <option value="mixed">{t.tun.stackMixed}</option>
                    <option value="gvisor">{t.tun.stackGvisor}</option>
                  </Select>
                </div>
              </div>

              <div className="grid grid-cols-2 gap-3">
                <div className="space-y-1.5">
                  <Label>{t.tun.subnetLabel}</Label>
                  <Input
                    value={cfg.subnet}
                    onChange={(e) => setCfg({ ...cfg, subnet: e.target.value })}
                    className="font-mono"
                  />
                </div>
                <div className="space-y-1.5">
                  <Label>MTU</Label>
                  <Input
                    type="number"
                    value={cfg.mtu}
                    onChange={(e) => setCfg({ ...cfg, mtu: Number(e.target.value) || 9000 })}
                    className="font-mono"
                  />
                </div>
              </div>

              <div className="divide-y divide-border/70 rounded-lg border border-border/80 bg-background/50">
                <div className="flex items-center justify-between gap-3 p-3">
                  <div>
                    <div className="text-xs font-medium">{t.tun.bindPhysTitle}</div>
                    <div className="mt-0.5 text-[11px] text-muted-foreground">
                      {t.tun.bindPhysDesc(tunStatus?.physical_interface || 'auto')}
                    </div>
                  </div>
                  <Switch
                    checked={cfg.bind_physical_iface}
                    onCheckedChange={(v) => setCfg({ ...cfg, bind_physical_iface: v })}
                  />
                </div>

                <div className="flex items-center justify-between gap-3 p-3">
                  <div>
                    <div className="text-xs font-medium">{t.tun.globalModeTitle}</div>
                    <div className="mt-0.5 text-[11px] text-muted-foreground">
                      {t.tun.globalModeDesc}
                    </div>
                  </div>
                  <Switch
                    checked={cfg.global_mode}
                    onCheckedChange={(v) => setCfg({ ...cfg, global_mode: v })}
                  />
                </div>
              </div>

              <div className="flex justify-end pt-1">
                <Button onClick={handleSave} disabled={tunBusy}>
                  <Save className="h-3.5 w-3.5" />
                  {t.tun.saveBtn}
                </Button>
              </div>
            </Card>
          </div>
        )}

        {tunStatus?.last_error && (
          <Card className="border-destructive/40 bg-destructive/10 p-3 font-mono text-xs text-destructive">
            {t.tun.lastError(tunStatus.last_error)}
          </Card>
        )}
      </div>
    </div>
  )
}
