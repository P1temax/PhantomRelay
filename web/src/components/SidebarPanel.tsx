import { useState } from 'react'
import { motion } from 'motion/react'
import {
  Activity,
  Check,
  Cloud,
  Code2,
  Copy,
  Crosshair,
  Globe,
  Layers,
  Network,
  ScrollText,
  Settings,
  SlidersHorizontal,
  Wallet,
} from 'lucide-react'
import { useI18n, usePhantomRelayStore, type NavTab } from '@/store/usePhantomRelayStore'
import { cn } from '@/lib/utils'

type NavItemDef = { id: NavTab; icon: React.ComponentType<{ className?: string }> }

const CORE_NAV: NavItemDef[] = [
  { id: 'nodes', icon: Layers },
  { id: 'tun', icon: Network },
  { id: 'lab', icon: Crosshair },
]

const AUDIT_NAV: NavItemDef[] = [
  { id: 'audit', icon: Activity },
  { id: 'ip-history', icon: Globe },
  { id: 'events', icon: ScrollText },
  { id: 'billing', icon: Wallet },
]

const SYSTEM_NAV: NavItemDef[] = [
  { id: 'accounts', icon: Cloud },
  { id: 'policy', icon: SlidersHorizontal },
  { id: 'templates', icon: Code2 },
]

export function SidebarPanel() {
  const { activeTab, setActiveTab, snapshot, tunStatus, accounts, pushToast } =
    usePhantomRelayStore()
  const { t } = useI18n()
  const [copied, setCopied] = useState(false)

  const cfg = snapshot?.pool_config
  const activeNodes = snapshot?.active_nodes ?? 0
  const desiredNodes = cfg?.desired_replicas ?? 0
  const activeConns = snapshot?.total_active_conns ?? 0
  const tunRunning = tunStatus?.running ?? false
  const enabledAccounts = accounts.filter((a) => a.enabled).length

  const gwAddr = snapshot?.gateway_listen_addr || cfg?.gateway_listen_addr || '127.0.0.1:1080'
  const token = cfg?.gateway_token || 'token'
  const defaultUri = `socks5://hash:${token}@${gwAddr}`

  const copyDefaultUri = () => {
    navigator.clipboard.writeText(defaultUri)
    setCopied(true)
    pushToast(t.toast.proxyUriCopied, 'success')
    setTimeout(() => setCopied(false), 1500)
  }

  const renderNavItem = (item: NavItemDef) => {
    const Icon = item.icon
    const active = activeTab === item.id
    const meta = t.nav[item.id]

    return (
      <button
        key={item.id}
        onClick={() => setActiveTab(item.id)}
        className={cn(
          'relative flex w-full items-center justify-between rounded-md px-2.5 py-1.5 text-left transition-colors cursor-pointer',
          active
            ? 'text-foreground'
            : 'text-muted-foreground hover:bg-accent/55 hover:text-foreground',
        )}
      >
        {active && (
          <motion.div
            layoutId="nova-nav-pill"
            transition={{ type: 'spring', stiffness: 480, damping: 36 }}
            className="absolute inset-0 rounded-md border border-border/80 bg-background/95 shadow-xs"
          />
        )}
        <div className="relative z-10 flex items-center gap-2.5 min-w-0">
          <Icon className={cn('h-4 w-4 shrink-0', active && 'text-primary')} />
          <span className="truncate text-[13px] font-medium">{meta.label}</span>
        </div>

        {/* Minimal contextual indicator */}
        <div className="relative z-10 flex items-center">
          {item.id === 'nodes' && (
            <span
              className={cn(
                'rounded px-1.5 py-0.5 font-mono text-[10px] tabular-nums',
                activeNodes > 0 && activeNodes === desiredNodes
                  ? 'bg-emerald-500/12 text-emerald-600 dark:text-emerald-400'
                  : 'bg-muted text-muted-foreground',
              )}
            >
              {activeNodes}/{desiredNodes}
            </span>
          )}
          {item.id === 'tun' && (
            <span
              className={cn(
                'h-2 w-2 rounded-full',
                tunRunning ? 'bg-emerald-500 shadow-[0_0_6px_rgba(16,185,129,0.6)]' : 'bg-muted-foreground/30',
              )}
            />
          )}
          {item.id === 'audit' && activeConns > 0 && (
            <span className="rounded bg-primary/15 px-1.5 py-0.5 font-mono text-[10px] text-primary tabular-nums">
              {activeConns}
            </span>
          )}
          {item.id === 'accounts' && enabledAccounts > 0 && (
            <span className="rounded bg-muted px-1.5 py-0.5 font-mono text-[10px] text-muted-foreground tabular-nums">
              {enabledAccounts}
            </span>
          )}
        </div>
      </button>
    )
  }

  return (
    <div className="flex h-full flex-col justify-between gap-3 p-3 select-none">
      <div className="min-h-0 flex-1 space-y-4 overflow-y-auto pr-0.5">
        <div className="space-y-0.5">
          <div className="px-2.5 pb-1 text-[10px] font-semibold uppercase tracking-wider text-muted-foreground/80">
            {t.nav.groupCore}
          </div>
          {CORE_NAV.map(renderNavItem)}
        </div>

        <div className="space-y-0.5">
          <div className="px-2.5 pb-1 text-[10px] font-semibold uppercase tracking-wider text-muted-foreground/80">
            {t.nav.groupAudit}
          </div>
          {AUDIT_NAV.map(renderNavItem)}
        </div>

        <div className="space-y-0.5">
          <div className="px-2.5 pb-1 text-[10px] font-semibold uppercase tracking-wider text-muted-foreground/80">
            {t.nav.groupSystem}
          </div>
          {SYSTEM_NAV.map(renderNavItem)}
        </div>
      </div>

      {/* Minimal Local Gateway Quick Card */}
      <div className="group w-full shrink-0 rounded-lg border border-border/70 bg-background/70 p-2.5 text-left transition-all hover:border-primary/40 hover:bg-background">
        <div className="flex items-center justify-between text-[10px] text-muted-foreground">
          <span className="font-medium">{t.sidebar.mixedEndpoints}</span>
          <div className="flex items-center gap-1.5">
            <button
              type="button"
              onClick={() => setActiveTab('policy')}
              title={t.settings.gatewayPortLabel}
              className="rounded p-0.5 text-muted-foreground/75 transition-colors hover:bg-accent hover:text-foreground cursor-pointer"
            >
              <Settings className="h-3 w-3" />
            </button>
            <button
              type="button"
              onClick={copyDefaultUri}
              title={t.sidebar.copyProxyUri}
              className="rounded p-0.5 text-muted-foreground/75 transition-colors hover:bg-accent hover:text-foreground cursor-pointer"
            >
              {copied ? (
                <Check className="h-3 w-3 text-emerald-500" />
              ) : (
                <Copy className="h-3 w-3" />
              )}
            </button>
          </div>
        </div>
        <button
          type="button"
          onClick={copyDefaultUri}
          title={t.sidebar.copyProxyUri}
          className="mt-1 block w-full text-left cursor-pointer"
        >
          <div className="truncate font-mono text-[11px] font-medium text-foreground">
            {gwAddr}
          </div>
          <div className="mt-0.5 truncate font-mono text-[10px] text-muted-foreground">
            {cfg?.protocol ?? 'shadowsocks-2022'} · {cfg?.default_routing_mode ?? 'rr'}
          </div>
        </button>
      </div>
    </div>
  )
}
