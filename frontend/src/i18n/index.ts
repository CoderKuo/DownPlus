import { createInstance } from 'i18next'
import { useSyncExternalStore } from 'react'
import { english } from './en-US'
import { traditional } from './zh-TW'
import { japanese, korean } from './ja-ko'

// Use endonyms for new options so users can always find their language again.
export const localeOptions = [
  { value: 'zh-CN', label: '简体中文' },
  { value: 'en-US', label: 'English (US)' },
  { value: 'zh-TW', label: '繁體中文' },
  { value: 'ja-JP', label: '日本語' },
  { value: 'ko-KR', label: '한국어' },
] as const
export type Locale = typeof localeOptions[number]['value']
export function isLocale(value: unknown): value is Locale {
  return localeOptions.some(option => option.value === value)
}

const i18n = createInstance()
// Resources are bundled. Only the desktop settings service persists a locale.
// Missing Japanese/Korean messages use English, then the source phrase itself.
void i18n.init({
  lng: 'zh-CN', supportedLngs: localeOptions.map(option => option.value), load: 'currentOnly',
  initAsync: false, fallbackLng: { 'ja-JP': ['en-US'], 'ko-KR': ['en-US'], default: [] },
  keySeparator: false, nsSeparator: false,
  resources: {
    'zh-CN': { translation: {} }, 'en-US': { translation: english },
    'zh-TW': { translation: traditional }, 'ja-JP': { translation: japanese }, 'ko-KR': { translation: korean },
  },
})

const tables = new Set<() => void>()
const listeners = new Set<() => void>()
const current = () => i18n.language as Locale

function subscribe(listener: () => void) {
  listeners.add(listener)
  return () => { listeners.delete(listener) }
}

export function useLocale() {
  return useSyncExternalStore(subscribe, current, current)
}

export function setLocale(locale: Locale): void {
  if (!isLocale(locale) || current() === locale) return
  // Bundled resources and synchronous init make new labels available to event
  // handlers immediately, even before React commits the next render.
  void i18n.changeLanguage(locale)
  for (const refresh of tables) refresh()
  for (const listener of listeners) listener()
}

// Vite registers only module-scope display tables (e.g. statuses and actions).
// Rebuild in declaration order before React reads any dependent tables.
export function bindLabels(refresh: () => void, hot?: ImportMeta['hot']) {
  refresh()
  tables.add(refresh)
  if (hot) hot.dispose(() => tables.delete(refresh))
}

// Never hand a file name, URL or other interpolated data to a translation engine.
// Substitute numbered slots once, as plain text for React, not markup or code.
export function t(key: string, ...values: unknown[]): string {
  const count = typeof values[0] === 'number' ? values[0] : undefined
  const pattern = current() === 'zh-CN' ? key : i18n.t(key, { count, skipInterpolation: true })
  return values.length ? pattern.replace(/\{(\d+)\}/g, (_, index) => String(values[index] ?? '')) : pattern
}

export { current as getLocale }
