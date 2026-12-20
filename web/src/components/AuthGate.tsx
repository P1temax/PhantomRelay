import { useState, type FormEvent } from 'react'
import { Eye, EyeOff, FolderKey, KeyRound, Lock, ShieldCheck, Terminal } from 'lucide-react'
import logoImg from '@/assets/logo.png'
import { isTauriRuntime } from '@/lib/env'
import { getAuthMessages } from '@/lib/authI18n'
import { useI18n, usePhantomRelayStore } from '@/store/usePhantomRelayStore'
import { Button, Card, Input, Label } from '@/components/ui/primitives'

export function AuthGate() {
  const { authStatus, authBusy, authError, loginConsole } = usePhantomRelayStore()
  const { resolvedLanguage } = useI18n()
  const am = getAuthMessages(resolvedLanguage)

  const [password, setPassword] = useState('')
  const [showPassword, setShowPassword] = useState(false)

  const handleSubmit = async (e: FormEvent) => {
    e.preventDefault()
    if (!password.trim() || authBusy) return
    const ok = await loginConsole(password)
    if (ok) {
      setPassword('')
    }
  }

  const mode = authStatus?.mode || 'ephemeral'

  return (
    <div className="flex flex-1 items-center justify-center bg-background p-6">
      <Card className="w-full max-w-md border-border/80 bg-card/90 p-6 shadow-xl backdrop-blur-md space-y-5">
        <div className="flex flex-col items-center text-center space-y-2.5">
          <div className="flex h-12 w-12 items-center justify-center rounded-2xl border border-border/80 bg-background/80 shadow-xs">
            <img src={logoImg} alt="PhantomRelay" className="h-8 w-8 object-contain" />
          </div>
          <div className="space-y-1">
            <h1 className="text-base font-semibold tracking-tight text-foreground">
              {am.title}
            </h1>
            <p className="text-xs text-muted-foreground">{am.subtitle}</p>
          </div>
        </div>

        <form onSubmit={handleSubmit} className="space-y-3.5">
          <div className="space-y-1.5">
            <Label htmlFor="console-password">{am.passwordLabel}</Label>
            <div className="relative">
              <Input
                id="console-password"
                type={showPassword ? 'text' : 'password'}
                value={password}
                onChange={(e) => setPassword(e.target.value)}
                placeholder={am.passwordPlaceholder}
                autoFocus
                autoComplete="current-password"
                className="pr-9 font-mono"
              />
              <button
                type="button"
                onClick={() => setShowPassword((v) => !v)}
                className="absolute right-2.5 top-1/2 -translate-y-1/2 text-muted-foreground hover:text-foreground cursor-pointer"
                tabIndex={-1}
              >
                {showPassword ? <EyeOff className="h-3.5 w-3.5" /> : <Eye className="h-3.5 w-3.5" />}
              </button>
            </div>
          </div>

          {authError && (
            <div className="rounded-md border border-destructive/40 bg-destructive/10 px-3 py-2 text-xs text-destructive">
              {authError}
            </div>
          )}

          <Button type="submit" className="w-full" disabled={authBusy || !password.trim()}>
            {authBusy ? (
              <>
                <Lock className="h-3.5 w-3.5 animate-pulse" />
                {am.unlockingBtn}
              </>
            ) : (
              <>
                <KeyRound className="h-3.5 w-3.5" />
                {am.unlockBtn}
              </>
            )}
          </Button>
        </form>

        {/* Contextual location / recovery hint */}
        {mode === 'ephemeral' && (
          <div className="rounded-lg border border-border/70 bg-background/60 p-3 space-y-1.5 text-[11px] text-muted-foreground">
            <div className="flex items-center gap-1.5 font-medium text-foreground">
              <FolderKey className="h-3.5 w-3.5 text-primary shrink-0" />
              <span>{am.fileHintTitle}</span>
            </div>
            {authStatus?.password_file_hint && (
              <div className="break-all rounded bg-muted/60 px-2 py-1 font-mono text-[10px] text-foreground">
                {authStatus.password_file_hint}
              </div>
            )}
            {isTauriRuntime() && (
              <div className="text-[11px] text-sky-600 dark:text-sky-400">{am.trayHint}</div>
            )}
          </div>
        )}

        {mode === 'fixed' && (
          <div className="rounded-lg border border-border/70 bg-background/60 p-3 space-y-1 text-[11px] text-muted-foreground">
            <div className="flex items-center gap-1.5 font-medium text-foreground">
              <Terminal className="h-3.5 w-3.5 text-amber-500 shrink-0" />
              <span>{am.recoveryTitle}</span>
            </div>
            <p className="font-mono text-[10px] leading-relaxed">{am.fixedRecoveryHint}</p>
          </div>
        )}

        {mode === 'override' && (
          <div className="rounded-lg border border-border/70 bg-background/60 p-3 flex items-start gap-2 text-[11px] text-muted-foreground">
            <ShieldCheck className="h-3.5 w-3.5 text-emerald-500 shrink-0 mt-0.5" />
            <span>{am.overrideHint}</span>
          </div>
        )}
      </Card>
    </div>
  )
}
