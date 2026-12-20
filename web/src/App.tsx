import { useEffect } from 'react'
import * as DropdownMenu from '@radix-ui/react-dropdown-menu'
import { AnimatePresence, motion } from 'motion/react'
import {
  Check,
  ChevronDown,
  Copy,
  Languages,
  Lock,
  Monitor,
  Moon,
  Radio,
  Sun,
  X,
} from 'lucide-react'
import logoImg from '@/assets/logo.png'
import { isTauriRuntime } from '@/lib/env'
import { getAuthMessages } from '@/lib/authI18n'
import { useI18n, usePhantomRelayStore } from '@/store/usePhantomRelayStore'
import type { LanguageMode } from '@/lib/i18n'
import { shortLabelFor } from '@/lib/locales'
import { AuthGate } from '@/components/AuthGate'
import { SidebarPanel } from '@/components/SidebarPanel'
import { NodePoolView } from '@/components/NodePoolView'
import { TunPanelView } from '@/components/TunPanelView'
import { LiveAuditView } from '@/components/LiveAuditView'
import { BillingView } from '@/components/BillingView'
import { ProbeLabView } from '@/components/ProbeLabView'
import {
  AccountsPageView,
  PolicySettingsView,
  TemplatesPageView,
} from '@/components/SettingsView'
import { TelemetryPanel } from '@/components/TelemetryPanel'
import { Button } from '@/components/ui/primitives'
import { cn } from '@/lib/utils'

export function App() {
  const {
    activeTab,
    snapshot,
    authStatus,
    authChecking,
    checkAuthStatus,
    logoutConsole,
    theme,
    resolvedTheme,
    initTheme,
    toggleTheme,
    initLanguage,
    toasts,
    dismissToast,
    pushToast,
    connectWS,
    fetchInitial,
  } = usePhantomRelayStore()
  const { t, language, resolvedLanguage, setLanguage } = useI18n()
  const am = getAuthMessages(resolvedLanguage)

  const isLocked = Boolean(authStatus?.enabled && !authStatus.authenticated)
  const isReady = !authChecking && !isLocked

  useEffect(() => {
    const stopThemeSync = initTheme()
    const stopLangSync = initLanguage()
    void checkAuthStatus()
    return () => {
      stopThemeSync()
      stopLangSync()
    }
  }, [initTheme, initLanguage, checkAuthStatus])

  useEffect(() => {
    if (!isReady) return
    void fetchInitial()
    const disconnect = connectWS()
    return () => {
      disconnect()
    }
  }, [isReady, fetchInitial, connectWS])

  const langOptions: { value: LanguageMode; label: string }[] = [
    {
      value: 'system',
      label: `${t.app.langFollowSystem} (${shortLabelFor(resolvedLanguage)})`,
    },
    { value: 'zh', label: t.app.langZh },
    { value: 'zh-TW', label: t.app.langZhTW },
    { value: 'en', label: t.app.langEn },
    { value: 'ja', label: t.app.langJa },
    { value: 'ko', label: t.app.langKo },
  ]

  const cfg = snapshot?.pool_config
  const gwAddr = snapshot?.gateway_listen_addr || cfg?.gateway_listen_addr || '127.0.0.1:1080'
  const token = cfg?.gateway_token || 'token'

  const endpoints = [
    { key: 'hash', label: t.sidebar.epHash, uri: `socks5://hash:${token}@${gwAddr}` },
    { key: 'rr', label: t.sidebar.epRr, uri: `http://rr:${token}@${gwAddr}` },
    { key: 'sticky', label: t.sidebar.epSticky, uri: `http://sticky-burp:${token}@${gwAddr}` },
  ]

  const copyUri = (uri: string) => {
    navigator.clipboard.writeText(uri)
    pushToast(t.toast.proxyUriCopied, 'success')
  }

  const isMacTauri =
    isTauriRuntime() && typeof navigator !== 'undefined' && /mac/i.test(navigator.userAgent)

  return (
    <div className="flex h-screen w-screen flex-col overflow-hidden bg-background text-foreground">
      {/* Unified macOS Overlay Titlebar & Header */}
      <header
        data-tauri-drag-region
        className={cn(
          'flex h-10 shrink-0 select-none items-center justify-between border-b border-border/80 bg-card/70 pr-3.5 backdrop-blur-md',
          isMacTauri ? 'pl-[78px]' : 'pl-3.5',
        )}
      >
        <div data-tauri-drag-region className="flex items-center gap-2">
          <img
            data-tauri-drag-region
            src={logoImg}
            alt="PhantomRelay"
            className="h-5 w-5 shrink-0 object-contain pointer-events-none"
          />
          <span
            data-tauri-drag-region
            className="text-[13px] font-semibold tracking-tight text-foreground"
          >
            PhantomRelay
          </span>
        </div>

        <div data-tauri-drag-region className="flex-1 self-stretch" />

        <div className="flex items-center gap-1.5">
          {/* Quick-copy Local Gateway Dropdown (hidden while locked) */}
          {isReady && (
          <DropdownMenu.Root>
            <DropdownMenu.Trigger asChild>
              <Button
                variant="outline"
                size="sm"
                className="h-7 gap-1.5 border-border/80 bg-background/60 px-2.5 font-mono text-[11px] text-muted-foreground hover:text-foreground"
                title={t.app.gatewayMenuTitle}
              >
                <Radio className="h-3 w-3 text-primary" />
                <span>{gwAddr}</span>
                <ChevronDown className="h-3 w-3 opacity-60" />
              </Button>
            </DropdownMenu.Trigger>
            <DropdownMenu.Portal>
              <DropdownMenu.Content
                align="end"
                sideOffset={6}
                className="z-50 w-72 rounded-lg border border-border bg-popover p-1.5 text-popover-foreground shadow-xl"
              >
                <div className="px-2 py-1 text-[10px] font-semibold uppercase tracking-wider text-muted-foreground">
                  {t.sidebar.mixedEndpoints}
                </div>
                {endpoints.map((ep) => (
                  <DropdownMenu.Item
                    key={ep.key}
                    onSelect={() => copyUri(ep.uri)}
                    className="flex cursor-pointer items-center justify-between gap-2 rounded-md px-2 py-1.5 outline-none transition-colors hover:bg-accent focus:bg-accent"
                  >
                    <div className="min-w-0">
                      <div className="text-[11px] font-medium text-foreground">{ep.label}</div>
                      <div className="truncate font-mono text-[10px] text-muted-foreground">
                        {ep.uri}
                      </div>
                    </div>
                    <Copy className="h-3 w-3 shrink-0 text-muted-foreground" />
                  </DropdownMenu.Item>
                ))}
              </DropdownMenu.Content>
            </DropdownMenu.Portal>
          </DropdownMenu.Root>
          )}

          {/* Language Selector */}
          <DropdownMenu.Root>
            <DropdownMenu.Trigger asChild>
              <Button
                variant="ghost"
                size="sm"
                className="h-7 gap-1 px-2 text-[11px] text-muted-foreground hover:text-foreground"
                title={t.app.langTooltip}
              >
                <Languages className="h-3.5 w-3.5" />
                <span className="font-mono text-[10px]">
                  {language === 'system' ? t.app.langAutoShort : shortLabelFor(resolvedLanguage)}
                </span>
              </Button>
            </DropdownMenu.Trigger>
            <DropdownMenu.Portal>
              <DropdownMenu.Content
                align="end"
                sideOffset={6}
                className="z-50 min-w-[168px] rounded-lg border border-border bg-popover p-1 text-popover-foreground shadow-xl"
              >
                {langOptions.map((opt) => (
                  <DropdownMenu.Item
                    key={opt.value}
                    onSelect={() => setLanguage(opt.value)}
                    className="flex cursor-pointer items-center justify-between gap-2 rounded-md px-2 py-1.5 text-xs outline-none transition-colors hover:bg-accent hover:text-accent-foreground focus:bg-accent focus:text-accent-foreground"
                  >
                    <span>{opt.label}</span>
                    {language === opt.value && <Check className="h-3.5 w-3.5 text-primary" />}
                  </DropdownMenu.Item>
                ))}
              </DropdownMenu.Content>
            </DropdownMenu.Portal>
          </DropdownMenu.Root>

          {/* Lock Console Button (when password auth is active & unlocked) */}
          {isReady && authStatus?.enabled && (
            <Button
              variant="ghost"
              size="icon"
              className="text-muted-foreground hover:text-foreground"
              onClick={() => void logoutConsole()}
              title={am.lockConsoleTitle}
            >
              <Lock className="h-3.5 w-3.5" />
            </Button>
          )}

          {/* Theme Switcher */}
          <Button
            variant="ghost"
            size="icon"
            className="text-muted-foreground hover:text-foreground"
            onClick={toggleTheme}
            title={
              theme === 'system'
                ? t.app.themeSystem(resolvedTheme)
                : theme === 'dark'
                  ? t.app.themeDark
                  : t.app.themeLight
            }
          >
            {theme === 'system' ? (
              <Monitor className="h-3.5 w-3.5" />
            ) : theme === 'dark' ? (
              <Moon className="h-3.5 w-3.5" />
            ) : (
              <Sun className="h-3.5 w-3.5" />
            )}
          </Button>
        </div>
      </header>

      {/* Main Content Area: Auth Gate when locked, otherwise Clean Sidebar + Workspace */}
      {authChecking ? (
        <div className="flex flex-1 items-center justify-center text-xs text-muted-foreground">
          PhantomRelay...
        </div>
      ) : isLocked ? (
        <AuthGate />
      ) : (
        <>
          <div className="flex flex-1 min-h-0 overflow-hidden">
            <aside className="w-[204px] shrink-0 border-r border-border/80 bg-card/40">
              <SidebarPanel />
            </aside>

            <main className="flex flex-1 flex-col min-w-0 overflow-hidden bg-background">
              <div className="flex-1 min-h-0 overflow-hidden">
                <AnimatePresence mode="wait">
                  <motion.div
                    key={activeTab}
                    initial={{ opacity: 0, y: 4 }}
                    animate={{ opacity: 1, y: 0 }}
                    exit={{ opacity: 0, y: -4 }}
                    transition={{ duration: 0.12 }}
                    className="h-full overflow-hidden"
                  >
                    {activeTab === 'nodes' && <NodePoolView />}
                    {activeTab === 'tun' && <TunPanelView />}
                    {activeTab === 'lab' && <ProbeLabView />}
                    {activeTab === 'audit' && <LiveAuditView mode="traffic" />}
                    {activeTab === 'ip-history' && <LiveAuditView mode="ips" />}
                    {activeTab === 'events' && <LiveAuditView mode="events" />}
                    {activeTab === 'billing' && <BillingView />}
                    {activeTab === 'accounts' && <AccountsPageView />}
                    {activeTab === 'policy' && <PolicySettingsView />}
                    {activeTab === 'templates' && <TemplatesPageView />}
                  </motion.div>
                </AnimatePresence>
              </div>
            </main>
          </div>

          {/* Collapsible Bottom Console & Status Bar */}
          <TelemetryPanel />
        </>
      )}

      {/* Motion Animated Toast Stack */}
      <div className="pointer-events-none fixed bottom-10 right-4 z-50 flex flex-col gap-2">
        <AnimatePresence>
          {toasts.map((toast) => (
            <motion.div
              key={toast.id}
              initial={{ opacity: 0, y: 10, scale: 0.96 }}
              animate={{ opacity: 1, y: 0, scale: 1 }}
              exit={{ opacity: 0, y: 6, scale: 0.96 }}
              transition={{ duration: 0.15 }}
              className={cn(
                'pointer-events-auto flex items-center gap-2 rounded-lg border px-3 py-2 text-xs shadow-lg backdrop-blur-md',
                toast.variant === 'destructive'
                  ? 'border-destructive/40 bg-destructive/15 text-destructive'
                  : toast.variant === 'success'
                    ? 'border-emerald-500/35 bg-card/95 text-foreground'
                    : 'border-border bg-card/95 text-foreground',
              )}
            >
              <span>{toast.title}</span>
              <button
                onClick={() => dismissToast(toast.id)}
                className="ml-1 rounded p-0.5 text-muted-foreground hover:text-foreground cursor-pointer"
              >
                <X className="h-3 w-3" />
              </button>
            </motion.div>
          ))}
        </AnimatePresence>
      </div>
    </div>
  )
}

export default App
