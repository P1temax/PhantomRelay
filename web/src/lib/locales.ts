import type { ResolvedLanguage } from './i18n'

export function localeTagFor(lang: ResolvedLanguage): string {
  switch (lang) {
    case 'zh':
      return 'zh-CN'
    case 'zh-TW':
      return 'zh-TW'
    case 'ja':
      return 'ja-JP'
    case 'ko':
      return 'ko-KR'
    default:
      return 'en-US'
  }
}

export function shortLabelFor(lang: ResolvedLanguage): string {
  switch (lang) {
    case 'zh':
      return '简中'
    case 'zh-TW':
      return '繁中'
    case 'ja':
      return '日本語'
    case 'ko':
      return '한국어'
    default:
      return 'EN'
  }
}
