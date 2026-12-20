import { create } from 'zustand'
import { apiUrl, invokeTauri, isTauriRuntime, wsUrl } from '@/lib/env'
import {
  LANGUAGE_STORAGE_KEY,
  applyLanguageToDOM,
  getMessages,
  getSystemLanguage,
  readStoredLanguage,
  resolveLanguage,
  type LanguageMode,
  type ResolvedLanguage,
} from '@/lib/i18n'
import { getBillingMessages } from '@/lib/billingI18n'
import { getAuthMessages } from '@/lib/authI18n'
import type {
  AccountCheckResult,
  AuthStatus,
  BillingSummary,
  CloudAccount,
  DashboardSnapshot,
  IPHistoryRecord,
  PoolConfig,
  ProbeRequest,
  ProbeResponse,
  ProviderType,
  ProvisionPreview,
  ProxyNode,
  RegionInfo,
  SecurityGroupSyncReport,
  SpotCheckResult,
  TUNConfig,
  TUNStatus,
} from '@/types/api'

export type NavTab =
  | 'nodes'
  | 'tun'
  | 'lab'
  | 'audit'
  | 'ip-history'
  | 'events'
  | 'billing'
  | 'accounts'
  | 'policy'
  | 'templates'
export type SettingsSubTab = 'accounts' | 'policy' | 'templates'
export type TelemetryTab = 'traffic' | 'events'
export type ThemeMode = 'system' | 'light' | 'dark'
export type ResolvedTheme = 'light' | 'dark'

const THEME_STORAGE_KEY = 'phantomrelay-theme'
const AUTH_TOKEN_STORAGE_KEY = 'phantomrelay-console-token'

function readStoredAuthToken(): string {
  if (typeof window === 'undefined') return ''
  try {
    return window.sessionStorage.getItem(AUTH_TOKEN_STORAGE_KEY) || ''
  } catch {
    return ''
  }
}

function writeStoredAuthToken(token: string) {
  if (typeof window === 'undefined') return
  try {
    if (token) {
      window.sessionStorage.setItem(AUTH_TOKEN_STORAGE_KEY, token)
    } else {
      window.sessionStorage.removeItem(AUTH_TOKEN_STORAGE_KEY)
    }
  } catch {
    // ignore storage quota/sandbox errors
  }
}

function getSystemTheme(): ResolvedTheme {
  if (typeof window !== 'undefined' && window.matchMedia('(prefers-color-scheme: dark)').matches) {
    return 'dark'
  }
  return 'light'
}

function readStoredTheme(): ThemeMode {
  if (typeof window === 'undefined') return 'system'
  const raw = window.localStorage.getItem(THEME_STORAGE_KEY)
  if (raw === 'light' || raw === 'dark' || raw === 'system') return raw
  return 'system'
}

function applyThemeToDOM(resolved: ResolvedTheme) {
  if (typeof document === 'undefined') return
  document.documentElement.classList.toggle('dark', resolved === 'dark')
  document.documentElement.style.colorScheme = resolved
}

async function syncTauriWindowTheme(mode: ThemeMode): Promise<ResolvedTheme | null> {
  if (!isTauriRuntime()) return null
  try {
    const resolved = await invokeTauri<string>('set_window_theme', {
      theme: mode === 'system' ? null : mode,
    })
    return resolved === 'dark' ? 'dark' : 'light'
  } catch {
    return null
  }
}

async function syncTauriWindowTitle(lang: ResolvedLanguage) {
  if (!isTauriRuntime()) return
  try {
    await invokeTauri('set_window_title', {
      title: getMessages(lang).app.windowTitle,
    })
  } catch {
    // ignore outside Tauri
  }
}

interface ToastItem {
  id: string
  title: string
  variant: 'default' | 'success' | 'destructive'
}

interface PhantomRelayState {
  authToken: string
  authStatus: AuthStatus | null
  authChecking: boolean
  authBusy: boolean
  authError: string
  wsConnected: boolean
  loading: boolean
  activeTab: NavTab
  settingsTab: SettingsSubTab
  telemetryTab: TelemetryTab
  drawerOpen: boolean
  theme: ThemeMode
  resolvedTheme: ResolvedTheme
  language: LanguageMode
  resolvedLanguage: ResolvedLanguage
  selectedNodeId: string | null
  snapshot: DashboardSnapshot | null
  accounts: CloudAccount[]
  accountChecks: Record<string, AccountCheckResult>
  checkingAccountId: string | null
  ipHistory: IPHistoryRecord[]
  billingSummary: BillingSummary | null
  billingLoading: boolean
  billingSyncing: boolean
  syncingSG: boolean
  preview: ProvisionPreview | null
  tunStatus: TUNStatus | null
  tunBusy: boolean
  probeLoading: boolean
  probeResult: ProbeResponse | null
  auditPaused: boolean
  toasts: ToastItem[]

  setActiveTab: (tab: NavTab) => void
  setSettingsTab: (tab: SettingsSubTab) => void
  setTelemetryTab: (tab: TelemetryTab) => void
  toggleDrawer: () => void
  setSelectedNodeId: (id: string | null) => void
  toggleAuditPaused: () => void
  clearTraffic: () => Promise<void>
  initTheme: () => () => void
  setTheme: (mode: ThemeMode) => void
  toggleTheme: () => void
  initLanguage: () => () => void
  setLanguage: (mode: LanguageMode) => void
  pushToast: (title: string, variant?: ToastItem['variant']) => void
  dismissToast: (id: string) => void

  checkAuthStatus: () => Promise<AuthStatus | null>
  loginConsole: (password: string) => Promise<boolean>
  logoutConsole: () => Promise<void>
  updateConsolePassword: (req: {
    action: 'set-fixed' | 'reset-random'
    current_password: string
    new_password?: string
  }) => Promise<{ ok: boolean; new_password?: string; error?: string }>
  exportBillingCSV: () => Promise<void>

  connectWS: () => () => void
  fetchInitial: () => Promise<void>
  fetchAccounts: () => Promise<void>
  fetchIPHistory: () => Promise<void>
  deleteIPHistory: (id: number) => Promise<void>
  clearIPHistory: () => Promise<void>
  fetchBillingSummary: (days?: number) => Promise<void>
  updateBillingBudget: (req: {
    budget_daily_cny?: number
    budget_monthly_cny?: number
    traffic_price_cny_per_gb?: number
  }) => Promise<void>
  clearBillingHistory: () => Promise<void>
  syncCloudBilling: () => Promise<void>
  fetchPreview: () => Promise<void>
  fetchTUNStatus: () => Promise<void>
  updateTUNConfig: (cfg: TUNConfig) => Promise<void>
  startTUN: () => Promise<void>
  stopTUN: () => Promise<void>
  elevateSidecarForTUN: () => Promise<void>
  scalePool: (
    desiredReplicas: number,
    opts?: { region?: string; account_id?: string },
  ) => Promise<void>
  addNodes: (req: {
    account_id?: string
    region: string
    count: number
  }) => Promise<boolean>
  updateConfig: (cfg: PoolConfig) => Promise<void>
  reorderNodes: (orderedNodes: ProxyNode[]) => Promise<void>
  swapNodeIP: (nodeId: string) => Promise<void>
  banRotateNode: (nodeId: string) => Promise<void>
  deleteNode: (nodeId: string, shrink?: boolean) => Promise<void>
  emergencyDestroyAll: () => Promise<void>
  runReaper: () => Promise<void>
  syncSecurityGroups: () => Promise<void>
  saveAccount: (acc: Partial<CloudAccount>) => Promise<void>
  deleteAccount: (id: string) => Promise<void>
  checkAccount: (id: string) => Promise<void>
  fetchAccountRegions: (req: {
    id?: string
    provider: ProviderType
    access_key_id?: string
    access_key_secret?: string
  }) => Promise<RegionInfo[]>
  checkAccountSpot: (req: {
    id?: string
    provider: ProviderType
    access_key_id?: string
    access_key_secret?: string
    regions?: string[]
    region?: string
    instance_type?: string
    image_id?: string
  }) => Promise<SpotCheckResult | null>
  runProbe: (req: ProbeRequest) => Promise<void>
}

async function apiFetch<T>(path: string, init?: RequestInit): Promise<T> {
  const token = usePhantomRelayStore.getState().authToken
  const headers: Record<string, string> = {
    'Content-Type': 'application/json',
    ...((init?.headers as Record<string, string>) || {}),
  }
  if (token && !headers.Authorization) {
    headers.Authorization = `Bearer ${token}`
  }
  const res = await fetch(apiUrl(path), {
    ...init,
    headers,
  })
  const data = await res.json().catch(() => ({}))
  if (res.status === 401 && path !== '/api/v1/auth/login') {
    writeStoredAuthToken('')
    usePhantomRelayStore.setState((s) => ({
      authToken: '',
      authStatus: s.authStatus ? { ...s.authStatus, authenticated: false } : { enabled: true, authenticated: false, mode: 'ephemeral', can_change: true },
    }))
  }
  if (!res.ok) {
    throw new Error(data.error || `HTTP ${res.status}`)
  }
  return data as T
}

export const usePhantomRelayStore = create<PhantomRelayState>((set, get) => ({
  authToken: readStoredAuthToken(),
  authStatus: null,
  authChecking: true,
  authBusy: false,
  authError: '',
  wsConnected: false,
  loading: true,
  activeTab: 'nodes',
  settingsTab: 'accounts',
  telemetryTab: 'traffic',
  drawerOpen: false,
  theme: readStoredTheme(),
  resolvedTheme:
    readStoredTheme() === 'system'
      ? getSystemTheme()
      : (readStoredTheme() as ResolvedTheme),
  language: readStoredLanguage(),
  resolvedLanguage: resolveLanguage(readStoredLanguage()),
  selectedNodeId: null,
  snapshot: null,
  accounts: [],
  accountChecks: {},
  checkingAccountId: null,
  ipHistory: [],
  billingSummary: null,
  billingLoading: false,
  billingSyncing: false,
  syncingSG: false,
  preview: null,
  tunStatus: null,
  tunBusy: false,
  probeLoading: false,
  probeResult: null,
  auditPaused: false,
  toasts: [],

  setActiveTab: (tab) => set({ activeTab: tab }),
  setSettingsTab: (tab) => set({ settingsTab: tab }),
  setTelemetryTab: (tab) => set({ telemetryTab: tab }),
  toggleDrawer: () => set((s) => ({ drawerOpen: !s.drawerOpen })),
  setSelectedNodeId: (id) => set({ selectedNodeId: id }),
  toggleAuditPaused: () => set((s) => ({ auditPaused: !s.auditPaused })),
  clearTraffic: async () => {
    const t = getMessages(get().resolvedLanguage).toast
    try {
      await apiFetch('/api/v1/traffic/clear', { method: 'POST' })
      set((s) =>
        s.snapshot ? { snapshot: { ...s.snapshot, recent_connections: [] } } : s,
      )
      get().pushToast(t.trafficCleared, 'default')
    } catch (e) {
      get().pushToast(t.clearFailed((e as Error).message), 'destructive')
    }
  },

  initTheme: () => {
    const applyCurrent = () => {
      const mode = get().theme
      const resolved: ResolvedTheme = mode === 'system' ? getSystemTheme() : mode
      applyThemeToDOM(resolved)
      set({ resolvedTheme: resolved })
    }

    const initialMode = get().theme
    applyCurrent()
    void syncTauriWindowTheme(initialMode).then((nativeResolved) => {
      if (nativeResolved && get().theme === initialMode) {
        applyThemeToDOM(nativeResolved)
        set({ resolvedTheme: nativeResolved })
      }
    })

    if (typeof window === 'undefined') return () => {}
    const media = window.matchMedia('(prefers-color-scheme: dark)')
    const onChange = (e: MediaQueryListEvent) => {
      if (get().theme !== 'system') return
      const resolved: ResolvedTheme = e.matches ? 'dark' : 'light'
      applyThemeToDOM(resolved)
      set({ resolvedTheme: resolved })
    }
    media.addEventListener('change', onChange)
    return () => media.removeEventListener('change', onChange)
  },

  setTheme: (mode) => {
    if (typeof window !== 'undefined') {
      window.localStorage.setItem(THEME_STORAGE_KEY, mode)
    }
    const resolved: ResolvedTheme = mode === 'system' ? getSystemTheme() : mode
    applyThemeToDOM(resolved)
    set({ theme: mode, resolvedTheme: resolved })
    void syncTauriWindowTheme(mode).then((nativeResolved) => {
      if (nativeResolved && get().theme === mode) {
        applyThemeToDOM(nativeResolved)
        set({ resolvedTheme: nativeResolved })
      }
    })
  },

  toggleTheme: () => {
    const order: ThemeMode[] = ['system', 'light', 'dark']
    const current = get().theme
    const next = order[(order.indexOf(current) + 1) % order.length]
    get().setTheme(next)
  },

  initLanguage: () => {
    const apply = () => {
      const resolved = resolveLanguage(get().language)
      applyLanguageToDOM(resolved)
      set({ resolvedLanguage: resolved })
      void syncTauriWindowTitle(resolved)
    }
    apply()

    if (typeof window === 'undefined') return () => {}
    const onLanguageChange = () => {
      if (get().language !== 'system') return
      const resolved = getSystemLanguage()
      applyLanguageToDOM(resolved)
      set({ resolvedLanguage: resolved })
      void syncTauriWindowTitle(resolved)
    }
    window.addEventListener('languagechange', onLanguageChange)
    return () => window.removeEventListener('languagechange', onLanguageChange)
  },

  setLanguage: (mode) => {
    if (typeof window !== 'undefined') {
      window.localStorage.setItem(LANGUAGE_STORAGE_KEY, mode)
    }
    const resolved = resolveLanguage(mode)
    applyLanguageToDOM(resolved)
    set({ language: mode, resolvedLanguage: resolved })
    void syncTauriWindowTitle(resolved)
  },

  pushToast: (title, variant = 'default') => {
    const id = Math.random().toString(36).slice(2, 9)
    set((s) => ({ toasts: [...s.toasts.slice(-3), { id, title, variant }] }))
    setTimeout(() => {
      get().dismissToast(id)
    }, 3200)
  },

  dismissToast: (id) => set((s) => ({ toasts: s.toasts.filter((t) => t.id !== id) })),

  connectWS: () => {
    let ws: WebSocket | null = null
    let closed = false
    let retryTimer: ReturnType<typeof setTimeout> | null = null
    let pendingSnapshot: DashboardSnapshot | null = null
    let rafId: number | null = null
    let throttleTimer: ReturnType<typeof setTimeout> | null = null
    let lastCommitAt = 0

    const commitPending = () => {
      rafId = null
      throttleTimer = null
      const incoming = pendingSnapshot
      if (!incoming || closed) return
      if (typeof document !== 'undefined' && document.hidden) return
      pendingSnapshot = null
      lastCommitAt = Date.now()
      set((state) => {
        if (state.auditPaused && state.snapshot) {
          return {
            snapshot: {
              ...incoming,
              recent_connections: state.snapshot.recent_connections,
            },
            loading: false,
          }
        }
        return { snapshot: incoming, loading: false }
      })
    }

    const scheduleCommit = () => {
      if (closed) return
      if (typeof document !== 'undefined' && document.hidden) return
      if (rafId !== null || throttleTimer !== null) return
      const elapsed = Date.now() - lastCommitAt
      const minIntervalMs = 450
      if (elapsed >= minIntervalMs) {
        rafId = window.requestAnimationFrame(commitPending)
      } else {
        throttleTimer = setTimeout(() => {
          throttleTimer = null
          if (!closed && pendingSnapshot) {
            rafId = window.requestAnimationFrame(commitPending)
          }
        }, minIntervalMs - elapsed)
      }
    }

    const onVisibilityChange = () => {
      if (typeof document !== 'undefined' && !document.hidden && pendingSnapshot) {
        if (throttleTimer) {
          clearTimeout(throttleTimer)
          throttleTimer = null
        }
        if (rafId === null) {
          rafId = window.requestAnimationFrame(commitPending)
        }
      }
    }
    if (typeof document !== 'undefined') {
      document.addEventListener('visibilitychange', onVisibilityChange)
    }

    const open = () => {
      if (closed) return
      const currentAuth = get().authStatus
      if (currentAuth?.enabled && !currentAuth.authenticated) return
      ws = new WebSocket(wsUrl(get().authToken))
      ws.onopen = () => {
        set({ wsConnected: true, loading: false })
        if (get().accounts.length === 0 || !get().snapshot) {
          void get().fetchInitial()
        }
      }
      ws.onmessage = (ev) => {
        try {
          const msg = JSON.parse(ev.data)
          if (msg.type === 'snapshot' && msg.data) {
            // Always keep only the latest snapshot so queued frames after background/sleep
            // never replay in a fast-forward burst on the Live Traffic view.
            pendingSnapshot = msg.data as DashboardSnapshot
            scheduleCommit()
          }
        } catch {
          // ignore malformed frames
        }
      }
      ws.onclose = () => {
        set({ wsConnected: false })
        if (!closed) {
          retryTimer = setTimeout(open, 2000)
        }
      }
      ws.onerror = () => {
        ws?.close()
      }
    }

    open()
    return () => {
      closed = true
      if (typeof document !== 'undefined') {
        document.removeEventListener('visibilitychange', onVisibilityChange)
      }
      if (rafId !== null) window.cancelAnimationFrame(rafId)
      if (throttleTimer) clearTimeout(throttleTimer)
      if (retryTimer) clearTimeout(retryTimer)
      ws?.close()
    }
  },

  fetchInitial: async () => {
    try {
      const [snap, accs, tunSt, ipHist] = await Promise.all([
        apiFetch<DashboardSnapshot>('/api/v1/snapshot'),
        apiFetch<CloudAccount[]>('/api/v1/accounts'),
        apiFetch<TUNStatus>('/api/v1/tun/status').catch(() => null),
        apiFetch<IPHistoryRecord[]>('/api/v1/ip-history').catch(() => []),
      ])
      set({
        snapshot: snap,
        accounts: accs || [],
        tunStatus: tunSt,
        ipHistory: ipHist || [],
        loading: false,
      })
    } catch (e) {
      set({ loading: false })
      get().pushToast(getMessages(get().resolvedLanguage).toast.loadFailed((e as Error).message), 'destructive')
    }
  },

  fetchIPHistory: async () => {
    try {
      const list = await apiFetch<IPHistoryRecord[]>('/api/v1/ip-history')
      set({ ipHistory: list || [] })
    } catch {
      // ignore transient error
    }
  },

  deleteIPHistory: async (id) => {
    const t = getMessages(get().resolvedLanguage)
    try {
      await apiFetch(`/api/v1/ip-history/${id}`, { method: 'DELETE' })
      set((s) => ({ ipHistory: s.ipHistory.filter((item) => item.id !== id) }))
      get().pushToast(t.audit.ipDeletedToast, 'default')
    } catch (e) {
      get().pushToast(t.toast.clearFailed((e as Error).message), 'destructive')
    }
  },

  clearIPHistory: async () => {
    const t = getMessages(get().resolvedLanguage)
    try {
      await apiFetch('/api/v1/ip-history/clear', { method: 'POST' })
      set({ ipHistory: [] })
      get().pushToast(t.audit.ipClearedToast, 'default')
    } catch (e) {
      get().pushToast(t.toast.clearFailed((e as Error).message), 'destructive')
    }
  },

  fetchTUNStatus: async () => {
    try {
      const st = await apiFetch<TUNStatus>('/api/v1/tun/status')
      set({ tunStatus: st })
    } catch {
      // sidecar may still be restarting during elevation
    }
  },

  updateTUNConfig: async (cfg) => {
    const t = getMessages(get().resolvedLanguage).toast
    set({ tunBusy: true })
    try {
      const st = await apiFetch<TUNStatus>('/api/v1/tun/config', {
        method: 'PUT',
        body: JSON.stringify(cfg),
      })
      set({ tunStatus: st, tunBusy: false })
      get().pushToast(t.tunConfigSaved, 'success')
    } catch (e) {
      set({ tunBusy: false })
      get().pushToast(t.tunConfigSaveFailed((e as Error).message), 'destructive')
    }
  },

  startTUN: async () => {
    const t = getMessages(get().resolvedLanguage).toast
    set({ tunBusy: true })
    try {
      const st = await apiFetch<TUNStatus>('/api/v1/tun/start', { method: 'POST' })
      set({ tunStatus: st, tunBusy: false })
      get().pushToast(t.tunStarted(st.interface_name), 'success')
    } catch (e) {
      set({ tunBusy: false })
      await get().fetchTUNStatus()
      get().pushToast((e as Error).message, 'destructive')
    }
  },

  stopTUN: async () => {
    const t = getMessages(get().resolvedLanguage).toast
    set({ tunBusy: true })
    try {
      const st = await apiFetch<TUNStatus>('/api/v1/tun/stop', { method: 'POST' })
      set({ tunStatus: st, tunBusy: false })
      get().pushToast(t.tunStopped, 'default')
    } catch (e) {
      set({ tunBusy: false })
      get().pushToast(t.tunStopFailed((e as Error).message), 'destructive')
    }
  },

  elevateSidecarForTUN: async () => {
    const t = getMessages(get().resolvedLanguage).toast
    if (!isTauriRuntime()) {
      get().pushToast(t.tunNeedTauri, 'destructive')
      return
    }
    set({ tunBusy: true })
    try {
      await invokeTauri('restart_sidecar_elevated')
      get().pushToast(t.tunElevated, 'success')
      setTimeout(() => {
        get().fetchTUNStatus()
        set({ tunBusy: false })
      }, 2200)
    } catch (e) {
      set({ tunBusy: false })
      get().pushToast(t.tunElevateFailed(String(e)), 'destructive')
    }
  },

  fetchAccounts: async () => {
    try {
      const accs = await apiFetch<CloudAccount[]>('/api/v1/accounts')
      set({ accounts: accs || [] })
    } catch (e) {
      get().pushToast(getMessages(get().resolvedLanguage).toast.accountsFailed((e as Error).message), 'destructive')
    }
  },

  fetchPreview: async () => {
    try {
      const data = await apiFetch<ProvisionPreview>('/api/v1/provision/preview')
      set({ preview: data })
    } catch (e) {
      get().pushToast(getMessages(get().resolvedLanguage).toast.previewFailed((e as Error).message), 'destructive')
    }
  },

  scalePool: async (desiredReplicas, opts) => {
    const t = getMessages(get().resolvedLanguage).toast
    try {
      await apiFetch('/api/v1/pool/scale', {
        method: 'POST',
        body: JSON.stringify({
          desired_replicas: desiredReplicas,
          ...(opts?.region ? { region: opts.region } : {}),
          ...(opts?.account_id ? { account_id: opts.account_id } : {}),
        }),
      })
      get().pushToast(t.poolScaled(desiredReplicas), 'success')
    } catch (e) {
      get().pushToast(t.scaleFailed((e as Error).message), 'destructive')
    }
  },

  addNodes: async (req) => {
    const t = getMessages(get().resolvedLanguage).toast
    try {
      const res = await apiFetch<{
        ok: boolean
        added: number
        region: string
        desired_replicas: number
      }>('/api/v1/nodes', {
        method: 'POST',
        body: JSON.stringify(req),
      })
      get().pushToast(t.nodesAdded(res.added, res.region, res.desired_replicas), 'success')
      return true
    } catch (e) {
      get().pushToast(t.addNodesFailed((e as Error).message), 'destructive')
      return false
    }
  },

  updateConfig: async (cfg) => {
    const t = getMessages(get().resolvedLanguage).toast
    try {
      const updated = await apiFetch<PoolConfig>('/api/v1/config', {
        method: 'PUT',
        body: JSON.stringify(cfg),
      })
      set((s) =>
        s.snapshot
          ? {
              snapshot: {
                ...s.snapshot,
                pool_config: updated,
                gateway_listen_addr: updated.gateway_listen_addr || s.snapshot.gateway_listen_addr,
              },
            }
          : s,
      )
      get().pushToast(t.configSaved, 'success')
    } catch (e) {
      get().pushToast(t.configSaveFailed((e as Error).message), 'destructive')
    }
  },

  reorderNodes: async (orderedNodes) => {
    const t = getMessages(get().resolvedLanguage).toast
    // Optimistic update for crisp dnd-kit drag experience
    set((s) => {
      if (!s.snapshot) return s
      const updated = orderedNodes.map((n, i) => ({ ...n, priority: i }))
      return { snapshot: { ...s.snapshot, nodes: updated } }
    })
    try {
      await apiFetch('/api/v1/nodes/reorder', {
        method: 'POST',
        body: JSON.stringify({ ordered_ids: orderedNodes.map((n) => n.id) }),
      })
      get().pushToast(t.priorityUpdated, 'success')
    } catch (e) {
      get().pushToast(t.priorityFailed((e as Error).message), 'destructive')
    }
  },

  swapNodeIP: async (nodeId) => {
    const t = getMessages(get().resolvedLanguage).toast
    try {
      await apiFetch(`/api/v1/nodes/${nodeId}/swap-ip`, { method: 'POST' })
      get().pushToast(t.ipSwapped, 'success')
    } catch (e) {
      get().pushToast(t.ipSwapFailed((e as Error).message), 'destructive')
    }
  },

  banRotateNode: async (nodeId) => {
    const t = getMessages(get().resolvedLanguage).toast
    try {
      await apiFetch(`/api/v1/nodes/${nodeId}/ban-rotate`, { method: 'POST' })
      get().pushToast(t.banRotated, 'success')
    } catch (e) {
      get().pushToast(t.banRotateFailed((e as Error).message), 'destructive')
    }
  },

  deleteNode: async (nodeId, shrink = true) => {
    const t = getMessages(get().resolvedLanguage).toast
    try {
      await apiFetch(`/api/v1/nodes/${nodeId}?shrink=${shrink ? 'true' : 'false'}`, {
        method: 'DELETE',
      })
      get().pushToast(shrink ? t.nodeRemoved : t.nodeDeleted, 'default')
    } catch (e) {
      get().pushToast(t.nodeDeleteFailed((e as Error).message), 'destructive')
    }
  },

  emergencyDestroyAll: async () => {
    const t = getMessages(get().resolvedLanguage).toast
    try {
      const res = await apiFetch<{ destroyed: number }>('/api/v1/pool/emergency-destroy', {
        method: 'POST',
      })
      get().pushToast(t.emergencyDestroyed(res.destroyed), 'destructive')
    } catch (e) {
      get().pushToast(t.emergencyFailed((e as Error).message), 'destructive')
    }
  },

  runReaper: async () => {
    const t = getMessages(get().resolvedLanguage).toast
    try {
      const res = await apiFetch<{ reaped: number }>('/api/v1/pool/reaper?include_disabled=true', {
        method: 'POST',
      })
      get().pushToast(t.reaperDone(res.reaped), 'success')
    } catch (e) {
      get().pushToast(t.reaperFailed((e as Error).message), 'destructive')
    }
  },

  syncSecurityGroups: async () => {
    const t = getMessages(get().resolvedLanguage).toast
    set({ syncingSG: true })
    try {
      const rep = await apiFetch<SecurityGroupSyncReport>('/api/v1/security/sync', {
        method: 'POST',
      })
      set((s) => ({
        syncingSG: false,
        snapshot: s.snapshot
          ? {
              ...s.snapshot,
              local_public_ip: rep.egress.direct_ipv4 || s.snapshot.local_public_ip,
              local_overseas_ip: rep.egress.overseas_ipv4 || '',
              local_public_ipv6: rep.egress.direct_ipv6 || '',
              allowed_ingress_cidrs: rep.allowed_cidrs || [],
            }
          : s.snapshot,
      }))
      get().pushToast(
        t.sgSynced(rep.synced_targets, rep.failed_targets, (rep.allowed_cidrs || []).length),
        rep.failed_targets > 0 ? 'destructive' : 'success',
      )
    } catch (e) {
      set({ syncingSG: false })
      get().pushToast(t.sgSyncFailed((e as Error).message), 'destructive')
    }
  },

  saveAccount: async (acc) => {
    const t = getMessages(get().resolvedLanguage).toast
    try {
      const method = acc.id ? 'PUT' : 'POST'
      const path = acc.id ? `/api/v1/accounts/${acc.id}` : '/api/v1/accounts'
      await apiFetch(path, { method, body: JSON.stringify(acc) })
      await get().fetchAccounts()
      get().pushToast(t.accountSaved, 'success')
    } catch (e) {
      get().pushToast(t.accountSaveFailed((e as Error).message), 'destructive')
    }
  },

  deleteAccount: async (id) => {
    const t = getMessages(get().resolvedLanguage).toast
    try {
      await apiFetch(`/api/v1/accounts/${id}`, { method: 'DELETE' })
      await get().fetchAccounts()
      get().pushToast(t.accountDeleted, 'default')
    } catch (e) {
      get().pushToast(t.accountDeleteFailed((e as Error).message), 'destructive')
    }
  },

  checkAccount: async (id) => {
    const t = getMessages(get().resolvedLanguage).toast
    set({ checkingAccountId: id })
    try {
      const res = await apiFetch<AccountCheckResult>(`/api/v1/accounts/${id}/check`, {
        method: 'POST',
      })
      set((s) => ({
        checkingAccountId: null,
        accountChecks: { ...s.accountChecks, [id]: res },
      }))
      if (res.ok) {
        const bal =
          res.available_amount !== undefined
            ? ` · ${res.currency === 'CNY' ? '¥' : ''}${res.available_amount.toFixed(2)}`
            : ''
        get().pushToast(t.accountCheckOk(`${res.message}${bal}`), 'success')
      } else {
        get().pushToast(t.accountCheckFailed(res.message), 'destructive')
      }
    } catch (e) {
      set({ checkingAccountId: null })
      get().pushToast(t.accountCheckFailed((e as Error).message), 'destructive')
    }
  },

  fetchAccountRegions: async (req) => {
    const t = getMessages(get().resolvedLanguage).toast
    try {
      const res = await apiFetch<{ regions: RegionInfo[] }>('/api/v1/accounts/regions', {
        method: 'POST',
        body: JSON.stringify(req),
      })
      const list = res.regions || []
      get().pushToast(t.regionsFetched(list.length), 'success')
      return list
    } catch (e) {
      get().pushToast(t.regionsFetchFailed((e as Error).message), 'destructive')
      return []
    }
  },

  checkAccountSpot: async (req) => {
    try {
      const res = await apiFetch<SpotCheckResult>('/api/v1/accounts/spot-check', {
        method: 'POST',
        body: JSON.stringify(req),
      })
      get().pushToast(res.message, res.supported ? 'success' : 'default')
      return res
    } catch (e) {
      get().pushToast((e as Error).message, 'destructive')
      return null
    }
  },

  runProbe: async (req) => {
    const t = getMessages(get().resolvedLanguage).toast
    set({ probeLoading: true })
    try {
      const res = await apiFetch<ProbeResponse>('/api/v1/tools/probe', {
        method: 'POST',
        body: JSON.stringify(req),
      })
      set({ probeResult: res, probeLoading: false })
      get().pushToast(t.probeDone(res.total_ms), 'success')
    } catch (e) {
      set({ probeLoading: false })
      get().pushToast(t.probeFailed((e as Error).message), 'destructive')
    }
  },

  fetchBillingSummary: async (days = 14) => {
    set({ billingLoading: true })
    try {
      const res = await apiFetch<BillingSummary>(`/api/v1/billing/summary?days=${days}&limit=200`)
      set({ billingSummary: res, billingLoading: false })
    } catch (e) {
      set({ billingLoading: false })
      get().pushToast((e as Error).message, 'destructive')
    }
  },

  updateBillingBudget: async (req) => {
    const bm = getBillingMessages(get().resolvedLanguage)
    try {
      const res = await apiFetch<BillingSummary>('/api/v1/billing/budget', {
        method: 'PUT',
        body: JSON.stringify(req),
      })
      set({ billingSummary: res })
      get().pushToast(bm.toastBudgetUpdated, 'success')
    } catch (e) {
      get().pushToast((e as Error).message, 'destructive')
    }
  },

  clearBillingHistory: async () => {
    const bm = getBillingMessages(get().resolvedLanguage)
    try {
      await apiFetch('/api/v1/billing/clear', { method: 'POST' })
      await get().fetchBillingSummary()
      get().pushToast(bm.toastHistoryCleared, 'success')
    } catch (e) {
      get().pushToast((e as Error).message, 'destructive')
    }
  },

  syncCloudBilling: async () => {
    const bm = getBillingMessages(get().resolvedLanguage)
    set({ billingSyncing: true })
    try {
      const res = await apiFetch<BillingSummary>('/api/v1/billing/sync-cloud', { method: 'POST' })
      set({ billingSummary: res, billingSyncing: false })
      get().pushToast(bm.toastCloudSynced, 'success')
    } catch (e) {
      set({ billingSyncing: false })
      get().pushToast((e as Error).message, 'destructive')
    }
  },

  checkAuthStatus: async () => {
    set({ authChecking: true })
    for (let attempt = 0; attempt < 8; attempt++) {
      try {
        const st = await apiFetch<AuthStatus>('/api/v1/auth/status')
        if (st.enabled && !st.authenticated && get().authToken) {
          writeStoredAuthToken('')
          set({ authToken: '' })
        }
        set({ authStatus: st, authChecking: false, authError: '' })
        return st
      } catch {
        // Sidecar may still be warming up on first launch; retry briefly
        await new Promise((r) => setTimeout(r, 350))
      }
    }
    set({ authChecking: false })
    return null
  },

  loginConsole: async (password) => {
    set({ authBusy: true, authError: '' })
    try {
      const res = await apiFetch<{ token: string; status: AuthStatus }>('/api/v1/auth/login', {
        method: 'POST',
        body: JSON.stringify({ password }),
      })
      writeStoredAuthToken(res.token || '')
      set({
        authToken: res.token || '',
        authStatus: res.status || { enabled: true, authenticated: true, mode: 'ephemeral', can_change: true },
        authBusy: false,
        authError: '',
      })
      return true
    } catch (e) {
      const msg = (e as Error).message
      set({ authBusy: false, authError: msg })
      return false
    }
  },

  logoutConsole: async () => {
    const am = getAuthMessages(get().resolvedLanguage)
    try {
      await apiFetch('/api/v1/auth/logout', { method: 'POST' })
    } catch {
      // ignore
    }
    writeStoredAuthToken('')
    set((s) => ({
      authToken: '',
      authStatus: s.authStatus ? { ...s.authStatus, authenticated: false } : null,
      wsConnected: false,
    }))
    get().pushToast(am.lockedToast, 'default')
  },

  updateConsolePassword: async (req) => {
    const am = getAuthMessages(get().resolvedLanguage)
    try {
      const res = await apiFetch<{ ok: boolean; new_password?: string; status?: AuthStatus }>(
        '/api/v1/auth/password',
        {
          method: 'PUT',
          body: JSON.stringify(req),
        },
      )
      if (res.status) {
        set({ authStatus: res.status })
      }
      get().pushToast(
        req.action === 'reset-random' ? am.switchedRandomToast : am.fixedSavedToast,
        'success',
      )
      return { ok: true, new_password: res.new_password }
    } catch (e) {
      const msg = (e as Error).message
      get().pushToast(msg, 'destructive')
      return { ok: false, error: msg }
    }
  },

  exportBillingCSV: async () => {
    try {
      const token = get().authToken
      const headers: Record<string, string> = {}
      if (token) {
        headers.Authorization = `Bearer ${token}`
      }
      const res = await fetch(apiUrl('/api/v1/billing/export'), { headers })
      if (!res.ok) {
        throw new Error(`HTTP ${res.status}`)
      }
      const blob = await res.blob()
      const url = URL.createObjectURL(blob)
      const a = document.createElement('a')
      a.href = url
      a.download = `phantomrelay-billing-${new Date().toISOString().slice(0, 10)}.csv`
      document.body.appendChild(a)
      a.click()
      a.remove()
      URL.revokeObjectURL(url)
    } catch (e) {
      get().pushToast((e as Error).message, 'destructive')
    }
  },
}))

export function useI18n() {
  const language = usePhantomRelayStore((s) => s.language)
  const resolvedLanguage = usePhantomRelayStore((s) => s.resolvedLanguage)
  const setLanguage = usePhantomRelayStore((s) => s.setLanguage)
  return {
    language,
    resolvedLanguage,
    setLanguage,
    t: getMessages(resolvedLanguage),
  }
}
