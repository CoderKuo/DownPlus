import { Call } from '@wailsio/runtime'
import type { Locale } from '@/i18n'
import { maxLinks, maxTextBytes, parseSource } from '@/lib/links'

export interface FloatingStyle {
  revision: number
  opacity: number
  snap: boolean
  clickThrough: boolean
  canOpacity: boolean
  canSnap: boolean
  canClickThrough: boolean
}

export interface FloatingSummary {
  style?: FloatingStyle
  locale: Locale
  active: number
  seeding: number
  speed: number
  upload: number
  downloaded: number
  total: number
}

export const floating = {
  open: (): Promise<void> => Call.ByName('main.TaskService.OpenFloatingWindow'),
  stats: (): Promise<FloatingSummary> => Call.ByName('main.TaskService.FloatingStats'),
  configure: ({ revision, opacity, snap, clickThrough }: FloatingStyle): Promise<FloatingStyle> =>
    Call.ByName('main.TaskService.SetFloatingStyle', revision, opacity, snap, clickThrough),
  showMain: (): Promise<void> => Call.ByName('main.TaskService.ShowMainWindow'),
  prefill: (links: string): Promise<void> => Call.ByName('main.TaskService.PrefillFloatingLinks', links),
}

export function percentOf({ active, downloaded, total }: FloatingSummary) {
  if (!active || total < 0) return null
  if (!total) return 0
  return Math.max(0, Math.min(100, Math.floor(downloaded * 1000 / total) / 10))
}

// Prefer the actual URI list over a link's visible text. Don't fall back to
// text/html, file paths, local torrent IDs or one valid line from a bad list.
export function droppedLinks(data: Pick<DataTransfer, 'types' | 'getData'>) {
  if (data.types.includes('Files')) return ''
  const uris = data.getData('text/uri-list')
  const raw = uris || data.getData('text/plain')
  if (raw.length > maxTextBytes || new TextEncoder().encode(raw).length > maxTextBytes) return ''
  const links: string[] = []
  for (const line of raw.split(/\r\n?|\n/)) {
    const url = line.trim()
    if (!url || (uris && url.startsWith('#'))) continue
    if (links.length === maxLinks || !/^(?:https?|ftps?|sftp|magnet):/i.test(url) || !parseSource(url)) return ''
    links.push(url)
  }
  return links.join('\n')
}

// The main window deliberately suppresses progress events while in the tray.
// Poll only from the floating WebView and never overlap outstanding requests.
export function watchFloating(update: (summary: FloatingSummary | null) => void) {
  let stopped = false
  let timer: ReturnType<typeof setTimeout> | undefined
  async function poll() {
    if (stopped) return
    let summary: FloatingSummary | null
    try { summary = await floating.stats() } catch { summary = null }
    if (stopped) return
    update(summary)
    timer = setTimeout(poll, 1000)
  }
  queueMicrotask(poll)
  return () => {
    stopped = true
    clearTimeout(timer)
  }
}
