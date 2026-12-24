import { create } from 'zustand'
import { readPreference, writePreference } from './preferences'

export const accents = ['#2563eb', '#007665', '#536d22', '#ae490e', '#b72b60', '#7742b7'] as const
export const surfaces = ['classic', 'mist', 'linen', 'sage'] as const
export type AppearanceSettings = {
  accent: string
  background: typeof surfaces[number]
  radius: number
  compact: boolean
}
export const defaults: AppearanceSettings = { accent: accents[0], background: 'classic', radius: 6, compact: false }
const key = 'downplus.appearance.v1'

export function readAppearance(input: unknown): AppearanceSettings {
  const raw = input as Partial<AppearanceSettings> | null
  return {
    accent: typeof raw?.accent === 'string' && /^#[0-9a-f]{6}$/i.test(raw.accent) ? raw.accent.toLowerCase() : defaults.accent,
    background: raw?.background && surfaces.includes(raw.background) ? raw.background : defaults.background,
    radius: typeof raw?.radius === 'number' && Number.isInteger(raw.radius) && raw.radius >= 0 && raw.radius <= 16
      ? raw.radius : defaults.radius,
    compact: raw?.compact === true,
  }
}

// Preserve the selected hue, adjusting lightness only where contrast requires
// it. Primary buttons retain white text even for near-white custom colors.
function contrastTone(hex: string, dark: boolean) {
  const channels = [1, 3, 5].map(start => parseInt(hex.slice(start, start + 2), 16))
  for (let step = 0; step <= 100; step++) {
    const rgb = channels.map(channel => Math.round(channel + ((dark ? 255 : 0) - channel) * step / 100))
    const linear = rgb.map(channel => {
      const c = channel / 255
      return c <= .04045 ? c / 12.92 : ((c + .055) / 1.055) ** 2.4
    })
    const luminance = .2126 * linear[0]! + .7152 * linear[1]! + .0722 * linear[2]!
    if (dark ? luminance >= .45 : luminance <= .13) return `rgb(${rgb.join(' ')})`
  }
  return dark ? '#fff' : '#000'
}

export const useAppearance = create<AppearanceSettings>(() => readAppearance(readPreference(key)))

// Called once before React mounts. Passing a draft changes only this document;
// leave the persisted settings and the virtualized list's density untouched.
export function applyAppearance(draft: AppearanceSettings = useAppearance.getState()) {
  const { accent, background, radius, compact } = readAppearance(draft)
  const root = document.documentElement
  root.dataset.accent = accent
  root.dataset.surface = background
  root.dataset.corners = String(radius)
  root.dataset.density = compact ? 'compact' : 'standard'
  root.style.setProperty('--personal-radius', `${radius}px`)
  root.style.setProperty('--personal-light', contrastTone(accent, false))
  root.style.setProperty('--personal-dark', contrastTone(accent, true))
}

export function saveAppearance(value: AppearanceSettings) {
  const next = readAppearance(value)
  useAppearance.setState(next, true)
  applyAppearance(next)
  return writePreference(key, next)
}

export function setCompact(compact: boolean) {
  const saved = useAppearance.getState()
  if (compact !== saved.compact) saveAppearance({ ...saved, compact })
}
