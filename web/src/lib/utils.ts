import { type ClassValue, clsx } from 'clsx'
import { twMerge } from 'tailwind-merge'
import type { ResolvedLanguage } from './i18n'
import { localeTagFor } from './locales'

export function cn(...inputs: ClassValue[]) {
  return twMerge(clsx(inputs))
}

export function formatBytes(bytes: number): string {
  if (!bytes || bytes <= 0) return '0 B'
  const units = ['B', 'KB', 'MB', 'GB', 'TB']
  let i = 0
  let v = bytes
  while (v >= 1024 && i < units.length - 1) {
    v /= 1024
    i++
  }
  return `${v < 10 && i > 0 ? v.toFixed(1) : Math.round(v)} ${units[i]}`
}

export function formatTTLRemaining(isoDate: string, expiredLabel = '到期'): string {
  if (!isoDate) return '--'
  const diffMs = new Date(isoDate).getTime() - Date.now()
  if (diffMs <= 0) return expiredLabel
  const mins = Math.floor(diffMs / 60000)
  const hrs = Math.floor(mins / 60)
  const remMins = mins % 60
  if (hrs > 0) return `${hrs}h ${remMins}m`
  return `${remMins}m`
}

export function formatTimeShort(isoDate: string, lang: ResolvedLanguage = 'zh'): string {
  if (!isoDate) return '--:--:--'
  const d = new Date(isoDate)
  return d.toLocaleTimeString(localeTagFor(lang), { hour12: false })
}

export function formatDateTimeShort(isoDate: string, lang: ResolvedLanguage = 'zh'): string {
  if (!isoDate) return '--'
  const d = new Date(isoDate)
  return d.toLocaleString(localeTagFor(lang), {
    month: '2-digit',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
    hour12: false,
  })
}

export function formatUptime(sec: number): string {
  if (!sec || sec < 0) return '0s'
  const h = Math.floor(sec / 3600)
  const m = Math.floor((sec % 3600) / 60)
  const s = sec % 60
  if (h > 0) return `${h}h ${m}m`
  if (m > 0) return `${m}m ${s}s`
  return `${s}s`
}
