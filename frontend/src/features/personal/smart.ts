import { categories, categoryOf, groupFor, taskFilters, type Category } from '@/lib/tasks'
import type { Task } from '@/types/task'
import { maxName, validName, type Mark } from './library'

export const periods = ['today', 'yesterday', 'lastWeek', 'lastMonth'] as const
export type Period = typeof periods[number] | ''

// Use calendar boundaries in local time. Subtracting 24 hours would fail on DST changes.
export function calendar(now: Date) {
  const year = now.getFullYear(), month = now.getMonth(), day = now.getDate()
  const midnight = (offset: number) => new Date(year, month, day + offset).getTime()
  const monday = -((now.getDay() + 6) % 7)
  return {
    today: [midnight(0), midnight(1)], yesterday: [midnight(-1), midnight(0)],
    lastWeek: [midnight(monday - 7), midnight(monday)],
    lastMonth: [new Date(year, month - 1, 1).getTime(), new Date(year, month, 1).getTime()],
  } as const
}

export type SmartFolder = {
  id: string; name: string; keyword: string; domain: string; type: Category | ''; status: keyof typeof taskFilters
  min: string; max: string; period: Period; favorite: boolean; tag: string; category: string; note: string
}
export const blankFolder: SmartFolder = {
  id: '', name: '', keyword: '', domain: '', type: '', status: 'all', min: '', max: '', period: '',
  favorite: false, tag: '', category: '', note: '',
}
export const maxFolders = 100
export const textLimit = 128
const mib = 1024 * 1024
const size = (value: string) => value === '' || /^\d{1,10}(?:\.\d{1,6})?$/.test(value) && Number(value) * mib <= Number.MAX_SAFE_INTEGER
const key = (value: string) => value.trim().normalize('NFKC').toLowerCase()
const reference = (value: unknown) => typeof value === 'string' && /^[a-z\d-]{1,48}$/i.test(value)

export function validFolder(folder: SmartFolder, folders: SmartFolder[]) {
  return validName(folder.name) && folder.name.length <= maxName && !folders.some(item => item.id !== folder.id && key(item.name) === key(folder.name)) &&
    [folder.keyword, folder.domain, folder.note].every(s => s.length <= textLimit) && !/[\s/:?#@]/.test(folder.domain) &&
    (folder.type === '' || Object.hasOwn(categories, folder.type)) && Object.hasOwn(taskFilters, folder.status) &&
    (folder.period === '' || periods.includes(folder.period)) && (!folder.tag || reference(folder.tag)) && (!folder.category || reference(folder.category)) &&
    size(folder.min) && size(folder.max) && (!folder.max || Number(folder.max) >= Number(folder.min)) &&
    !!(folder.keyword.trim() || folder.domain || folder.type || folder.status !== 'all' || folder.min || folder.max || folder.period ||
      folder.favorite || folder.tag || folder.category || folder.note.trim())
}

export function readFolders(raw: unknown) {
  const folders: SmartFolder[] = []
  if (Array.isArray(raw)) for (const item of raw) {
    if (folders.length >= maxFolders) break
    if (!reference(item?.id) || folders.some(folder => folder.id === item.id)) continue
    const folder = { ...blankFolder }
    const fields = Object.keys(folder) as (keyof SmartFolder)[]
    if (fields.some(field => typeof item[field] !== typeof folder[field])) continue
    for (const field of fields) Object.assign(folder, { [field]: item[field] })
    if (validFolder(folder, folders)) folders.push(folder)
  }
  return folders
}

export function matcher(folder: SmartFolder | undefined, period: Period, now: Date) {
  const ranges = calendar(now)
  const view = period && ranges[period]
  const saved = folder?.period && ranges[folder.period]
  const keyword = key(folder?.keyword ?? ''), domain = key(folder?.domain ?? ''), note = key(folder?.note ?? '')
  const min = Number(folder?.min) * mib, max = Number(folder?.max) * mib
  return (task: Task, mark?: Mark) => {
    if (task.trashed || (view && !(task.createdAt >= view[0] && task.createdAt < view[1])) ||
        (saved && !(task.createdAt >= saved[0] && task.createdAt < saved[1]))) return false
    if (!folder) return true
    if (folder.type && categoryOf(task.name) !== folder.type || folder.status !== 'all' && groupFor(task.status) !== folder.status ||
        keyword && !key(task.name).includes(keyword) || note && !key(mark?.note ?? '').includes(note) ||
        folder.favorite && !mark?.favorite || folder.tag && !mark?.tags.includes(folder.tag) || folder.category && mark?.category !== folder.category ||
        (folder.min || folder.max) && (task.total < 0 || task.total < min || folder.max && task.total > max)) return false
    if (domain) {
      try {
        const host = new URL(task.url).hostname.toLowerCase()
        if (host !== domain && !host.endsWith(`.${domain}`)) return false
      } catch { return false }
    }
    return true
  }
}
