import { useEffect, useState } from 'react'
import { Check, Code2, Copy, RefreshCw, Terminal } from 'lucide-react'
import { useI18n, usePhantomRelayStore } from '@/store/usePhantomRelayStore'
import { Badge, Button, Card } from '@/components/ui/primitives'

export function TemplatesView() {
  const { preview, fetchPreview, pushToast } = usePhantomRelayStore()
  const { t } = useI18n()
  const [copied, setCopied] = useState<'sb' | 'ci' | null>(null)

  useEffect(() => {
    fetchPreview()
  }, [fetchPreview])

  const copyBlock = (which: 'sb' | 'ci', content: string) => {
    navigator.clipboard.writeText(content)
    setCopied(which)
    pushToast(t.toast.templateCopied, 'success')
    setTimeout(() => setCopied(null), 1500)
  }

  return (
    <div className="space-y-4">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <p className="max-w-2xl text-xs text-muted-foreground">{t.templates.subtitle}</p>
        <div className="flex items-center gap-2">
          {preview && (
            <Badge variant="info" className="font-mono">
              {t.templates.currentProtocol(preview.protocol)}
            </Badge>
          )}
          <Button variant="outline" size="sm" onClick={fetchPreview}>
            <RefreshCw className="h-3 w-3" />
            {t.templates.refreshBtn}
          </Button>
        </div>
      </div>

      <div className="grid grid-cols-1 gap-4 lg:grid-cols-2">
        <Card className="flex flex-col overflow-hidden border-border/80 bg-card/75">
          <div className="flex items-center justify-between border-b border-border/70 bg-muted/25 px-3.5 py-2.5">
            <div className="flex items-center gap-2 text-xs font-semibold">
              <Code2 className="h-3.5 w-3.5 text-primary" />
              {t.templates.sbCardTitle}
            </div>
            <Button
              variant="ghost"
              size="sm"
              onClick={() => preview && copyBlock('sb', preview.singbox_config)}
            >
              {copied === 'sb' ? <Check className="h-3 w-3 text-emerald-500" /> : <Copy className="h-3 w-3" />}
              {t.templates.copy}
            </Button>
          </div>
          <pre className="flex-1 overflow-auto bg-background/60 p-3.5 font-mono text-[11px] leading-relaxed text-foreground/90 max-h-[520px]">
            {preview?.singbox_config || t.templates.loading}
          </pre>
        </Card>

        <Card className="flex flex-col overflow-hidden border-border/80 bg-card/75">
          <div className="flex items-center justify-between border-b border-border/70 bg-muted/25 px-3.5 py-2.5">
            <div className="flex items-center gap-2 text-xs font-semibold">
              <Terminal className="h-3.5 w-3.5 text-emerald-500" />
              {t.templates.ciCardTitle}
            </div>
            <Button
              variant="ghost"
              size="sm"
              onClick={() => preview && copyBlock('ci', preview.cloud_init)}
            >
              {copied === 'ci' ? <Check className="h-3 w-3 text-emerald-500" /> : <Copy className="h-3 w-3" />}
              {t.templates.copy}
            </Button>
          </div>
          <pre className="flex-1 overflow-auto bg-background/60 p-3.5 font-mono text-[11px] leading-relaxed text-foreground/90 max-h-[520px]">
            {preview?.cloud_init || t.templates.loading}
          </pre>
        </Card>
      </div>
    </div>
  )
}
