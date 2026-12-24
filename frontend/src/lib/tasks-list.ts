import type { Task } from '@/types/task'
import { categoryOf, groupFor, progressOf, statusNames, type Filter } from './tasks'

type Tasks = Record<string, Task>
export const columns = {
  name: { title: '文件名', width: 364, min: 128 },
  status: { title: '状态', width: 86, min: 80 },
  progress: { title: '进度', width: 92, min: 70 },
  size: { title: '大小', width: 90, min: 74 },
  speed: { title: '下载速度', width: 98, min: 90 },
  upload: { title: '上传速度', width: 98, min: 90 },
  eta: { title: '剩余时间', width: 106, min: 90 },
  priority: { title: '优先级', width: 84, min: 72 },
  created: { title: '创建时间', width: 156, min: 96 },
}
export type Column = keyof typeof columns
export const columnKeys = Object.keys(columns) as Column[]
export const defaultColumns: Column[] = ['name', 'status', 'progress', 'size', 'speed', 'eta']
export type Widths = Partial<Record<Column, number>>
export type Order = { key: Column | 'queue'; desc: boolean }
export const latest: Order = { key: 'created', desc: true }
export const queueOrder: Order = { key: 'queue', desc: false }

export const maxColumnWidth = 600
export function clampWidth(key: Column, width: number) {
  return Math.max(columns[key].min, Math.min(maxColumnWidth, Math.round(width)))
}

// Share integer tracks between the sticky header and all virtual rows. Only
// explicit user widths are persisted; automatic widths follow the scrollport.
export function compactColumns(visible: Column[], widths: Widths, queued: boolean, available: number) {
  const check = queued ? 38 : 24
  const actions = 84
  const gutter = 14
  const room = available - check - actions - 2 * gutter
  const tracks = visible.map(key => ({ key, width: columns[key].width }))
  const total = () => tracks.reduce((sum, track) => sum + track.width, 0)
  const weight = (key: Column) => key === 'name' || key === 'progress' ? 3 : 1

  // Give extra space mostly to filenames and progress. On smaller windows,
  // trim the filename first, keeping the numeric columns readable if possible.
  function fit(start: number) {
    const flexible = tracks.slice(start)
    let space = room - total()
    let units = flexible.reduce((sum, track) => sum + weight(track.key), 0)
    for (const track of flexible) {
      const share = weight(track.key)
      const target = track.width + (space > 0 ? Math.floor(space * share / units) : space)
      const next = clampWidth(track.key, target)
      space -= next - track.width
      units -= share
      track.width = next
    }
  }

  fit(0)
  // A divider moves only the tracks on its right. If they hit their minima,
  // allow scrolling rather than moving the divider back under the pointer.
  tracks.forEach((track, index) => {
    const fixed = widths[track.key]
    if (fixed === undefined) return
    track.width = clampWidth(track.key, fixed)
    fit(index + 1)
  })
  // In the mini preset every column except the filename is fixed.
  const first = tracks[0]
  if (first?.key === 'name' && widths.name === undefined && visible.slice(1).every(key => widths[key] !== undefined)) {
    first.width = clampWidth('name', first.width + room - total())
  }
  const style = {
    minWidth: total() + check + actions + 2 * gutter,
    '--compact-gutter': `${gutter}px`,
    '--tracks': `${check}px ${tracks.map(track => `${track.width}px`).join(' ')} minmax(${actions}px, 1fr)`,
  }
  return { tracks, style }
}

const compare = new Intl.Collator('zh-CN', { numeric: true }).compare
function sortValue(task: Task, key: Exclude<Column, 'name' | 'status'>) {
  switch (key) {
    case 'size': return task.total
    case 'progress': return progressOf(task) ?? -1
    case 'speed': return task.speed
    case 'upload': return task.uploadSpeed ?? 0
    case 'priority': return task.priority ?? 0
    case 'created': return task.createdAt
    case 'eta': return task.status === 'downloading' && task.speed > 0 && task.total >= 0
      ? Math.max(0, task.total - task.downloaded) / task.speed : -1
  }
}

interface ListState {
  tasks: Tasks
  ids: string[]
  queue: string[]
  listRevision: number
  sequence: number
  summary: { counts: { trash: number } }
}

// 每个视图拥有自己的缓存。进度事件只有在按动态字段排序时才触发重排。
export function createListSelector(filter: Filter, query: string, { key, desc }: Order, include?: (id: string) => boolean) {
  let revision = -1
  let queue: string[] | undefined
  let result: string[] = []
  const dynamic = key === 'speed' || key === 'upload' || key === 'eta' || key === 'progress'
  return (state: ListState) => {
    const { tasks, ids } = state
    const version = dynamic ? state.sequence : state.listRevision
    if (revision === version && (key !== 'queue' || queue === state.queue)) return result
    revision = version
    queue = state.queue
    const matches = filter === 'all' && !query && !include && !state.summary.counts.trash ? ids : ids.filter(id => {
      if (include && !include(id)) return false
      const task = tasks[id]!
      if (!!task.trashed !== (filter === 'trash')) return false
      if (filter !== 'all' && filter !== 'trash' && filter !== groupFor(task.status) && filter !== categoryOf(task.name)) return false
      return !query || task.name.toLowerCase().includes(query) || task.url.toLowerCase().includes(query)
    })
    const previous = result
    if (key === 'created') result = desc ? matches : matches.slice().reverse()
    else if (key === 'queue') {
      const ranks = new Map(state.queue.map((id, index) => [id, index]))
      result = matches.slice().sort((a, b) => {
        const first = tasks[a]!, second = tasks[b]!
        if (first.status !== 'queued') return second.status === 'queued' ? 1 : 0
        if (second.status !== 'queued') return -1
        return (second.priority ?? 0) - (first.priority ?? 0) ||
          (ranks.get(a) ?? ranks.size) - (ranks.get(b) ?? ranks.size)
      })
    } else {
      const direction = desc ? -1 : 1
      result = matches.slice().sort((a, b) => {
        const first = tasks[a]!, second = tasks[b]!
        if (key === 'name') return direction * compare(first.name, second.name)
        if (key === 'status') return direction * compare(statusNames[first.status], statusNames[second.status])
        return direction * (sortValue(first, key) - sortValue(second, key))
      })
    }
    // 即使按照实时速度排序，只要相对位置不变也复用行键及虚拟列表的测量缓存。
    if (result !== previous && result.length === previous.length && result.every((id, i) => id === previous[i])) result = previous
    return result
  }
}

export function toggleSelection(selected: ReadonlySet<string>, ids: string[], id: string, anchor: string | null) {
  const next = new Set(selected)
  const from = anchor ? ids.indexOf(anchor) : -1
  const to = from >= 0 ? ids.indexOf(id) : -1
  if (from >= 0 && to >= 0) {
    for (let index = Math.min(from, to); index <= Math.max(from, to); index++) next.add(ids[index]!)
  } else if (next.has(id)) next.delete(id)
  else next.add(id)
  return next
}

// '' 是同优先级队尾；null 是无需调用服务的无效或原位移动。
export function moveTarget(tasks: Tasks, queue: string[], source: string, target: string, after: boolean) {
  const task = tasks[source]
  const other = tasks[target]
  if (source === target || task?.status !== 'queued' || other?.status !== 'queued' || task.trashed || other.trashed ||
      (task.priority ?? 0) !== (other.priority ?? 0)) return null
  const index = queue.indexOf(target)
  const from = queue.indexOf(source)
  if (index < 0 || from < 0 || from === (after ? index + 1 : index - 1)) return null
  if (!after) return target
  for (let i = index + 1; i < queue.length; i++) {
    const next = tasks[queue[i]!]
    if (next && !next.trashed && next.status === 'queued' && (next.priority ?? 0) === (task.priority ?? 0)) {
      return next.id === source ? null : next.id
    }
  }
  return ''
}
