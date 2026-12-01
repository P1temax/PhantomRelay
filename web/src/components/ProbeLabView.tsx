import { useState } from 'react'
import { motion } from 'motion/react'
import {
  CheckCircle2,
  Crosshair,
  Globe,
  Loader2,
  Play,
  Radio,
  Shield,
  XCircle,
} from 'lucide-react'
import { useI18n, usePhantomRelayStore } from '@/store/usePhantomRelayStore'
import { Badge, Button, Card, Input, Label, Select } from '@/components/ui/primitives'
import { cn } from '@/lib/utils'

export function ProbeLabView() {
  const { probeLoading, probeResult, runProbe, snapshot } = usePhantomRelayStore()
  const { t } = useI18n()
  const [mode, setMode] = useState<'tcp-scan' | 'udp-probe' | 'http-get'>('tcp-scan')
  const [target, setTarget] = useState('127.0.0.1')
  const [portsText, setPortsText] = useState('8080, 1080, 80, 443, 22')
  const [routeUser, setRouteUser] = useState('hash')
  const [timeoutMs, setTimeoutMs] = useState(2500)

  const handleModeChange = (next: 'tcp-scan' | 'udp-probe' | 'http-get') => {
    setMode(next)
    if (next === 'tcp-scan') {
      setTarget('127.0.0.1')
      setPortsText('8080, 1080, 80, 443, 22')
      setRouteUser('hash')
    } else if (next === 'udp-probe') {
      setTarget('223.5.5.5')
      setPortsText('53')
      setRouteUser('hash')
    } else {
      setTarget('http://127.0.0.1:8080/api/v1/config')
      setRouteUser('rr')
    }
  }

  const handleRun = () => {
    const ports = portsText
      .split(/[,\s]+/)
      .map((s) => parseInt(s.trim(), 10))
      .filter((n) => !Number.isNaN(n) && n > 0 && n <= 65535)
    runProbe({
      mode,
      target: target.trim(),
      ports,
      route_user: routeUser,
      timeout_ms: timeoutMs,
    })
  }

  const modes = [
    { id: 'tcp-scan' as const, label: t.lab.modeTcpTitle, desc: t.lab.modeTcpDesc, icon: Crosshair },
    { id: 'udp-probe' as const, label: t.lab.modeUdpTitle, desc: t.lab.modeUdpDesc, icon: Radio },
    { id: 'http-get' as const, label: t.lab.modeHttpTitle, desc: t.lab.modeHttpDesc, icon: Globe },
  ]
  const activeMode = modes.find((m) => m.id === mode) ?? modes[0]

  return (
    <div className="h-full overflow-y-auto">
      <div className="mx-auto flex w-full max-w-5xl flex-col gap-4 p-5">
        {/* Clean Header + Segmented Mode Control */}
        <div className="flex flex-wrap items-center justify-between gap-3">
          <div>
            <div className="flex items-center gap-2">
              <h1 className="text-base font-semibold tracking-tight text-foreground">
                {t.nav.lab.label}
              </h1>
              <Badge variant="outline" className="font-mono text-[10px]">
                {t.lab.activeNodes(snapshot?.active_nodes ?? 0)}
              </Badge>
            </div>
            <p className="mt-0.5 text-xs text-muted-foreground">{activeMode.desc}</p>
          </div>

          <div className="inline-flex items-center gap-1 rounded-lg border border-border/80 bg-muted/50 p-1">
            {modes.map((item) => {
              const Icon = item.icon
              const selected = mode === item.id
              return (
                <button
                  key={item.id}
                  onClick={() => handleModeChange(item.id)}
                  className={cn(
                    'relative flex items-center gap-1.5 rounded-md px-3 py-1.5 text-xs font-medium transition-colors cursor-pointer',
                    selected ? 'text-foreground' : 'text-muted-foreground hover:text-foreground',
                  )}
                >
                  {selected && (
                    <motion.div
                      layoutId="nova-probe-mode"
                      transition={{ type: 'spring', stiffness: 480, damping: 36 }}
                      className="absolute inset-0 rounded-md border border-border/70 bg-background shadow-xs"
                    />
                  )}
                  <Icon className={cn('relative z-10 h-3.5 w-3.5', selected && 'text-primary')} />
                  <span className="relative z-10">{item.label}</span>
                </button>
              )
            })}
          </div>
        </div>

        {/* Clean Probe Form */}
        <Card className="border-border/80 bg-card/75 p-4 space-y-4">
          <div className="grid grid-cols-1 gap-3 md:grid-cols-2 xl:grid-cols-4">
            <div className="xl:col-span-2 space-y-1.5">
              <Label>{mode === 'http-get' ? t.lab.targetUrl : t.lab.targetHost}</Label>
              <Input
                value={target}
                onChange={(e) => setTarget(e.target.value)}
                placeholder={
                  mode === 'http-get' ? 'http://127.0.0.1:8080/api/v1/config' : '127.0.0.1'
                }
                className="font-mono"
              />
            </div>

            {mode !== 'http-get' && (
              <div className="space-y-1.5">
                <Label>{mode === 'udp-probe' ? t.lab.udpPort : t.lab.portList}</Label>
                <Input
                  value={portsText}
                  onChange={(e) => setPortsText(e.target.value)}
                  placeholder="80, 443, 8080"
                  className="font-mono"
                />
              </div>
            )}

            <div className="space-y-1.5">
              <Label className="block truncate">{t.lab.routeUser}</Label>
              <Select
                value={routeUser}
                onChange={(e) => setRouteUser(e.target.value)}
                className="truncate"
              >
                <option value="hash">{t.lab.routeOptHash}</option>
                <option value="rr">{t.lab.routeOptRr}</option>
                <option value="priority">{t.lab.routeOptPriority}</option>
                <option value="latency">{t.lab.routeOptLatency}</option>
                <option value="sticky-lab">{t.lab.routeOptSticky}</option>
              </Select>
            </div>
          </div>

          <div className="flex flex-wrap items-center justify-between gap-2 border-t border-border/60 pt-3">
            <div className="flex items-center gap-2 text-[11px] text-muted-foreground">
              <Shield className="h-3.5 w-3.5 text-emerald-500" />
              <span>{t.lab.timeoutLabel}</span>
              <Input
                type="number"
                value={timeoutMs}
                onChange={(e) => setTimeoutMs(Number(e.target.value) || 2500)}
                className="h-7 w-20 font-mono"
              />
              <span>ms</span>
            </div>

            <Button onClick={handleRun} disabled={probeLoading || !target.trim()}>
              {probeLoading ? (
                <Loader2 className="h-3.5 w-3.5 animate-spin" />
              ) : (
                <Play className="h-3.5 w-3.5" />
              )}
              {probeLoading ? t.lab.runningBtn : t.lab.runBtn}
            </Button>
          </div>
        </Card>

        {/* Results */}
        {probeResult && (
          <motion.div
            initial={{ opacity: 0, y: 6 }}
            animate={{ opacity: 1, y: 0 }}
            className="space-y-2"
          >
            <div className="flex items-center justify-between">
              <span className="text-xs font-semibold">{t.lab.resultTitle}</span>
              <span className="font-mono text-[11px] text-muted-foreground">
                {t.lab.resultMeta(probeResult.route_user, probeResult.total_ms)}
              </span>
            </div>
            <Card className="overflow-hidden border-border/80 bg-card/75">
              <div className="divide-y divide-border/60 font-mono text-[11px]">
                {probeResult.items.map((item, idx) => (
                  <div key={idx} className="flex flex-wrap items-center gap-3 px-4 py-2.5">
                    {item.open ? (
                      <CheckCircle2 className="h-4 w-4 shrink-0 text-emerald-500" />
                    ) : (
                      <XCircle className="h-4 w-4 shrink-0 text-muted-foreground" />
                    )}
                    <span className="font-semibold text-foreground">
                      {item.target}
                      {item.port ? `:${item.port}` : ''}
                    </span>
                    <Badge variant={item.open ? 'success' : 'outline'}>{item.protocol}</Badge>
                    <span className="text-muted-foreground">{item.latency_ms}ms</span>
                    {item.exit_node && (
                      <Badge variant="info">
                        {t.lab.exitLabel(item.exit_node, item.exit_ip || '--')}
                      </Badge>
                    )}
                    <span className="ml-auto text-muted-foreground">{item.detail}</span>
                  </div>
                ))}
              </div>
            </Card>
          </motion.div>
        )}
      </div>
    </div>
  )
}
