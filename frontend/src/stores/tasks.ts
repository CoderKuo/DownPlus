import { create } from 'zustand'
import { categoryOf, filters, groupFor, type Filter } from '@/lib/tasks'
import { errorText } from '@/lib/utils'
import type { Progress, Snapshot, Task, TaskSource } from '@/types/task'

type Tasks = Record<string, Task>

function emptySummary() {
  const counts = Object.fromEntries(Object.keys(filters).map(key => [key, 0])) as Record<Filter, number>
  return { counts, speed: 0, upload: 0, pending: 0, remaining: 0, unknown: 0 }
}

function count(summary: ReturnType<typeof emptySummary>, task: Task, direction: 1 | -1) {
  const { counts } = summary
  if (task.trashed) {
    counts.trash += direction
    return
  }
  // Keep the ETA inputs incremental even with thousands of virtual rows.
  if (task.status === 'queued' || task.status === 'connecting' || task.status === 'downloading' || task.status === 'retry_wait') {
    summary.pending += direction
    if (task.total < 0) summary.unknown += direction
    else summary.remaining += direction * Math.max(0, task.total - task.downloaded)
  }
  counts.all += direction
  counts[groupFor(task.status)] += direction
  counts[categoryOf(task.name)] += direction
  if (task.status === 'downloading') summary.speed += direction * task.speed
  if (task.status === 'downloading' || task.status === 'seeding') summary.upload += direction * (task.uploadSpeed ?? 0)
}

const initial = {
  sequence: -1, directory: '', globalSpeedLimit: 0, concurrency: 0, queue: [] as string[],
  tasks: {} as Tasks, ids: [] as string[], listRevision: 0,
  summary: emptySummary(), syncError: '', syncing: false,
}

export const useTaskStore = create<typeof initial>(() => initial)

function sortedIds(tasks: Tasks) {
  return Object.keys(tasks).sort((a, b) => tasks[b]!.createdAt - tasks[a]!.createdAt)
}

function applySnapshot(snapshot: Snapshot) {
  const current = useTaskStore.getState()
  if (snapshot.sequence < current.sequence) return
  const tasks: Tasks = Object.create(null)
  for (const task of snapshot.tasks ?? []) {
    const prev = current.tasks[task.id]
    tasks[task.id] = prev && prev.revision > task.revision ? prev : task
  }
  const ids = sortedIds(tasks)
  const summary = emptySummary()
  for (const id of ids) count(summary, tasks[id]!, 1)
  useTaskStore.setState({
    tasks, sequence: snapshot.sequence, directory: snapshot.directory ?? '',
    concurrency: snapshot.concurrency ?? 0, queue: snapshot.queue ?? [],
    globalSpeedLimit: snapshot.globalSpeedLimit, ids, summary, listRevision: current.listRevision + 1,
  })
}

// 返回 false 表示有增量缺失，不能跳号合并。
function applyProgress(progress: Progress) {
  const current = useTaskStore.getState()
  if (progress.sequence <= current.sequence) return true
  if (current.sequence < 0 || progress.sequence !== current.sequence + 1) return false
  const { sequence, globalSpeedLimit } = progress
  const queue = progress.queue ?? current.queue
  const settings = {
    sequence, globalSpeedLimit, directory: progress.directory ?? current.directory,
    concurrency: progress.concurrency ?? current.concurrency,
    queue: queue === current.queue || (queue.length === current.queue.length && queue.every((id, i) => id === current.queue[i]))
      ? current.queue : queue,
  }
  if (!progress.tasks?.length && !progress.removed?.length) {
    useTaskStore.setState(settings)
    return true
  }
  const tasks = { ...current.tasks }
  const summary = { ...current.summary, counts: { ...current.summary.counts } }
  let reorder = false
  let changed = false
  for (const task of progress.tasks ?? []) {
    const prev = tasks[task.id]
    if (prev && prev.revision >= task.revision) continue
    if (prev) count(summary, prev, -1)
    count(summary, task, 1)
    if (!prev || task.createdAt !== prev.createdAt) reorder = true
    // 速度和已下载字节频繁变化，不应使静态筛选、排序和分类失效。
    if (!prev || prev.status !== task.status || prev.trashed !== task.trashed || prev.name !== task.name ||
        prev.url !== task.url || prev.total !== task.total || prev.priority !== task.priority) changed = true
    tasks[task.id] = task
  }
  for (const id of progress.removed ?? []) {
    const prev = tasks[id]
    if (!prev) continue
    count(summary, prev, -1)
    delete tasks[id]
    reorder = true
  }
  useTaskStore.setState({
    tasks, ...settings, summary,
    listRevision: changed || reorder ? current.listRevision + 1 : current.listRevision,
    ids: reorder ? sortedIds(tasks) : current.ids,
  })
  return true
}

export function connectTasks(source: TaskSource) {
  let disposed = false
  let loading = false
  const pending: Progress[] = []

  async function refresh() {
    if (loading || disposed) return
    loading = true
    useTaskStore.setState({ syncing: true, syncError: '' })
    try {
      // 快照请求期间仍在收事件。重放比快照更新的连续增量，仍缺号则再拉一次。
      for (let attempt = 0; attempt < 2; attempt++) {
        const snapshot = await source.List()
        if (disposed) return
        applySnapshot(snapshot)
        if (pending.every(applyProgress)) return
      }
      throw new Error('任务进度不同步，请重新获取任务列表。')
    } catch (error) {
      if (!disposed) useTaskStore.setState({ syncError: errorText(error) })
    } finally {
      pending.length = 0
      loading = false
      if (!disposed) useTaskStore.setState({ syncing: false })
    }
  }

  const unsubscribe = source.onProgress(progress => {
    if (disposed || useTaskStore.getState().syncError) return
    if (loading || !applyProgress(progress)) {
      pending.push(progress)
      void refresh()
    }
  })
  void refresh()
  return {
    refresh,
    stop: () => {
      disposed = true
      unsubscribe()
    },
  }
}
