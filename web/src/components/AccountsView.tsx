import { useMemo, useState } from 'react'
import {
  AlertTriangle,
  Check,
  CheckCircle2,
  Cloud,
  Edit3,
  KeyRound,
  Loader2,
  Plus,
  RefreshCw,
  ShieldCheck,
  Trash2,
  Wallet,
  XCircle,
} from 'lucide-react'
import { useI18n, usePhantomRelayStore } from '@/store/usePhantomRelayStore'
import {
  Badge,
  Button,
  Card,
  Dialog,
  DialogContent,
  Input,
  Label,
  Select,
  Switch,
} from '@/components/ui/primitives'
import { cn } from '@/lib/utils'
import type { CloudAccount, ProviderType, RegionInfo, SpotCheckResult } from '@/types/api'

const PROVIDER_DEFAULTS: Record<
  ProviderType,
  { regions: string[]; instance_type: string; image_id: string }
> = {
  tencent: {
    regions: ['ap-shanghai', 'ap-guangzhou'],
    instance_type: '',
    image_id: '',
  },
  aliyun: {
    regions: ['cn-hangzhou', 'cn-shanghai'],
    instance_type: 'ecs.e-c1m1.large',
    image_id: 'ubuntu_22_04_x64_20G_alibase_20240220.vhd',
  },
  aws: {
    regions: ['ap-northeast-1', 'ap-southeast-1'],
    instance_type: 't3.micro',
    image_id: '',
  },
  'local-sim': {
    regions: ['local'],
    instance_type: 'sim',
    image_id: 'sim',
  },
}

const EMPTY_FORM: Partial<CloudAccount> = {
  name: '',
  provider: 'tencent',
  access_key_id: '',
  access_key_secret: '',
  regions: PROVIDER_DEFAULTS.tencent.regions,
  enabled: true,
  weight: 50,
  max_instances: 10,
  spot_enabled: true,
  bandwidth_limit_mbps: 10,
  instance_type: '',
  image_id: '',
  security_group_id: '',
  vswitch_id: '',
  hourly_cost_cny: 0.08,
}

const PROVIDER_COLORS: Record<ProviderType, 'info' | 'success' | 'warn' | 'secondary'> = {
  'local-sim': 'success',
  aliyun: 'warn',
  tencent: 'info',
  aws: 'warn',
}

export function AccountsView() {
  const {
    accounts,
    accountChecks,
    checkingAccountId,
    saveAccount,
    deleteAccount,
    checkAccount,
    fetchAccountRegions,
    checkAccountSpot,
  } = usePhantomRelayStore()
  const { t } = useI18n()
  const [dialogOpen, setDialogOpen] = useState(false)
  const [form, setForm] = useState<Partial<CloudAccount>>(EMPTY_FORM)
  const [regionsText, setRegionsText] = useState(PROVIDER_DEFAULTS.tencent.regions.join(', '))
  const [fetchedRegions, setFetchedRegions] = useState<RegionInfo[]>([])
  const [fetchingRegions, setFetchingRegions] = useState(false)
  const [spotCheck, setSpotCheck] = useState<SpotCheckResult | null>(null)
  const [checkingSpot, setCheckingSpot] = useState(false)

  const selectedRegionSet = useMemo(() => {
    return new Set(
      regionsText
        .split(/[,\s]+/)
        .map((s) => s.trim())
        .filter(Boolean),
    )
  }, [regionsText])

  const openNew = () => {
    setForm(EMPTY_FORM)
    setRegionsText(PROVIDER_DEFAULTS.tencent.regions.join(', '))
    setFetchedRegions([])
    setSpotCheck(null)
    setDialogOpen(true)
  }

  const openEdit = (acc: CloudAccount) => {
    const nextForm = { ...acc, access_key_secret: '' }
    const nextRegions = (acc.regions || []).join(', ')
    const cachedSpot = accountChecks[acc.id]?.spot_check ?? null
    setForm(nextForm)
    setRegionsText(nextRegions)
    setFetchedRegions([])
    setSpotCheck(acc.spot_enabled ? cachedSpot : null)
    setDialogOpen(true)
    if (acc.spot_enabled && !cachedSpot) {
      void runSpotCheck(nextForm, nextRegions)
    }
  }

  const handleProviderChange = (next: ProviderType) => {
    const def = PROVIDER_DEFAULTS[next]
    setForm((prev) => ({
      ...prev,
      provider: next,
      instance_type: prev.id ? prev.instance_type : def.instance_type,
      image_id: prev.id ? prev.image_id : def.image_id,
    }))
    setFetchedRegions([])
    setSpotCheck(null)
    if (!form.id) {
      setRegionsText(def.regions.join(', '))
    }
  }

  const handleFetchRegions = async () => {
    setFetchingRegions(true)
    const list = await fetchAccountRegions({
      id: form.id,
      provider: (form.provider || 'tencent') as ProviderType,
      access_key_id: form.access_key_id,
      access_key_secret: form.access_key_secret,
    })
    setFetchingRegions(false)
    if (list.length > 0) {
      setFetchedRegions(list)
    }
  }

  const runSpotCheck = async (targetForm: Partial<CloudAccount>, targetRegionsText: string) => {
    const regions = targetRegionsText
      .split(/[,\s]+/)
      .map((s) => s.trim())
      .filter(Boolean)
    setCheckingSpot(true)
    setSpotCheck(null)
    const res = await checkAccountSpot({
      id: targetForm.id,
      provider: (targetForm.provider || 'tencent') as ProviderType,
      access_key_id: targetForm.access_key_id,
      access_key_secret: targetForm.access_key_secret,
      regions,
      region: regions[0] || '',
      instance_type: targetForm.instance_type,
      image_id: targetForm.image_id,
    })
    setCheckingSpot(false)
    if (res) {
      setSpotCheck(res)
    }
  }

  const handleSpotToggle = (enabled: boolean) => {
    const nextForm = { ...form, spot_enabled: enabled }
    setForm(nextForm)
    if (enabled) {
      void runSpotCheck(nextForm, regionsText)
    } else {
      setSpotCheck(null)
    }
  }

  const toggleRegion = (regionId: string) => {
    const list = regionsText
      .split(/[,\s]+/)
      .map((s) => s.trim())
      .filter(Boolean)
    const next = list.includes(regionId)
      ? list.filter((id) => id !== regionId)
      : [...list, regionId]
    setRegionsText(next.join(', '))
  }

  const handleSave = async () => {
    const regions = regionsText
      .split(/[,\s]+/)
      .map((s) => s.trim())
      .filter(Boolean)
    await saveAccount({ ...form, regions })
    setDialogOpen(false)
  }

  const isTencent = form.provider === 'tencent'
  const isAws = form.provider === 'aws'

  return (
    <div className="space-y-4">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <p className="max-w-2xl text-xs text-muted-foreground">{t.accounts.subtitle}</p>
        <Button onClick={openNew}>
          <Plus className="h-3.5 w-3.5" />
          {t.accounts.addBtn}
        </Button>
      </div>

      <div className="grid grid-cols-1 gap-3.5 lg:grid-cols-2">
        {accounts.map((acc) => {
          const color = PROVIDER_COLORS[acc.provider] || 'secondary'
          const providerLabel =
            t.accounts.provider[acc.provider as keyof typeof t.accounts.provider] || acc.provider
          const check = accountChecks[acc.id]
          const isChecking = checkingAccountId === acc.id

          return (
            <Card key={acc.id} className="border-border/80 bg-card/75 p-4 space-y-3">
              <div className="flex items-center justify-between gap-2">
                <div className="flex min-w-0 flex-wrap items-center gap-2">
                  <Cloud className="h-4 w-4 text-primary shrink-0" />
                  <span className="truncate text-[13px] font-semibold">{acc.name}</span>
                  <Badge variant={color}>{providerLabel}</Badge>
                  {!acc.enabled && <Badge variant="outline">{t.accounts.disabled}</Badge>}
                </div>
                <div className="flex items-center gap-1 shrink-0">
                  {acc.provider !== 'local-sim' && (
                    <Button
                      variant="outline"
                      size="sm"
                      className="h-7 px-2 text-[11px]"
                      disabled={isChecking}
                      onClick={() => checkAccount(acc.id)}
                    >
                      {isChecking ? (
                        <Loader2 className="h-3 w-3 animate-spin" />
                      ) : (
                        <Wallet className="h-3 w-3 text-emerald-500" />
                      )}
                      {isChecking ? t.accounts.checkingBtn : t.accounts.checkBtn}
                    </Button>
                  )}
                  <Button variant="ghost" size="icon" onClick={() => openEdit(acc)}>
                    <Edit3 className="h-3.5 w-3.5" />
                  </Button>
                  <Button
                    variant="ghost"
                    size="icon"
                    className="text-muted-foreground hover:text-destructive"
                    onClick={() => deleteAccount(acc.id)}
                  >
                    <Trash2 className="h-3.5 w-3.5" />
                  </Button>
                </div>
              </div>

              <div className="flex items-center justify-between gap-2 font-mono text-[11px] text-muted-foreground">
                <div className="flex min-w-0 items-center gap-1.5">
                  <KeyRound className="h-3 w-3 shrink-0" />
                  <span className="truncate" title={acc.access_key_id || '--'}>
                    AK: {acc.access_key_id || '--'}
                  </span>
                </div>
                {acc.has_secret && (
                  <span className="inline-flex shrink-0 items-center gap-1 whitespace-nowrap rounded-full bg-emerald-500/10 px-2 py-0.5 text-[10px] font-medium text-emerald-600 dark:text-emerald-400">
                    <ShieldCheck className="h-3 w-3 shrink-0" />
                    AES-256-GCM
                  </span>
                )}
              </div>

              {/* Connectivity & Balance Check Result */}
              {check && (
                <div
                  className={
                    check.ok
                      ? 'rounded-lg border border-emerald-500/25 bg-emerald-500/8 px-3 py-2 text-[11px]'
                      : 'rounded-lg border border-destructive/30 bg-destructive/10 px-3 py-2 text-[11px] text-destructive'
                  }
                >
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <span className="inline-flex items-center gap-1.5 font-medium">
                      {check.ok ? (
                        <CheckCircle2 className="h-3.5 w-3.5 text-emerald-500 shrink-0" />
                      ) : (
                        <XCircle className="h-3.5 w-3.5 shrink-0" />
                      )}
                      <span className="break-all">{check.message}</span>
                    </span>
                    {check.ok && check.available_amount !== undefined && (
                      <div className="flex items-center gap-2 font-mono">
                        <Badge variant="success">
                          {t.accounts.balanceAvailable(
                            check.available_amount.toFixed(2),
                            check.currency || 'CNY',
                          )}
                        </Badge>
                        {check.freeze_amount !== undefined && check.freeze_amount > 0 && (
                          <span className="text-[10px] text-muted-foreground">
                            {t.accounts.balanceFrozen(check.freeze_amount.toFixed(2))}
                          </span>
                        )}
                      </div>
                    )}
                  </div>
                  {check.ok && check.balance_warning && (
                    <div className="mt-1.5 flex items-start gap-1.5 text-[10px] text-amber-600 dark:text-amber-400">
                      <AlertTriangle className="mt-0.5 h-3 w-3 shrink-0" />
                      <span className="break-all">{check.balance_warning}</span>
                    </div>
                  )}
                  {check.ok && check.spot_check && (
                    <div
                      className={cn(
                        'mt-1.5 flex flex-wrap items-center gap-2 border-t border-border/40 pt-1.5 text-[10px]',
                        check.spot_check.supported
                          ? 'text-emerald-600 dark:text-emerald-400'
                          : 'text-amber-600 dark:text-amber-400',
                      )}
                    >
                      <Badge variant={check.spot_check.supported ? 'success' : 'warn'}>
                        {check.spot_check.supported
                          ? t.accounts.spotSupportedBadge
                          : t.accounts.spotUnsupportedBadge}
                      </Badge>
                      <span className="break-all">{check.spot_check.message}</span>
                      {check.spot_check.remaining_quota !== undefined &&
                        check.spot_check.total_quota !== undefined && (
                          <span className="font-mono opacity-80">
                            {t.accounts.spotQuotaMeta(
                              check.spot_check.remaining_quota,
                              check.spot_check.total_quota,
                            )}
                          </span>
                        )}
                    </div>
                  )}
                </div>
              )}

              <div className="grid grid-cols-3 gap-2 rounded-lg border border-border/60 bg-muted/30 p-2.5 font-mono text-[10px]">
                <div>
                  <div className="text-muted-foreground">{t.accounts.weightLimit}</div>
                  <div className="mt-0.5 text-foreground">
                    {t.accounts.weightLimitVal(acc.weight, acc.max_instances)}
                  </div>
                </div>
                <div>
                  <div className="text-muted-foreground">{t.accounts.billingBw}</div>
                  <div className="mt-0.5 text-foreground">
                    {acc.spot_enabled ? t.accounts.spot : t.accounts.onDemand} · {acc.bandwidth_limit_mbps}Mbps
                  </div>
                </div>
                <div>
                  <div className="text-muted-foreground">{t.accounts.estPrice}</div>
                  <div className="mt-0.5 text-foreground">¥{acc.hourly_cost_cny.toFixed(2)}/h</div>
                </div>
              </div>

              <div className="flex flex-wrap items-center gap-1.5">
                {(acc.regions || []).map((reg) => (
                  <span
                    key={reg}
                    className="rounded bg-muted/70 px-1.5 py-0.5 font-mono text-[10px] text-muted-foreground"
                  >
                    {reg}
                  </span>
                ))}
                {acc.security_group_id && (
                  <span className="rounded bg-secondary px-1.5 py-0.5 font-mono text-[10px] text-secondary-foreground">
                    SG: {acc.security_group_id}
                  </span>
                )}
              </div>
            </Card>
          )
        })}
      </div>

      <Dialog open={dialogOpen} onOpenChange={setDialogOpen}>
        <DialogContent
          title={form.id ? t.accounts.dialogEditTitle : t.accounts.dialogNewTitle}
          description={t.accounts.dialogDesc}
        >
          <div className="space-y-3">
            <div className="grid grid-cols-2 gap-2.5">
              <div className="space-y-1">
                <Label>{t.accounts.fieldName}</Label>
                <Input
                  value={form.name || ''}
                  onChange={(e) => setForm({ ...form, name: e.target.value })}
                  placeholder={
                    isAws
                      ? 'AWS 东京节点账号'
                      : isTencent
                        ? '腾讯云测试账号'
                        : t.accounts.fieldNamePlaceholder
                  }
                />
              </div>
              <div className="space-y-1">
                <Label>{t.accounts.fieldProvider}</Label>
                <Select
                  value={form.provider || 'tencent'}
                  onChange={(e) => handleProviderChange(e.target.value as ProviderType)}
                >
                  <option value="tencent">{t.accounts.optTencent}</option>
                  <option value="aws">{t.accounts.optAws}</option>
                  <option value="aliyun">{t.accounts.optAliyun}</option>
                </Select>
              </div>
            </div>

            <div className="grid grid-cols-2 gap-2.5">
              <div className="space-y-1">
                <Label>{t.accounts.fieldAk}</Label>
                <Input
                  value={form.access_key_id || ''}
                  onChange={(e) => setForm({ ...form, access_key_id: e.target.value })}
                  className="font-mono"
                />
              </div>
              <div className="space-y-1">
                <Label>
                  {t.accounts.fieldSk} {form.id ? t.accounts.fieldSkKeep : ''}
                </Label>
                <Input
                  type="password"
                  value={form.access_key_secret || ''}
                  onChange={(e) => setForm({ ...form, access_key_secret: e.target.value })}
                  className="font-mono"
                />
              </div>
            </div>

            <div className="space-y-1.5">
              <div className="flex items-center justify-between gap-2">
                <Label>{t.accounts.fieldRegions}</Label>
                <Button
                  type="button"
                  variant="outline"
                  size="sm"
                  className="h-6 px-2 text-[11px]"
                  disabled={fetchingRegions}
                  onClick={handleFetchRegions}
                >
                  {fetchingRegions ? (
                    <Loader2 className="h-3 w-3 animate-spin" />
                  ) : (
                    <RefreshCw className="h-3 w-3" />
                  )}
                  {fetchingRegions ? t.accounts.fetchingRegionsBtn : t.accounts.fetchRegionsBtn}
                </Button>
              </div>
              <Input
                value={regionsText}
                onChange={(e) => setRegionsText(e.target.value)}
                placeholder={
                  isAws
                    ? 'ap-northeast-1, ap-southeast-1, us-west-2'
                    : isTencent
                      ? 'ap-shanghai, ap-guangzhou, ap-beijing'
                      : 'cn-hangzhou, cn-shanghai, cn-beijing'
                }
                className="font-mono"
              />
              {fetchedRegions.length > 0 && (
                <div className="rounded-lg border border-border/80 bg-muted/25 p-2 space-y-2">
                  <div className="flex flex-wrap items-center justify-between gap-2 text-[10px] text-muted-foreground">
                    <span>{t.accounts.regionsFetchedCount(fetchedRegions.length)}</span>
                    <div className="flex items-center gap-2">
                      {fetchedRegions.some((r) => r.mainland_cn) && (
                        <button
                          type="button"
                          onClick={() =>
                            setRegionsText(
                              fetchedRegions
                                .filter((r) => r.mainland_cn)
                                .map((r) => r.id)
                                .join(', '),
                            )
                          }
                          className="text-primary hover:underline cursor-pointer"
                        >
                          {t.accounts.regionsMainlandOnly}
                        </button>
                      )}
                      <button
                        type="button"
                        onClick={() =>
                          setRegionsText(fetchedRegions.map((r) => r.id).join(', '))
                        }
                        className="hover:text-foreground hover:underline cursor-pointer"
                      >
                        {t.accounts.regionsSelectAll}
                      </button>
                      <button
                        type="button"
                        onClick={() => setRegionsText('')}
                        className="hover:text-foreground hover:underline cursor-pointer"
                      >
                        {t.accounts.regionsClear}
                      </button>
                    </div>
                  </div>
                  <div className="flex max-h-32 flex-wrap gap-1.5 overflow-y-auto pr-0.5">
                    {fetchedRegions.map((r) => {
                      const active = selectedRegionSet.has(r.id)
                      return (
                        <button
                          key={r.id}
                          type="button"
                          onClick={() => toggleRegion(r.id)}
                          className={cn(
                            'inline-flex items-center gap-1 rounded-md border px-2 py-0.5 text-[10px] transition-colors cursor-pointer',
                            active
                              ? 'border-primary/60 bg-primary/12 text-primary font-medium'
                              : 'border-border/70 bg-background/70 text-muted-foreground hover:border-border hover:text-foreground',
                          )}
                          title={`${r.name} (${r.id})`}
                        >
                          {active && <Check className="h-2.5 w-2.5 shrink-0" />}
                          <span>{r.name}</span>
                          <span className="font-mono opacity-65">{r.id}</span>
                        </button>
                      )
                    })}
                  </div>
                </div>
              )}
            </div>

            <div className="grid grid-cols-3 gap-2.5">
              <div className="space-y-1">
                <Label>{t.accounts.fieldWeight}</Label>
                <Input
                  type="number"
                  value={form.weight ?? 50}
                  onChange={(e) => setForm({ ...form, weight: Number(e.target.value) })}
                />
              </div>
              <div className="space-y-1">
                <Label>{t.accounts.fieldMaxInst}</Label>
                <Input
                  type="number"
                  value={form.max_instances ?? 10}
                  onChange={(e) => setForm({ ...form, max_instances: Number(e.target.value) })}
                />
              </div>
              <div className="space-y-1">
                <Label>{t.accounts.fieldBw}</Label>
                <Input
                  type="number"
                  value={form.bandwidth_limit_mbps ?? 10}
                  onChange={(e) => setForm({ ...form, bandwidth_limit_mbps: Number(e.target.value) })}
                />
              </div>
            </div>

            <div className="grid grid-cols-2 gap-2.5">
              <div className="space-y-1">
                <Label>
                  {isAws ? t.accounts.fieldSgAws : isTencent ? t.accounts.fieldSgTencent : t.accounts.fieldSg}
                </Label>
                <Input
                  value={form.security_group_id || ''}
                  onChange={(e) => setForm({ ...form, security_group_id: e.target.value })}
                  placeholder={isAws || isTencent ? 'sg-xxxxxxxx (留空自动创建)' : 'sg-bp1xxxx'}
                  className="font-mono"
                />
              </div>
              <div className="space-y-1">
                <Label>
                  {isAws ? t.accounts.fieldVswAws : isTencent ? t.accounts.fieldVswTencent : t.accounts.fieldVsw}
                </Label>
                <Input
                  value={form.vswitch_id || ''}
                  onChange={(e) => setForm({ ...form, vswitch_id: e.target.value })}
                  placeholder={isAws || isTencent ? 'subnet-xxxx (可选)' : 'vsw-bp1xxxx'}
                  className="font-mono"
                />
              </div>
            </div>

            <div className="rounded-md border border-border p-2.5 space-y-2.5">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <div className="flex flex-wrap items-center gap-4">
                  <label className="flex items-center gap-2 text-xs">
                    <Switch
                      checked={Boolean(form.enabled)}
                      onCheckedChange={(v) => setForm({ ...form, enabled: v })}
                    />
                    {t.accounts.switchEnable}
                  </label>
                  <label className="flex items-center gap-2 text-xs">
                    <Switch
                      checked={Boolean(form.spot_enabled)}
                      onCheckedChange={handleSpotToggle}
                    />
                    <span>{t.accounts.switchSpot}</span>
                    {checkingSpot && (
                      <span className="inline-flex items-center gap-1 text-[11px] text-muted-foreground">
                        <Loader2 className="h-3 w-3 animate-spin" />
                        {t.accounts.checkingSpotBtn}
                      </span>
                    )}
                  </label>
                </div>
                <div className="flex items-center gap-1.5 text-xs">
                  <span className="text-muted-foreground">¥/h</span>
                  <Input
                    type="number"
                    step="0.01"
                    value={form.hourly_cost_cny ?? 0.08}
                    onChange={(e) => setForm({ ...form, hourly_cost_cny: Number(e.target.value) })}
                    className="h-7 w-16 font-mono"
                  />
                </div>
              </div>

              {spotCheck && (
                <div
                  className={cn(
                    'rounded-md border px-2.5 py-2 text-[11px] space-y-1',
                    spotCheck.supported
                      ? 'border-emerald-500/30 bg-emerald-500/8 text-emerald-700 dark:text-emerald-300'
                      : 'border-amber-500/35 bg-amber-500/10 text-amber-700 dark:text-amber-300',
                  )}
                >
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <span className="inline-flex items-center gap-1.5 font-medium">
                      {spotCheck.supported ? (
                        <CheckCircle2 className="h-3.5 w-3.5 shrink-0 text-emerald-500" />
                      ) : (
                        <AlertTriangle className="h-3.5 w-3.5 shrink-0 text-amber-500" />
                      )}
                      <span>{spotCheck.message}</span>
                    </span>
                    <div className="flex items-center gap-2 font-mono text-[10px]">
                      {spotCheck.spot_price !== undefined && spotCheck.spot_price > 0 && (
                        <span>
                          {t.accounts.spotPriceMeta(
                            spotCheck.spot_price.toFixed(4),
                            spotCheck.currency,
                          )}
                        </span>
                      )}
                      {spotCheck.remaining_quota !== undefined &&
                        spotCheck.total_quota !== undefined && (
                          <span>
                            {t.accounts.spotQuotaMeta(
                              spotCheck.remaining_quota,
                              spotCheck.total_quota,
                            )}
                          </span>
                        )}
                    </div>
                  </div>
                  {spotCheck.reason && (
                    <div className="text-[10px] opacity-85 break-all">{spotCheck.reason}</div>
                  )}
                </div>
              )}
            </div>

            <div className="flex justify-end gap-2 pt-2">
              <Button variant="outline" onClick={() => setDialogOpen(false)}>
                {t.accounts.cancel}
              </Button>
              <Button onClick={handleSave}>{t.accounts.saveBtn}</Button>
            </div>
          </div>
        </DialogContent>
      </Dialog>
    </div>
  )
}
