import { create } from 'zustand'
import { readPreference, writePreference } from '@/features/personal/preferences'
import { useTaskStore } from '@/stores/tasks'
import { allTasks, setView, type Page } from '@/stores/view'
import { taskFilters, type Filter } from '@/lib/tasks'
import type { Task } from '@/types/task'

export const pages = ['tasks', 'toolbox', 'subscriptions', 'plugins', 'cloud', 'settings'] as const
export const navKeys = [...Object.keys(taskFilters) as Filter[], 'favorites', 'categories', ...pages.slice(1), 'trash'] as const
export type NavKey = typeof navKeys[number]
export const defaults = { command: 'Ctrl+K', create: 'Ctrl+N', search: 'Ctrl+F', settings: 'Ctrl+,', activity: 'Ctrl+Shift+J', tabs: 'Ctrl+Shift+Y', sidebar: 'Ctrl+B' }
export type Action = keyof typeof defaults
export const actions = Object.keys(defaults) as Action[]
export type Panel = 'command' | 'activity' | 'navigation' | 'keys'
export type Preferences = { order: NavKey[]; hidden: NavKey[]; pinned: NavKey[]; keys: typeof defaults; tabs: boolean }
const prefKey = 'downplus.desktop.v1'
const logKey = 'downplus.activity.v1'
export function shortcut(event: Pick<KeyboardEvent, 'ctrlKey' | 'metaKey' | 'altKey' | 'shiftKey' | 'key'>) {
  if ((!event.ctrlKey && !event.metaKey) || event.altKey || !/^[a-z0-9,]$/i.test(event.key)) return ''
  return `Ctrl+${event.shiftKey ? 'Shift+' : ''}${event.key.toUpperCase()}`
}
export function validChord(chord: string) {
  return /^Ctrl\+(Shift\+)?[A-Z0-9,]$/.test(chord) && !/^Ctrl\+(Shift\+)?[ACVXZWRQ]$/.test(chord)
}
export function preferences(raw: unknown): Preferences {
  const data = (raw ?? {}) as Partial<Preferences>
  const allowed = (items?: NavKey[]) => Array.isArray(items) ? [...new Set(items.filter(key => navKeys.includes(key)))] : []
  const order = [...new Set([...allowed(data.order), ...navKeys])]
  const hidden: NavKey[] = allowed(data.hidden).filter(key => key !== 'all')
  const pinned = allowed(data.pinned).filter(key => !hidden.includes(key))
  const keys = { ...defaults }
  if (data.keys && actions.every(key => typeof data.keys?.[key] === 'string' && validChord(data.keys[key])) &&
      new Set(actions.map(key => data.keys![key])).size === actions.length) {
    for (const key of actions) keys[key] = data.keys[key]
  }
  return { order, hidden, pinned, keys, tabs: data.tabs === true }
}
export function savePreferences(change: Partial<Preferences>) {
  const prefs = preferences({ ...useDesktop.getState().prefs, ...change })
  useDesktop.setState({ prefs })
  writePreference(prefKey, prefs)
}
export type Entry = { id: string; at: number; status: 'completed' | 'failed' | 'needs_action'; read: boolean }
function readLog() {
  const value = readPreference(logKey)
  return Array.isArray(value) ? value.filter((item): item is Entry => item && typeof item.id === 'string' &&
    Number.isFinite(item.at) && ['completed', 'failed', 'needs_action'].includes(item.status) && typeof item.read === 'boolean').slice(0, 100) : []
}
export const useDesktop = create(() => ({ prefs: preferences(readPreference(prefKey)), panel: null as Panel | null, log: readLog() }))
export function showPanel(panel: Panel | null) { useDesktop.setState({ panel }) }
export function replaceLog(log: Entry[]) {
  useDesktop.setState({ log })
  writePreference(logKey, log)
}
// Save only opaque task references. Never persist download addresses, paths or backend errors here.
export function changes(tasks: Record<string, Task>, before: Record<string, Task>, at: number): Entry[] {
  const entries: Entry[] = []
  for (const id in tasks) {
    const task = tasks[id]!
    if (task.trashed || task === before[id]) continue
    const status = task.status === 'seeding' ? 'completed' : task.status
    const previous = before[id]?.status
    if (status === previous || (previous === 'seeding' && status === 'completed')) continue
    if (status === 'completed' || status === 'failed' || status === 'needs_action') entries.push({ id, at, status, read: false })
    if (entries.length === 100) break
  }
  return entries
}
export function trackActivity() {
  return useTaskStore.subscribe((state, prev) => {
    if (state.listRevision === prev.listRevision || state.sequence < 0) return
    const log = useDesktop.getState().log
    const kept = state.ids === prev.ids ? log : log.filter(item => Object.hasOwn(state.tasks, item.id))
    const recent = prev.sequence < 0 ? [] : changes(state.tasks, prev.tasks, Date.now())
    if (recent.length || kept.length !== log.length) replaceLog([...recent, ...kept].slice(0, 100))
  })
}
export function go(page: Page, index?: number) {
  setView({ page, detail: null, menu: null, toolRequest: index === undefined ? undefined : { index } })
}
export function reveal(id: string) {
  const task = useTaskStore.getState().tasks[id]
  if (!task) return
  allTasks()
  setView({ filter: task.trashed ? 'trash' : 'all', detail: id })
}
export function estimate(bytes: number, unknown: number, rates: number[], limit: number) {
  if (bytes <= 0 || unknown > 0 || !rates.length || !rates.at(-1)) return null
  const average = rates.reduce((a, b) => a + b, 0) / rates.length
  const rate = limit > 0 ? Math.min(average, limit) : average
  const seconds = Math.ceil(bytes / rate)
  return Number.isFinite(seconds) && seconds > 0 && seconds < 8e12 ? seconds : null
}
