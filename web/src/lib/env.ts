declare global {
  interface Window {
    __TAURI_INTERNALS__?: {
      invoke: <T = unknown>(cmd: string, args?: Record<string, unknown>) => Promise<T>
    }
  }
}

export const TAURI_SIDECAR_HTTP = 'http://127.0.0.1:18088'
export const TAURI_SIDECAR_WS = 'ws://127.0.0.1:18088/ws'

export function isTauriRuntime(): boolean {
  return typeof window !== 'undefined' && typeof window.__TAURI_INTERNALS__?.invoke === 'function'
}

export function apiUrl(path: string): string {
  if (isTauriRuntime()) {
    return `${TAURI_SIDECAR_HTTP}${path}`
  }
  return path
}

export function wsUrl(token?: string | null): string {
  const base = isTauriRuntime()
    ? TAURI_SIDECAR_WS
    : `${window.location.protocol === 'https:' ? 'wss:' : 'ws:'}//${window.location.host}/ws`
  if (token) {
    return `${base}?token=${encodeURIComponent(token)}`
  }
  return base
}

export async function invokeTauri<T = unknown>(
  cmd: string,
  args?: Record<string, unknown>,
): Promise<T> {
  if (!isTauriRuntime()) {
    throw new Error('当前非 Tauri 桌面客户端环境')
  }
  return window.__TAURI_INTERNALS__!.invoke<T>(cmd, args)
}
