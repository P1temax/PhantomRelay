import { useEffect, useState } from 'react'
import { motion } from 'motion/react'
import { Cloud, Code2, Copy, KeyRound, RefreshCw, Save, Shield, SlidersHorizontal, Sparkles, Terminal, Zap } from 'lucide-react'
import { getAuthMessages } from '@/lib/authI18n'
import {
  useI18n,
  usePhantomRelayStore,
  type SettingsSubTab,
} from '@/store/usePhantomRelayStore'
import { AccountsView } from '@/components/AccountsView'
import { TemplatesView } from '@/components/TemplatesView'
import { Badge, Button, Card, Input, Label, Select, Switch } from '@/components/ui/primitives'
import { cn } from '@/lib/utils'
import type { BudgetGuardAction, PoolConfig, ProtocolType, RotationMode, RoutingMode } from '@/types/api'

function splitHostPort(addr: string): { host: string; port: string } {
  const trimmed = (addr || '127.0.0.1:1080').trim()
  const idx = trimmed.lastIndexOf(':')
  if (idx === -1) return { host: '127.0.0.1', port: trimmed || '1080' }
  return {
    host: trimmed.slice(0, idx) || '127.0.0.1',
    port: trimmed.slice(idx + 1) || '1080',
  }
}

function generateClientStrongPassword(): string {
  const chars = 'ABCDEFGHJKLMNPQRSTUVWXYZ23456789'
  const buf = new Uint8Array(16)
  crypto.getRandomValues(buf)
  const parts: string[] = []
  for (let i = 0; i < 16; i += 4) {
    let seg = ''
    for (let j = 0; j < 4; j++) {
      seg += chars[buf[i + j] % chars.length]
    }
    parts.push(seg)
  }
  return parts.join('-')
}

function ConsolePasswordCard() {
  const { authStatus, updateConsolePassword, pushToast } = usePhantomRelayStore()
  const { resolvedLanguage } = useI18n()
  const am = getAuthMessages(resolvedLanguage)

  const [currentPassword, setCurrentPassword] = useState('')
  const [newPassword, setNewPassword] = useState('')
  const [confirmPassword, setConfirmPassword] = useState('')
  const [saving, setSaving] = useState(false)
  const [localError, setLocalError] = useState('')
  const [generatedRandom, setGeneratedRandom] = useState('')

  const mode = authStatus?.mode || 'ephemeral'
  const modeLabel =
    mode === 'fixed'
      ? am.modeFixed
      : mode === 'override'
        ? am.modeOverride
        : am.modeEphemeral

  const handleSetFixed = async () => {
    setLocalError('')
    setGeneratedRandom('')
    if (!currentPassword.trim()) {
      setLocalError(am.emptyCurrentErr)
      return
    }
    if (newPassword.trim().length < 6) {
      setLocalError(am.tooShortErr)
      return
    }
    if (newPassword !== confirmPassword) {
      setLocalError(am.mismatchErr)
      return
    }
    setSaving(true)
    const res = await updateConsolePassword({
      action: 'set-fixed',
      current_password: currentPassword,
      new_password: newPassword.trim(),
    })
    setSaving(false)
    if (res.ok) {
      setCurrentPassword('')
      setNewPassword('')
      setConfirmPassword('')
    } else if (res.error) {
      setLocalError(res.error)
    }
  }

  const handleSwitchRandom = async () => {
    setLocalError('')
    if (!currentPassword.trim()) {
      setLocalError(am.emptyCurrentErr)
      return
    }
    setSaving(true)
    const res = await updateConsolePassword({
      action: 'reset-random',
      current_password: currentPassword,
    })
    setSaving(false)
    if (res.ok) {
      setCurrentPassword('')
      setNewPassword('')
      setConfirmPassword('')
      if (res.new_password) {
        setGeneratedRandom(res.new_password)
      }
    } else if (res.error) {
      setLocalError(res.error)
    }
  }

  return (
    <Card className="border-border/80 bg-card/75 p-4 space-y-3.5 lg:col-span-2">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex items-center gap-2 text-xs font-semibold">
          <KeyRound className="h-3.5 w-3.5 text-amber-500" />
          {am.settingsTitle}
        </div>
        {(mode === 'fixed' || mode === 'override') && (
          <Badge variant="outline" className="font-mono text-[10px]">
            {modeLabel}
          </Badge>
        )}
      </div>

      <p className="text-[11px] text-muted-foreground">{am.settingsDesc}</p>

      {mode === 'override' ? (
        <div className="rounded-lg border border-border/80 bg-background/50 p-3 text-xs text-muted-foreground">
          {am.overrideLockedNote}
        </div>
      ) : (
        <div className="space-y-3">
          <div className="grid grid-cols-1 gap-3 sm:grid-cols-3">
            <div className="space-y-1">
              <Label>{am.currentPasswordLabel}</Label>
              <Input
                type="password"
                value={currentPassword}
                onChange={(e) => setCurrentPassword(e.target.value)}
                autoComplete="current-password"
                className="font-mono"
              />
            </div>
            <div className="space-y-1">
              <div className="flex items-center justify-between">
                <Label>{am.newPasswordLabel}</Label>
                <button
                  type="button"
                  onClick={() => {
                    const pw = generateClientStrongPassword()
                    setNewPassword(pw)
                    setConfirmPassword(pw)
                    navigator.clipboard.writeText(pw)
                    pushToast(am.passwordCopiedToast, 'success')
                  }}
                  className="inline-flex items-center gap-1 text-[10px] text-primary hover:underline cursor-pointer"
                >
                  <Sparkles className="h-3 w-3" />
                  {am.generateBtn}
                </button>
              </div>
              <Input
                type="text"
                value={newPassword}
                onChange={(e) => setNewPassword(e.target.value)}
                autoComplete="new-password"
                className="font-mono"
              />
            </div>
            <div className="space-y-1">
              <Label>{am.confirmPasswordLabel}</Label>
              <Input
                type="text"
                value={confirmPassword}
                onChange={(e) => setConfirmPassword(e.target.value)}
                autoComplete="new-password"
                className="font-mono"
              />
            </div>
          </div>

          {localError && (
            <div className="rounded-md border border-destructive/40 bg-destructive/10 px-3 py-2 text-xs text-destructive">
              {localError}
            </div>
          )}

          {generatedRandom && (
            <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-emerald-500/40 bg-emerald-500/10 px-3 py-2">
              <div className="min-w-0">
                <div className="text-[11px] text-muted-foreground">{am.newRandomBanner}</div>
                <div className="font-mono text-xs font-semibold text-foreground">{generatedRandom}</div>
              </div>
              <Button
                variant="outline"
                size="sm"
                onClick={() => {
                  navigator.clipboard.writeText(generatedRandom)
                  pushToast(am.passwordCopiedToast, 'success')
                }}
              >
                <Copy className="h-3.5 w-3.5" />
                {am.copyPasswordBtn}
              </Button>
            </div>
          )}

          <div className="flex flex-wrap items-center gap-2">
            <Button size="sm" disabled={saving} onClick={() => void handleSetFixed()}>
              <Save className="h-3.5 w-3.5" />
              {saving ? am.savingBtn : am.saveFixedBtn}
            </Button>
            {mode === 'fixed' && (
              <Button
                variant="outline"
                size="sm"
                disabled={saving}
                onClick={() => void handleSwitchRandom()}
              >
                <RefreshCw className="h-3.5 w-3.5" />
                {am.switchRandomBtn}
              </Button>
            )}
          </div>
        </div>
      )}

      <div className="rounded-lg border border-border/70 bg-background/50 p-3 space-y-1 text-[11px] text-muted-foreground">
        <div className="flex items-center gap-1.5 font-medium text-foreground">
          <Terminal className="h-3.5 w-3.5 text-muted-foreground" />
          <span>{am.recoveryTitle}</span>
        </div>
        <p>{am.recoveryDesc}</p>
        <div className="font-mono text-[10px] text-foreground/90 space-y-0.5 pt-0.5">
          <div>./bin/phantomrelay --set-ui-password &lt;NewPassword&gt;</div>
          <div>./bin/phantomrelay --reset-ui-password</div>
        </div>
      </div>
    </Card>
  )
}

function PolicySettingsPane() {
  const { snapshot, updateConfig, syncSecurityGroups, syncingSG, pushToast } = usePhantomRelayStore()
  const { t } = useI18n()
  const [cfg, setCfg] = useState<PoolConfig | null>(snapshot?.pool_config ?? null)
  const [extraCidrsText, setExtraCidrsText] = useState(() =>
    (snapshot?.pool_config?.extra_allowed_cidrs ?? []).join(', '),
  )
  const [gwHost, setGwHost] = useState(() =>
    splitHostPort(snapshot?.gateway_listen_addr || snapshot?.pool_config?.gateway_listen_addr || '127.0.0.1:1080').host,
  )
  const [gwPort, setGwPort] = useState(() =>
    splitHostPort(snapshot?.gateway_listen_addr || snapshot?.pool_config?.gateway_listen_addr || '127.0.0.1:1080').port,
  )

  useEffect(() => {
    if (snapshot?.pool_config && !cfg) {
      setCfg(snapshot.pool_config)
      setExtraCidrsText((snapshot.pool_config.extra_allowed_cidrs ?? []).join(', '))
      const parsed = splitHostPort(snapshot.gateway_listen_addr || snapshot.pool_config.gateway_listen_addr)
      setGwHost(parsed.host)
      setGwPort(parsed.port)
    }
  }, [snapshot?.pool_config, snapshot?.gateway_listen_addr, cfg])

  const handleSave = () => {
    if (!cfg) return
    const cleanHost = gwHost.trim() || '127.0.0.1'
    const cleanPort = gwPort.trim() || '1080'
    const parsedExtras = extraCidrsText
      .split(',')
      .map((s) => s.trim())
      .filter(Boolean)
    const nextCfg: PoolConfig = {
      ...cfg,
      gateway_listen_addr: `${cleanHost}:${cleanPort}`,
      extra_allowed_cidrs: parsedExtras,
    }
    setCfg(nextCfg)
    void updateConfig(nextCfg)
  }

  if (!cfg) {
    return <div className="py-8 text-xs text-muted-foreground">{t.settings.loading}</div>
  }

  return (
    <div className="space-y-4">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <p className="max-w-2xl text-xs text-muted-foreground">{t.settings.subtitle}</p>
        <Button onClick={handleSave}>
          <Save className="h-3.5 w-3.5" />
          {t.settings.saveBtn}
        </Button>
      </div>

      <div className="grid grid-cols-1 gap-4 lg:grid-cols-2">
        {/* Protocol & Multiplex */}
        <Card className="border-border/80 bg-card/75 p-4 space-y-3.5">
          <div className="flex items-center gap-2 text-xs font-semibold">
            <Zap className="h-3.5 w-3.5 text-primary" />
            {t.settings.tunnelTitle}
          </div>

          <div className="grid grid-cols-2 gap-3">
            <div className="space-y-1.5">
              <Label>{t.settings.protocolLabel}</Label>
              <Select
                value={cfg.protocol}
                onChange={(e) => setCfg({ ...cfg, protocol: e.target.value as ProtocolType })}
              >
                <option value="shadowsocks-2022">{t.settings.protoSs}</option>
                <option value="vless-tls">{t.settings.protoVless}</option>
                <option value="trojan-tls">{t.settings.protoTrojan}</option>
                <option value="hysteria2">{t.settings.protoHy2}</option>
              </Select>
            </div>
            <div className="space-y-1.5">
              <Label>{t.settings.routingLabel}</Label>
              <Select
                value={cfg.default_routing_mode}
                onChange={(e) =>
                  setCfg({ ...cfg, default_routing_mode: e.target.value as RoutingMode })
                }
              >
                <option value="rr">{t.settings.routeRr}</option>
                <option value="dst-ip-hash">{t.settings.routeHash}</option>
                <option value="priority">{t.settings.routePriority}</option>
                <option value="lowest-latency">{t.settings.routeLatency}</option>
                <option value="sticky">{t.settings.routeSticky}</option>
              </Select>
            </div>
          </div>

          <div className="divide-y divide-border/70 rounded-lg border border-border/80 bg-background/50">
            <div className="flex items-center justify-between gap-3 p-3">
              <div>
                <div className="text-xs font-medium">{t.settings.muxTitle}</div>
                <div className="mt-0.5 text-[11px] text-muted-foreground">{t.settings.muxDesc}</div>
              </div>
              <Switch
                checked={cfg.multiplex_enabled}
                onCheckedChange={(v) => setCfg({ ...cfg, multiplex_enabled: v })}
              />
            </div>

            <div className="flex items-center justify-between gap-3 p-3">
              <div>
                <div className="text-xs font-medium">{t.settings.uotTitle}</div>
                <div className="mt-0.5 text-[11px] text-muted-foreground">{t.settings.uotDesc}</div>
              </div>
              <Switch
                checked={cfg.uot_enabled}
                onCheckedChange={(v) => setCfg({ ...cfg, uot_enabled: v })}
              />
            </div>
          </div>

          <div className="grid grid-cols-2 gap-3">
            <div className="space-y-1.5">
              <Label>{t.settings.dialTimeout}</Label>
              <Input
                type="number"
                value={cfg.dial_timeout_sec}
                onChange={(e) => setCfg({ ...cfg, dial_timeout_sec: Number(e.target.value) })}
                className="font-mono"
              />
            </div>
            <div className="space-y-1.5">
              <Label>{t.settings.udpTimeout}</Label>
              <Input
                type="number"
                value={cfg.udp_timeout_sec}
                onChange={(e) => setCfg({ ...cfg, udp_timeout_sec: Number(e.target.value) })}
                className="font-mono"
              />
            </div>
          </div>
        </Card>

        {/* Rate Limit & Security */}
        <Card className="border-border/80 bg-card/75 p-4 space-y-3.5">
          <div className="flex items-center gap-2 text-xs font-semibold">
            <SlidersHorizontal className="h-3.5 w-3.5 text-amber-500" />
            {t.settings.rateTitle}
          </div>

          <div className="grid grid-cols-3 gap-2.5">
            <div className="space-y-1.5">
              <Label>{t.settings.maxConn}</Label>
              <Input
                type="number"
                value={cfg.max_active_conn_per_node}
                onChange={(e) =>
                  setCfg({ ...cfg, max_active_conn_per_node: Number(e.target.value) })
                }
                className="font-mono"
              />
            </div>
            <div className="space-y-1.5">
              <Label>{t.settings.maxDial}</Label>
              <Input
                type="number"
                value={cfg.max_dial_per_sec_per_node}
                onChange={(e) =>
                  setCfg({ ...cfg, max_dial_per_sec_per_node: Number(e.target.value) })
                }
                className="font-mono"
              />
            </div>
            <div className="space-y-1.5">
              <Label>{t.settings.maxUdpPps}</Label>
              <Input
                type="number"
                value={cfg.max_udp_pps_per_node}
                onChange={(e) => setCfg({ ...cfg, max_udp_pps_per_node: Number(e.target.value) })}
                className="font-mono"
              />
            </div>
          </div>

          <div className="grid grid-cols-2 gap-3">
            <div className="space-y-1.5">
              <Label>{t.settings.ttlLabel}</Label>
              <Input
                type="number"
                value={cfg.default_ttl_minutes}
                onChange={(e) => setCfg({ ...cfg, default_ttl_minutes: Number(e.target.value) })}
                className="font-mono"
              />
            </div>
            <div className="space-y-1.5">
              <Label>{t.settings.leaseLabel}</Label>
              <Input
                type="number"
                value={cfg.lease_renew_minutes}
                onChange={(e) => setCfg({ ...cfg, lease_renew_minutes: Number(e.target.value) })}
                className="font-mono"
              />
            </div>
          </div>

          <div className="divide-y divide-border/70 rounded-lg border border-border/80 bg-background/50">
            <div className="flex items-center justify-between gap-3 p-3">
              <div>
                <div className="text-xs font-medium">{t.settings.swapEipTitle}</div>
                <div className="mt-0.5 text-[11px] text-muted-foreground">
                  {t.settings.swapEipDesc}
                </div>
              </div>
              <Switch
                checked={cfg.swap_eip_first}
                onCheckedChange={(v) => setCfg({ ...cfg, swap_eip_first: v })}
              />
            </div>

            <div className="flex items-center justify-between gap-3 p-3">
              <div>
                <div className="text-xs font-medium">{t.settings.syncIpTitle}</div>
                <div className="mt-0.5 text-[11px] text-muted-foreground">
                  {t.settings.syncIpDesc}
                </div>
              </div>
              <Switch
                checked={cfg.auto_sync_public_ip}
                onCheckedChange={(v) => setCfg({ ...cfg, auto_sync_public_ip: v })}
              />
            </div>
          </div>
        </Card>

        {/* Multi-Egress Dual-Stack Security Group & Budget Guard */}
        <Card className="border-border/80 bg-card/75 p-4 space-y-3.5 lg:col-span-2">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div className="flex items-center gap-2 text-xs font-semibold">
              <Shield className="h-3.5 w-3.5 text-primary" />
              {t.settings.sgDualStackTitle}
            </div>
            <Button
              variant="outline"
              size="sm"
              disabled={syncingSG}
              onClick={() => void syncSecurityGroups()}
            >
              <RefreshCw className={cn('h-3.5 w-3.5', syncingSG && 'animate-spin')} />
              {syncingSG ? t.settings.syncingNowBtn : t.settings.syncNowBtn}
            </Button>
          </div>

          <div className="grid grid-cols-1 gap-2.5 sm:grid-cols-3">
            <div className="rounded-lg border border-border/70 bg-background/50 px-3 py-2">
              <div className="text-[11px] text-muted-foreground">{t.settings.egressDirectV4}</div>
              <div className="mt-0.5 truncate font-mono text-xs font-medium text-foreground">
                {snapshot?.local_public_ip && snapshot.local_public_ip !== '127.0.0.1'
                  ? snapshot.local_public_ip
                  : t.settings.egressNone}
              </div>
            </div>
            <div className="rounded-lg border border-border/70 bg-background/50 px-3 py-2">
              <div className="text-[11px] text-muted-foreground">{t.settings.egressOverseasV4}</div>
              <div className="mt-0.5 truncate font-mono text-xs font-medium text-foreground">
                {snapshot?.local_overseas_ip || t.settings.egressNone}
              </div>
            </div>
            <div className="rounded-lg border border-border/70 bg-background/50 px-3 py-2">
              <div className="text-[11px] text-muted-foreground">{t.settings.egressDirectV6}</div>
              <div className="mt-0.5 truncate font-mono text-xs font-medium text-foreground">
                {snapshot?.local_public_ipv6 || t.settings.egressNone}
              </div>
            </div>
          </div>

          <div className="flex items-center justify-between gap-3 rounded-lg border border-border/80 bg-background/50 p-3">
            <div>
              <div className="text-xs font-medium">{t.settings.syncIpv6Title}</div>
              <div className="mt-0.5 text-[11px] text-muted-foreground">
                {t.settings.syncIpv6Desc}
              </div>
            </div>
            <Switch
              checked={Boolean(cfg.sync_ipv6_ingress)}
              onCheckedChange={(v) => setCfg({ ...cfg, sync_ipv6_ingress: v })}
            />
          </div>

          <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
            <div className="space-y-1.5">
              <Label>{t.settings.extraCidrsLabel}</Label>
              <Input
                value={extraCidrsText}
                onChange={(e) => setExtraCidrsText(e.target.value)}
                placeholder={t.settings.extraCidrsPlaceholder}
                className="font-mono"
              />
            </div>
            <div className="space-y-1.5">
              <Label>{t.settings.budgetGuardLabel}</Label>
              <Select
                value={cfg.budget_guard_action || 'warn'}
                onChange={(e) =>
                  setCfg({ ...cfg, budget_guard_action: e.target.value as BudgetGuardAction })
                }
              >
                <option value="warn">{t.settings.budgetGuardWarn}</option>
                <option value="block-scale">{t.settings.budgetGuardBlock}</option>
                <option value="auto-destroy">{t.settings.budgetGuardDestroy}</option>
              </Select>
            </div>
          </div>
        </Card>

        {/* Adaptive Hybrid Scheduled Rotation */}
        <Card className="border-border/80 bg-card/75 p-4 space-y-3.5 lg:col-span-2">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div className="flex items-center gap-2 text-xs font-semibold">
              <RefreshCw className="h-3.5 w-3.5 text-sky-500" />
              {t.settings.rotationTitle}
            </div>
            <span className="font-mono text-[11px] text-muted-foreground">
              {t.settings.rotationHint}
            </span>
          </div>

          <div className="flex items-center justify-between gap-3 rounded-lg border border-border/80 bg-background/50 p-3">
            <div>
              <div className="text-xs font-medium">{t.settings.rotationEnableTitle}</div>
              <div className="mt-0.5 text-[11px] text-muted-foreground">
                {t.settings.rotationEnableDesc}
              </div>
            </div>
            <Switch
              checked={Boolean(cfg.rotation_enabled)}
              onCheckedChange={(v) => setCfg({ ...cfg, rotation_enabled: v })}
            />
          </div>

          <div className="grid grid-cols-1 gap-3 sm:grid-cols-3">
            <div className="space-y-1.5">
              <Label>{t.settings.rotationModeLabel}</Label>
              <Select
                value={cfg.rotation_mode || 'auto'}
                onChange={(e) =>
                  setCfg({ ...cfg, rotation_mode: e.target.value as RotationMode })
                }
              >
                <option value="auto">{t.settings.rotationModeAuto}</option>
                <option value="swap-eip">{t.settings.rotationModeSwapEip}</option>
                <option value="recreate-vm">{t.settings.rotationModeRecreate}</option>
              </Select>
            </div>
            <div className="space-y-1.5">
              <Label>{t.settings.rotationIntervalLabel}</Label>
              <Input
                type="number"
                min={5}
                max={10080}
                value={cfg.rotation_interval_minutes || 60}
                onChange={(e) =>
                  setCfg({ ...cfg, rotation_interval_minutes: Number(e.target.value) })
                }
                className="font-mono"
              />
            </div>
            <div className="space-y-1.5">
              <Label>{t.settings.rotationDrainLabel}</Label>
              <Input
                type="number"
                min={5}
                max={600}
                value={cfg.rotation_drain_timeout_sec || 30}
                onChange={(e) =>
                  setCfg({ ...cfg, rotation_drain_timeout_sec: Number(e.target.value) })
                }
                className="font-mono"
              />
            </div>
          </div>
        </Card>

        {/* Gateway Listen, Auth & Mirror */}
        <Card className="border-border/80 bg-card/75 p-4 space-y-3.5 lg:col-span-2">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div className="flex items-center gap-2 text-xs font-semibold">
              <Shield className="h-3.5 w-3.5 text-emerald-500" />
              {t.settings.authTitle}
            </div>
            <span className="font-mono text-[11px] text-muted-foreground">
              {t.settings.gatewayPortHint}
            </span>
          </div>

          <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
            <div className="space-y-1">
              <Label>{t.settings.gatewayHostLabel}</Label>
              <Select
                value={gwHost === '0.0.0.0' ? '0.0.0.0' : gwHost === '127.0.0.1' ? '127.0.0.1' : gwHost}
                onChange={(e) => setGwHost(e.target.value)}
                className="font-mono"
              >
                <option value="127.0.0.1">{t.settings.gatewayHostLocal}</option>
                <option value="0.0.0.0">{t.settings.gatewayHostLan}</option>
                {gwHost !== '127.0.0.1' && gwHost !== '0.0.0.0' && (
                  <option value={gwHost}>{gwHost}</option>
                )}
              </Select>
            </div>
            <div className="space-y-1">
              <Label>{t.settings.gatewayPortLabel}</Label>
              <Input
                type="number"
                min={1}
                max={65535}
                value={gwPort}
                onChange={(e) => setGwPort(e.target.value)}
                placeholder="1080"
                className="font-mono"
              />
            </div>
          </div>

          {gwHost === '0.0.0.0' && (() => {
            const port = gwPort.trim() || '1080'
            const dockerUrl = cfg.gateway_auth_enabled
              ? `http://rr:${cfg.gateway_token}@host.docker.internal:${port}`
              : `http://host.docker.internal:${port}`
            return (
              <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-sky-500/30 bg-sky-500/5 px-3 py-2">
                <div className="min-w-0">
                  <div className="text-[11px] text-muted-foreground">{t.settings.dockerProxyHint}</div>
                  <div className="truncate font-mono text-xs text-foreground">{dockerUrl}</div>
                </div>
                <Button
                  variant="outline"
                  size="sm"
                  onClick={() => {
                    navigator.clipboard.writeText(dockerUrl)
                    pushToast(t.settings.dockerProxyCopied, 'success')
                  }}
                >
                  <Copy className="h-3.5 w-3.5" />
                </Button>
              </div>
            )
          })()}

          <div className="grid grid-cols-1 gap-3 sm:grid-cols-3">
            <div className="flex items-center justify-between rounded-lg border border-border/80 bg-background/50 p-2.5">
              <span className="text-xs font-medium">{t.settings.authEnable}</span>
              <Switch
                checked={cfg.gateway_auth_enabled}
                onCheckedChange={(v) => setCfg({ ...cfg, gateway_auth_enabled: v })}
              />
            </div>
            <div className="space-y-1">
              <Label>{t.settings.tokenLabel}</Label>
              <Input
                value={cfg.gateway_token}
                onChange={(e) => setCfg({ ...cfg, gateway_token: e.target.value })}
                className="font-mono"
              />
            </div>
            <div className="space-y-1">
              <Label>{t.settings.mirrorLabel}</Label>
              <Input
                value={cfg.singbox_mirror_url}
                onChange={(e) => setCfg({ ...cfg, singbox_mirror_url: e.target.value })}
                className="font-mono"
              />
            </div>
          </div>
        </Card>

        <ConsolePasswordCard />
      </div>
    </div>
  )
}

export function PolicySettingsView() {
  const { t } = useI18n()
  return (
    <div className="h-full overflow-y-auto">
      <div className="mx-auto flex w-full max-w-5xl flex-col gap-4 p-5">
        <div className="flex items-center gap-2.5 border-b border-border/70 pb-3.5">
          <SlidersHorizontal className="h-4 w-4 text-primary" />
          <h1 className="text-base font-semibold tracking-tight text-foreground">
            {t.nav.policy.label}
          </h1>
        </div>
        <PolicySettingsPane />
      </div>
    </div>
  )
}

export function AccountsPageView() {
  const { t } = useI18n()
  return (
    <div className="h-full overflow-y-auto">
      <div className="mx-auto flex w-full max-w-5xl flex-col gap-4 p-5">
        <div className="flex items-center gap-2.5 border-b border-border/70 pb-3.5">
          <Cloud className="h-4 w-4 text-primary" />
          <h1 className="text-base font-semibold tracking-tight text-foreground">
            {t.nav.accounts.label}
          </h1>
        </div>
        <AccountsView />
      </div>
    </div>
  )
}

export function TemplatesPageView() {
  const { t } = useI18n()
  return (
    <div className="h-full overflow-y-auto">
      <div className="mx-auto flex w-full max-w-5xl flex-col gap-4 p-5">
        <div className="flex items-center gap-2.5 border-b border-border/70 pb-3.5">
          <Code2 className="h-4 w-4 text-primary" />
          <h1 className="text-base font-semibold tracking-tight text-foreground">
            {t.nav.templates.label}
          </h1>
        </div>
        <TemplatesView />
      </div>
    </div>
  )
}

export function SettingsView() {
  const { settingsTab, setSettingsTab } = usePhantomRelayStore()
  const { t } = useI18n()

  const tabs: {
    id: SettingsSubTab
    label: string
    icon: React.ComponentType<{ className?: string }>
  }[] = [
    { id: 'accounts', label: t.nav.settingsTabAccounts, icon: Cloud },
    { id: 'policy', label: t.nav.settingsTabPolicy, icon: SlidersHorizontal },
    { id: 'templates', label: t.nav.settingsTabTemplates, icon: Code2 },
  ]

  return (
    <div className="h-full overflow-y-auto">
      <div className="mx-auto flex w-full max-w-5xl flex-col gap-4 p-5">
        {/* Clean Settings Header + Segmented Tabs */}
        <div className="flex flex-wrap items-center justify-between gap-3 border-b border-border/70 pb-3.5">
          <h1 className="text-base font-semibold tracking-tight text-foreground">
            {t.nav.settings.label}
          </h1>

          <div className="inline-flex items-center gap-1 rounded-lg border border-border/80 bg-muted/50 p-1">
            {tabs.map((tab) => {
              const Icon = tab.icon
              const active = settingsTab === tab.id
              return (
                <button
                  key={tab.id}
                  onClick={() => setSettingsTab(tab.id)}
                  className={cn(
                    'relative flex items-center gap-1.5 rounded-md px-3 py-1.5 text-xs font-medium transition-colors cursor-pointer',
                    active ? 'text-foreground' : 'text-muted-foreground hover:text-foreground',
                  )}
                >
                  {active && (
                    <motion.div
                      layoutId="nova-settings-tab"
                      transition={{ type: 'spring', stiffness: 480, damping: 36 }}
                      className="absolute inset-0 rounded-md border border-border/70 bg-background shadow-xs"
                    />
                  )}
                  <Icon className={cn('relative z-10 h-3.5 w-3.5', active && 'text-primary')} />
                  <span className="relative z-10">{tab.label}</span>
                </button>
              )
            })}
          </div>
        </div>

        {/* Sub-tab Body */}
        {settingsTab === 'accounts' && <AccountsView />}
        {settingsTab === 'policy' && <PolicySettingsPane />}
        {settingsTab === 'templates' && <TemplatesView />}
      </div>
    </div>
  )
}
