import { useMemo, useState } from 'react'
import {
  DndContext,
  closestCenter,
  KeyboardSensor,
  PointerSensor,
  useSensor,
  useSensors,
  type DragEndEvent,
} from '@dnd-kit/core'
import {
  arrayMove,
  SortableContext,
  sortableKeyboardCoordinates,
  useSortable,
  verticalListSortingStrategy,
} from '@dnd-kit/sortable'
import { CSS } from '@dnd-kit/utilities'
import { motion, AnimatePresence } from 'motion/react'
import {
  Activity,
  ArrowDownUp,
  Coins,
  Copy,
  Flame,
  Globe,
  GripVertical,
  MapPin,
  Minus,
  Plus,
  RefreshCw,
  Server,
  ShieldAlert,
  ShieldBan,
  Timer,
  Trash2,
  Zap,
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
} from '@/components/ui/primitives'
import type { ProxyNode } from '@/types/api'
import { cn, formatBytes, formatTTLRemaining } from '@/lib/utils'

const STATUS_STYLE: Record<
  string,
  { dot: string; variant: 'success' | 'warn' | 'info' | 'destructive' | 'outline' }
> = {
  active: { dot: 'bg-emerald-500', variant: 'success' },
  creating: { dot: 'bg-sky-500 animate-pulse', variant: 'info' },
  booting: { dot: 'bg-sky-500 animate-pulse', variant: 'info' },
  checking: { dot: 'bg-amber-500 animate-pulse', variant: 'warn' },
  draining: { dot: 'bg-amber-500 animate-pulse', variant: 'warn' },
  tainted: { dot: 'bg-destructive', variant: 'destructive' },
  terminating: { dot: 'bg-destructive animate-pulse', variant: 'destructive' },
  failed: { dot: 'bg-destructive', variant: 'destructive' },
}

function SortableNodeRow({
  node,
  index,
  selected,
  onSelect,
  onRequestDelete,
}: {
  node: ProxyNode
  index: number
  selected: boolean
  onSelect: () => void
  onRequestDelete: (node: ProxyNode) => void
}) {
  const { swapNodeIP, banRotateNode, pushToast } = usePhantomRelayStore()
  const { t } = useI18n()
  const { attributes, listeners, setNodeRef, transform, transition, isDragging } = useSortable({
    id: node.id,
  })

  const style = {
    transform: CSS.Transform.toString(transform),
    transition,
  }

  const stStyle = STATUS_STYLE[node.status] || {
    dot: 'bg-muted-foreground',
    variant: 'outline' as const,
  }
  const statusLabel =
    t.nodes.status[node.status as keyof typeof t.nodes.status] || node.status
  const providerLabel =
    t.nodes.provider[node.provider as keyof typeof t.nodes.provider] || node.provider

  return (
    <div
      ref={setNodeRef}
      style={style}
      onClick={onSelect}
      className={cn(
        'group rounded-xl border bg-card/85 px-3 py-2.5 transition-all cursor-pointer',
        isDragging
          ? 'z-30 border-primary shadow-lg ring-1 ring-primary/40 opacity-95'
          : selected
            ? 'border-primary/50 bg-accent/35'
            : 'border-border/80 hover:border-border hover:bg-accent/25',
      )}
    >
      <div className="flex items-center gap-3">
        {/* Drag handle & rank */}
        <div className="flex items-center gap-1.5 shrink-0">
          <button
            {...attributes}
            {...listeners}
            onClick={(e) => e.stopPropagation()}
            className="flex h-6 w-5 items-center justify-center rounded text-muted-foreground/50 hover:bg-accent hover:text-foreground cursor-grab active:cursor-grabbing"
            title={t.nodes.dragTitle}
          >
            <GripVertical className="h-3.5 w-3.5" />
          </button>
          <span className="w-5 font-mono text-[11px] text-muted-foreground/70 tabular-nums">
            #{index + 1}
          </span>
          <span className={cn('h-2 w-2 rounded-full shrink-0', stStyle.dot)} title={statusLabel} />
        </div>

        {/* Primary Identity */}
        <div className="min-w-0 flex-1">
          <div className="flex items-center gap-2">
            <span className="truncate font-mono text-[13px] font-semibold text-foreground">
              {node.name}
            </span>
            {node.status !== 'active' && (
              <Badge variant={stStyle.variant} className="text-[10px]">
                {statusLabel}
              </Badge>
            )}
            <span className="hidden truncate text-[11px] text-muted-foreground sm:inline">
              {providerLabel} · {node.region}
            </span>
            {node.is_spot && (
              <span className="rounded bg-sky-500/10 px-1.5 py-0.5 font-mono text-[10px] text-sky-600 dark:text-sky-400">
                Spot
              </span>
            )}
          </div>

          <div className="mt-1 flex flex-wrap items-center gap-x-4 gap-y-0.5 font-mono text-[11px] text-muted-foreground tabular-nums">
            <button
              onClick={(e) => {
                e.stopPropagation()
                navigator.clipboard.writeText(node.public_ip)
                pushToast(t.toast.exitIpCopied(node.public_ip), 'success')
              }}
              className="inline-flex items-center gap-1 text-foreground/85 hover:text-primary cursor-pointer"
              title={t.nodes.copyExitIpTitle}
            >
              <Globe className="h-3 w-3 text-muted-foreground/80" />
              <span>{node.public_ip || t.nodes.allocating}</span>
              <Copy className="h-2.5 w-2.5 opacity-0 transition-opacity group-hover:opacity-70" />
            </button>

            <span className="inline-flex items-center gap-1">
              <Zap className="h-3 w-3 text-amber-500/80" />
              {node.latency_ms > 0 ? `${node.latency_ms}ms` : '--'}
            </span>

            <span>{t.nodes.conns(node.active_conns, node.total_conns)}</span>

            <span className="hidden md:inline">
              ↑{formatBytes(node.bytes_tx)} ↓{formatBytes(node.bytes_rx)}
            </span>

            <span className="hidden lg:inline-flex items-center gap-1">
              <Timer className="h-3 w-3 opacity-70" />
              {formatTTLRemaining(node.auto_release_at, t.nodes.expired)}
            </span>

            {node.next_rotate_at && node.status === 'active' && (
              <span className="inline-flex items-center gap-1 rounded bg-sky-500/10 px-1.5 py-0.5 text-[10px] text-sky-600 dark:text-sky-400">
                <RefreshCw className="h-2.5 w-2.5" />
                {t.nodes.rotateIn(formatTTLRemaining(node.next_rotate_at, t.nodes.expired))}
              </span>
            )}
          </div>
        </div>

        {/* Clean Icon Actions */}
        <div
          className="flex shrink-0 items-center gap-0.5"
          onClick={(e) => e.stopPropagation()}
        >
          <Button
            variant="ghost"
            size="icon"
            className="text-muted-foreground hover:text-foreground"
            onClick={() => swapNodeIP(node.id)}
            disabled={node.status !== 'active'}
            title={t.nodes.swapIpTitle}
          >
            <RefreshCw className="h-3.5 w-3.5" />
          </Button>
          <Button
            variant="ghost"
            size="icon"
            className="text-muted-foreground hover:text-amber-500"
            onClick={() => banRotateNode(node.id)}
            disabled={node.status !== 'active'}
            title={t.nodes.banRotateTitle}
          >
            <ShieldBan className="h-3.5 w-3.5" />
          </Button>
          <Button
            variant="ghost"
            size="icon"
            className="text-muted-foreground hover:text-destructive"
            onClick={() => onRequestDelete(node)}
            title={t.nodes.deleteTitle}
          >
            <Trash2 className="h-3.5 w-3.5" />
          </Button>
        </div>
      </div>

      {/* Expandable Technical Details */}
      <AnimatePresence>
        {selected && (
          <motion.div
            initial={{ height: 0, opacity: 0 }}
            animate={{ height: 'auto', opacity: 1 }}
            exit={{ height: 0, opacity: 0 }}
            transition={{ duration: 0.15 }}
            className="overflow-hidden"
          >
            <div className="mt-3 grid grid-cols-2 gap-3 rounded-lg border border-border/60 bg-muted/30 p-3 text-[11px] font-mono sm:grid-cols-4">
              <div>
                <div className="text-[10px] text-muted-foreground">{t.nodes.instanceId}</div>
                <div className="mt-0.5 truncate text-foreground">{node.instance_id || '--'}</div>
              </div>
              <div>
                <div className="text-[10px] text-muted-foreground">{t.nodes.eipAllocId}</div>
                <div className="mt-0.5 truncate text-foreground">{node.eip_allocation_id || '--'}</div>
              </div>
              <div>
                <div className="text-[10px] text-muted-foreground">{t.nodes.dialTarget}</div>
                <div className="mt-0.5 truncate text-foreground">
                  {node.protocol} · {node.dial_host}:{node.listen_port}
                </div>
              </div>
              <div>
                <div className="text-[10px] text-muted-foreground">{t.nodes.errBanCount}</div>
                <div className="mt-0.5 text-foreground">
                  Err {node.errors_count} · Ban {node.ban_count} · UDP {node.udp_packets}
                </div>
              </div>
              {node.last_error && (
                <div className="col-span-full rounded bg-destructive/10 px-2.5 py-1.5 text-destructive">
                  {t.nodes.lastError(node.last_error)}
                </div>
              )}
            </div>
          </motion.div>
        )}
      </AnimatePresence>
    </div>
  )
}

export function NodePoolView() {
  const {
    snapshot,
    accounts,
    selectedNodeId,
    setSelectedNodeId,
    reorderNodes,
    addNodes,
    deleteNode,
    runReaper,
    emergencyDestroyAll,
  } = usePhantomRelayStore()
  const { t } = useI18n()

  const cfg = snapshot?.pool_config
  const [confirmDestroyOpen, setConfirmDestroyOpen] = useState(false)
  const [pendingDeleteNode, setPendingDeleteNode] = useState<ProxyNode | null>(null)
  const [addDialogOpen, setAddDialogOpen] = useState(false)
  const [selectedAccountId, setSelectedAccountId] = useState('')
  const [selectedRegion, setSelectedRegion] = useState('')
  const [addCount, setAddCount] = useState(1)
  const [adding, setAdding] = useState(false)

  const nodes = useMemo(() => snapshot?.nodes ?? [], [snapshot?.nodes])

  const enabledAccounts = useMemo(
    () => accounts.filter((a) => a.enabled),
    [accounts],
  )

  const accountNodeCounts = useMemo(() => {
    const counts: Record<string, number> = {}
    for (const n of nodes) {
      if (n.status !== 'destroyed' && n.status !== 'failed') {
        counts[n.account_id] = (counts[n.account_id] || 0) + 1
      }
    }
    return counts
  }, [nodes])

  const regionNodeCounts = useMemo(() => {
    const counts: Record<string, number> = {}
    for (const n of nodes) {
      if (n.status !== 'destroyed' && n.status !== 'failed' && n.region) {
        counts[n.region] = (counts[n.region] || 0) + 1
      }
    }
    return counts
  }, [nodes])

  const availableRegions = useMemo(() => {
    const seen = new Set<string>()
    const list: string[] = []
    const src = selectedAccountId
      ? enabledAccounts.filter((a) => a.id === selectedAccountId)
      : enabledAccounts
    for (const acc of src) {
      for (const r of acc.regions || []) {
        const trimmed = r.trim()
        if (trimmed && !seen.has(trimmed)) {
          seen.add(trimmed)
          list.push(trimmed)
        }
      }
    }
    return list
  }, [enabledAccounts, selectedAccountId])

  const openAddNodeDialog = (initialCount = 1) => {
    const defaultAccId = enabledAccounts.length === 1 ? enabledAccounts[0].id : ''
    setSelectedAccountId(defaultAccId)
    const src = defaultAccId
      ? enabledAccounts.filter((a) => a.id === defaultAccId)
      : enabledAccounts
    let firstRegion = ''
    for (const acc of src) {
      if (acc.regions && acc.regions.length > 0 && acc.regions[0].trim()) {
        firstRegion = acc.regions[0].trim()
        break
      }
    }
    setSelectedRegion(firstRegion)
    setAddCount(Math.max(1, Math.min(20, initialCount)))
    setAddDialogOpen(true)
  }

  const handleAccountChange = (accId: string) => {
    setSelectedAccountId(accId)
    const src = accId
      ? enabledAccounts.filter((a) => a.id === accId)
      : enabledAccounts
    const valid = new Set<string>()
    for (const acc of src) {
      for (const r of acc.regions || []) {
        if (r.trim()) valid.add(r.trim())
      }
    }
    if (!valid.has(selectedRegion)) {
      const first = Array.from(valid)[0] ?? ''
      setSelectedRegion(first)
    }
  }

  const handleSubmitAddNodes = async () => {
    const trimmedRegion = selectedRegion.trim()
    if (!trimmedRegion) return
    setAdding(true)
    const ok = await addNodes({
      account_id: selectedAccountId || undefined,
      region: trimmedRegion,
      count: addCount,
    })
    setAdding(false)
    if (ok) {
      setAddDialogOpen(false)
    }
  }

  const sensors = useSensors(
    useSensor(PointerSensor, { activationConstraint: { distance: 5 } }),
    useSensor(KeyboardSensor, { coordinateGetter: sortableKeyboardCoordinates }),
  )

  const handleDragEnd = (event: DragEndEvent) => {
    const { active, over } = event
    if (!over || active.id === over.id) return
    const oldIndex = nodes.findIndex((n) => n.id === active.id)
    const newIndex = nodes.findIndex((n) => n.id === over.id)
    if (oldIndex < 0 || newIndex < 0) return
    const reordered = arrayMove(nodes, oldIndex, newIndex)
    reorderNodes(reordered)
  }

  const kpis = [
    {
      key: 'nodes',
      label: t.nodes.kpiNodes,
      value: `${snapshot?.active_nodes ?? 0} / ${snapshot?.desired_nodes ?? 0}`,
      sub: t.nodes.kpiProtocol(cfg?.protocol ?? 'shadowsocks-2022'),
      icon: Server,
      color: 'text-emerald-500',
    },
    {
      key: 'conns',
      label: t.nodes.kpiConns,
      value: `${snapshot?.total_active_conns ?? 0}`,
      sub: t.nodes.kpiRps((snapshot?.requests_per_sec ?? 0).toFixed(1), snapshot?.total_requests ?? 0),
      icon: Activity,
      color: 'text-primary',
    },
    {
      key: 'traffic',
      label: t.nodes.kpiTraffic,
      value: formatBytes((snapshot?.total_bytes_tx ?? 0) + (snapshot?.total_bytes_rx ?? 0)),
      sub: t.nodes.kpiUdpMux(snapshot?.total_udp_sessions ?? 0, Boolean(cfg?.multiplex_enabled)),
      icon: ArrowDownUp,
      color: 'text-sky-500',
    },
    {
      key: 'cost',
      label: t.nodes.kpiCost,
      value: `¥${(snapshot?.estimated_hourly_cost_cny ?? 0).toFixed(2)}/h`,
      sub: (() => {
        const cidrs = snapshot?.allowed_ingress_cidrs ?? []
        const base =
          snapshot?.local_public_ip && snapshot.local_public_ip !== '127.0.0.1'
            ? snapshot.local_public_ip
            : cidrs[0] ?? '127.0.0.1'
        const suffix = cidrs.length > 1 ? ` (+${cidrs.length - 1})` : ''
        return `${t.nodes.kpiSgLock(base)}${suffix}`
      })(),
      icon: Coins,
      color: snapshot?.budget_guard_triggered ? 'text-rose-500' : 'text-amber-500',
    },
  ]

  return (
    <div className="flex h-full flex-col overflow-hidden">
      <div className="mx-auto flex h-full w-full max-w-5xl flex-col gap-4 overflow-hidden p-5">
        {/* Clean Page Header with Inline Replicas Stepper & Overflow Actions */}
        <div className="flex flex-wrap items-center justify-between gap-3">
          <div>
            <div className="flex items-center gap-2">
              <h1 className="text-base font-semibold tracking-tight text-foreground">
                {t.nav.nodes.label}
              </h1>
              <Badge variant="outline" className="font-mono text-[10px]">
                {cfg?.default_routing_mode ?? 'rr'}
              </Badge>
              {cfg?.rotation_enabled && (
                <Badge variant="info" className="font-mono text-[10px]">
                  {t.nodes.rotateBadge(
                    cfg.rotation_interval_minutes || 60,
                    cfg.rotation_mode || 'auto',
                  )}
                </Badge>
              )}
            </div>
            <p className="mt-0.5 text-xs text-muted-foreground">{t.nodes.dragHint}</p>
          </div>

          <div className="flex flex-wrap items-center gap-2">
            {/* Add Node with Explicit Region Picker */}
            <Button
              size="sm"
              className="h-8 gap-1.5"
              onClick={() => openAddNodeDialog(1)}
            >
              <Plus className="h-3.5 w-3.5" />
              <span>{t.nodes.addNodeBtn}</span>
            </Button>

            {/* Direct FinOps Action Buttons */}
            <Button
              variant="outline"
              size="sm"
              className="h-8 gap-1.5"
              onClick={() => runReaper()}
              title={t.sidebar.runReaper}
            >
              <RefreshCw className="h-3.5 w-3.5 text-sky-500" />
              <span>{t.sidebar.runReaperShort}</span>
            </Button>
            <Button
              variant="outline"
              size="sm"
              className="h-8 gap-1.5 border-destructive/40 text-destructive hover:bg-destructive/10 hover:text-destructive"
              onClick={() => setConfirmDestroyOpen(true)}
              title={t.sidebar.emergencyDestroy}
            >
              <Flame className="h-3.5 w-3.5" />
              <span>{t.sidebar.emergencyDestroyShort}</span>
            </Button>
          </div>
        </div>

        {/* Clean 4-Metric KPI Row */}
        <div className="grid grid-cols-2 gap-3 lg:grid-cols-4">
          {kpis.map((kpi) => {
            const Icon = kpi.icon
            return (
              <Card key={kpi.key} className="border-border/75 bg-card/75 p-3.5">
                <div className="flex items-center justify-between">
                  <span className="text-[11px] text-muted-foreground">{kpi.label}</span>
                  <Icon className={cn('h-3.5 w-3.5 opacity-80', kpi.color)} />
                </div>
                <div className="mt-2 font-mono text-xl font-semibold tracking-tight tabular-nums">
                  {kpi.value}
                </div>
                <div className="mt-1 truncate font-mono text-[10px] text-muted-foreground">
                  {kpi.sub}
                </div>
              </Card>
            )
          })}
        </div>

        {/* Draggable Sortable Node List */}
        <div className="flex-1 min-h-0 overflow-y-auto pr-0.5">
          {nodes.length === 0 ? (
            <Card className="flex flex-col items-center justify-center border-dashed py-16 text-center">
              <Server className="h-8 w-8 text-muted-foreground/40" />
              <p className="mt-3 text-sm font-medium text-foreground">{t.nodes.emptyTitle}</p>
              <p className="mt-1 max-w-md text-xs text-muted-foreground">{t.nodes.emptyDesc}</p>
              <Button size="sm" className="mt-4 gap-1.5" onClick={() => openAddNodeDialog(1)}>
                <Plus className="h-3.5 w-3.5" />
                <span>{t.nodes.addNodeBtn}</span>
              </Button>
            </Card>
          ) : (
            <DndContext
              sensors={sensors}
              collisionDetection={closestCenter}
              onDragEnd={handleDragEnd}
            >
              <SortableContext items={nodes.map((n) => n.id)} strategy={verticalListSortingStrategy}>
                <div className="space-y-2 pb-2">
                  {nodes.map((node, index) => (
                    <SortableNodeRow
                      key={node.id}
                      node={node}
                      index={index}
                      selected={selectedNodeId === node.id}
                      onSelect={() =>
                        setSelectedNodeId(selectedNodeId === node.id ? null : node.id)
                      }
                      onRequestDelete={(n) => setPendingDeleteNode(n)}
                    />
                  ))}
                </div>
              </SortableContext>
            </DndContext>
          )}
        </div>
      </div>

      {/* Add Node with Explicit Region Dialog */}
      <Dialog open={addDialogOpen} onOpenChange={setAddDialogOpen}>
        <DialogContent
          title={t.nodes.addNodeTitle}
          description={t.nodes.addNodeDesc}
        >
          {enabledAccounts.length === 0 ? (
            <div className="mb-4 rounded-md border border-amber-500/30 bg-amber-500/10 p-3 text-xs text-amber-600 dark:text-amber-400">
              {t.nodes.addNodeNoAccounts}
            </div>
          ) : (
            <div className="space-y-4">
              {/* Cloud Account Selector */}
              <div className="space-y-1.5">
                <Label htmlFor="add-node-account">{t.nodes.addNodeAccountLabel}</Label>
                <Select
                  id="add-node-account"
                  value={selectedAccountId}
                  onChange={(e) => handleAccountChange(e.target.value)}
                >
                  <option value="">{t.nodes.addNodeAccountAuto}</option>
                  {enabledAccounts.map((acc) => {
                    const provLabel =
                      t.nodes.provider[acc.provider as keyof typeof t.nodes.provider] ||
                      acc.provider
                    const used = accountNodeCounts[acc.id] || 0
                    const cap = acc.max_instances > 0 ? `${used}/${acc.max_instances}` : `${used}`
                    return (
                      <option key={acc.id} value={acc.id}>
                        {acc.name} ({provLabel} · {cap})
                      </option>
                    )
                  })}
                </Select>
              </div>

              {/* Target Region Selector */}
              <div className="space-y-1.5">
                <Label htmlFor="add-node-region">{t.nodes.addNodeRegionLabel}</Label>
                <Input
                  id="add-node-region"
                  value={selectedRegion}
                  onChange={(e) => setSelectedRegion(e.target.value)}
                  placeholder={t.nodes.addNodeRegionPlaceholder}
                  className="font-mono"
                />
                {availableRegions.length > 0 && (
                  <div className="flex flex-wrap gap-1.5 pt-1 max-h-32 overflow-y-auto">
                    {availableRegions.map((reg) => {
                      const active = selectedRegion.trim() === reg
                      const existingInRegion = regionNodeCounts[reg] || 0
                      return (
                        <button
                          key={reg}
                          type="button"
                          onClick={() => setSelectedRegion(reg)}
                          className={cn(
                            'inline-flex items-center gap-1 rounded-md border px-2 py-1 font-mono text-[11px] transition-colors cursor-pointer',
                            active
                              ? 'border-primary bg-primary/15 text-primary font-semibold'
                              : 'border-border/80 bg-muted/40 text-muted-foreground hover:border-border hover:text-foreground',
                          )}
                        >
                          <MapPin className="h-2.5 w-2.5 opacity-75" />
                          <span>{reg}</span>
                          {existingInRegion > 0 && (
                            <span className="rounded bg-background/70 px-1 text-[10px] text-foreground/75">
                              {existingInRegion}
                            </span>
                          )}
                        </button>
                      )
                    })}
                  </div>
                )}
              </div>

              {/* Node Count */}
              <div className="flex items-center justify-between gap-3">
                <Label>{t.nodes.addNodeCountLabel}</Label>
                <div className="flex items-center gap-1.5">
                  {[1, 2, 4].map((preset) => (
                    <Button
                      key={preset}
                      type="button"
                      variant={addCount === preset ? 'secondary' : 'ghost'}
                      size="sm"
                      className="h-7 px-2 font-mono text-[11px]"
                      onClick={() => setAddCount(preset)}
                    >
                      {preset}
                    </Button>
                  ))}
                  <div className="ml-1 flex items-center gap-1 rounded-md border border-border/80 bg-background p-0.5">
                    <Button
                      type="button"
                      variant="ghost"
                      size="icon"
                      className="h-6 w-6"
                      onClick={() => setAddCount((v) => Math.max(1, v - 1))}
                    >
                      <Minus className="h-3 w-3" />
                    </Button>
                    <span className="w-6 text-center font-mono text-xs font-semibold tabular-nums">
                      {addCount}
                    </span>
                    <Button
                      type="button"
                      variant="ghost"
                      size="icon"
                      className="h-6 w-6"
                      onClick={() => setAddCount((v) => Math.min(20, v + 1))}
                    >
                      <Plus className="h-3 w-3" />
                    </Button>
                  </div>
                </div>
              </div>

              {/* Region Pinning Explanation */}
              <div className="flex items-start gap-2 rounded-md border border-sky-500/25 bg-sky-500/8 px-3 py-2 text-[11px] text-muted-foreground">
                <MapPin className="mt-0.5 h-3.5 w-3.5 shrink-0 text-sky-500" />
                <span>{t.nodes.addNodePinHint}</span>
              </div>
            </div>
          )}

          <div className="mt-5 flex justify-end gap-2">
            <Button variant="outline" onClick={() => setAddDialogOpen(false)} disabled={adding}>
              {t.sidebar.cancel}
            </Button>
            {enabledAccounts.length > 0 && (
              <Button
                onClick={handleSubmitAddNodes}
                disabled={adding || !selectedRegion.trim()}
              >
                {t.nodes.addNodeSubmit(addCount, selectedRegion.trim())}
              </Button>
            )}
          </div>
        </DialogContent>
      </Dialog>

      {/* Per-Node Delete Dialog: Remove & Shrink (-1) vs Rebuild in Same Region */}
      <Dialog
        open={pendingDeleteNode !== null}
        onOpenChange={(open) => {
          if (!open) setPendingDeleteNode(null)
        }}
      >
        <DialogContent
          title={t.nodes.deleteDialogTitle(pendingDeleteNode?.name ?? '')}
          description={t.nodes.deleteDialogDesc(pendingDeleteNode?.region ?? '')}
        >
          <div className="flex flex-wrap justify-end gap-2 pt-2">
            <Button variant="outline" onClick={() => setPendingDeleteNode(null)}>
              {t.sidebar.cancel}
            </Button>
            <Button
              variant="secondary"
              onClick={async () => {
                const target = pendingDeleteNode
                setPendingDeleteNode(null)
                if (target) {
                  await deleteNode(target.id, false)
                }
              }}
            >
              {t.nodes.deleteRebuildSameRegionBtn}
            </Button>
            <Button
              variant="destructive"
              onClick={async () => {
                const target = pendingDeleteNode
                setPendingDeleteNode(null)
                if (target) {
                  await deleteNode(target.id, true)
                }
              }}
            >
              {t.nodes.deleteRemoveShrinkBtn}
            </Button>
          </div>
        </DialogContent>
      </Dialog>

      {/* Emergency Destroy Confirmation Dialog */}
      <Dialog open={confirmDestroyOpen} onOpenChange={setConfirmDestroyOpen}>
        <DialogContent
          title={t.sidebar.confirmDestroyTitle}
          description={t.sidebar.confirmDestroyDesc}
        >
          <div className="mb-4 flex items-center gap-2 rounded-md border border-destructive/30 bg-destructive/10 p-3 text-xs text-destructive">
            <ShieldAlert className="h-4 w-4 shrink-0" />
            <span>{t.sidebar.confirmDestroyWarn}</span>
          </div>
          <div className="flex justify-end gap-2">
            <Button variant="outline" onClick={() => setConfirmDestroyOpen(false)}>
              {t.sidebar.cancel}
            </Button>
            <Button
              variant="destructive"
              onClick={async () => {
                setConfirmDestroyOpen(false)
                await emergencyDestroyAll()
              }}
            >
              {t.sidebar.confirmDestroyBtn}
            </Button>
          </div>
        </DialogContent>
      </Dialog>
    </div>
  )
}
