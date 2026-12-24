import { beforeEach, describe, expect, it, vi } from 'vitest'
import { base } from '../../tests/fixture'
import type { Progress, Snapshot, Task } from '@/types/task'
import { createListSelector, latest, queueOrder } from '@/lib/tasks-list'
import { batchAction, runBatch } from '@/features/downloads/actions'
import { desktop } from '@/services/desktop'
import { connectTasks, useTaskStore } from './tasks'
import { allTasks, setView, useView } from './view'

vi.mock('@/services/desktop', () => ({ desktop: {
  Pause: vi.fn(), Resume: vi.fn(), Trash: vi.fn(), SetPriority: vi.fn(), RemoveWithFile: vi.fn(),
} }))
const state = useTaskStore.getState
const view = useView.getState
beforeEach(() => {
  useTaskStore.setState(useTaskStore.getInitialState(), true)
  useView.setState(useView.getInitialState(), true)
  vi.resetAllMocks()
})

async function start(tasks: Task[], queue?: string[]) {
  let onProgress: (progress: Progress) => void = () => {}
  const snapshot: Snapshot = { sequence: 1, tasks, directory: base.directory, globalSpeedLimit: 0, queue }
  const { stop } = connectTasks({
    List: async () => snapshot,
    onProgress(listener) { onProgress = listener; return () => {} },
  })
  await Promise.resolve()
  return {
    stop,
    emit: (change: Partial<Progress>) => onProgress({ sequence: state().sequence + 1, globalSpeedLimit: 0, tasks: [], removed: [], ...change }),
  }
}

describe('多选工作区', () => {
  it('换页、换分类、搜索不继承旧选区，创建后回到全部任务', () => {
    for (const change of [{ query: 'pdf' }, { filter: 'video' as const }, { page: 'plugins' as const }]) {
      setView({ selected: new Set([base.id]), anchor: base.id })
      setView(change)
      expect(view().selected.size).toBe(0)
      expect(view().anchor).toBeNull()
    }
    allTasks()
    expect(view()).toMatchObject({ page: 'tasks', filter: 'all', query: '' })
  })
  it('回收站批处理先确认再调用，状态变化和忙碌项不提交，失败项保留选择', async () => {
    const { emit, stop } = await start([base, { ...base, id: 'changed' }, { ...base, id: 'failed' }, { ...base, id: 'busy' }])
    setView({ selected: new Set(state().ids), busy: { busy: true } })
    batchAction('Trash', state().ids)
    expect(desktop.Trash).not.toHaveBeenCalled()
    const modal = view().modal
    if (modal?.kind !== 'Batch') throw new Error('应显示批量操作确认框')
    expect(modal.skipped).toBe(1)
    emit({ tasks: [{ ...base, id: 'changed', status: 'downloading', revision: 2 }] })
    vi.mocked(desktop.Trash).mockImplementation(async id => {
      if (id === 'failed') throw new Error('拒绝访问')
    })
    await runBatch(modal.action, modal.ids, modal.skipped)
    expect(vi.mocked(desktop.Trash).mock.calls).toEqual([[base.id], ['failed']])
    expect(view().selected).toEqual(new Set(['failed', 'changed', 'busy']))
    expect(view().batchBusy).toBe(false)
    expect(view().notice?.message).toContain('成功 1 项，跳过 2 项，失败 1 项')
    expect(view().notice?.message).toContain('拒绝访问')
    stop()
  })
  it('批量删除确认期间任务被还原时不删除文件', async () => {
    const { emit, stop } = await start([{ ...base, trashed: true }])
    batchAction('RemoveWithFile', [base.id])
    const modal = view().modal
    if (modal?.kind !== 'Batch') throw new Error('应显示删除确认框')
    emit({ tasks: [{ ...base, revision: 2 }] })
    await runBatch(modal.action, modal.ids, modal.skipped)
    expect(desktop.RemoveWithFile).not.toHaveBeenCalled()
    expect(view().notice?.message).toContain('跳过 1 项')
    stop()
  })
  it('万条历史中只对可暂停项发请求，静态列表不因速度增量重排', async () => {
    const list = Array.from({ length: 10001 }, (_, i): Task => ({ ...base, id: `t${i}`, name: `${i}.pdf`,
      status: i < 8 ? 'downloading' : 'completed', createdAt: base.createdAt + i }))
    const { emit, stop } = await start(list)
    const selector = createListSelector('document', '', { key: 'name', desc: false })
    const ids = selector(state())
    const quiet = state().tasks.t10000
    expect(ids).toHaveLength(10001)
    expect(ids[0]).toBe('t0')
    emit({ tasks: [{ ...list[0]!, speed: 10000, revision: 2 }] })
    expect(selector(state())).toBe(ids)
    expect(state().tasks.t10000).toBe(quiet)
    expect(state().summary.speed).toBe(10000)
    let peak = 0, inFlight = 0
    vi.mocked(desktop.Pause).mockImplementation(async () => {
      peak = Math.max(peak, ++inFlight)
      await Promise.resolve()
      inFlight--
    })
    await runBatch('Pause', ids, 0)
    expect(peak).toBeLessThanOrEqual(4)
    expect(desktop.Pause).toHaveBeenCalledTimes(8)
    expect(view().notice?.message).toContain('跳过 9993 项')
    stop()
  })
})

describe('任务增量兼容', () => {
  it('不含任务的独立队列与设置事件也能更新；旧增量保留已有值', async () => {
    const a: Task = { ...base, status: 'queued' }
    const b: Task = { ...a, id: 'second' }
    const { emit, stop } = await start([a, b], [a.id, b.id])
    const selector = createListSelector('queued', '', queueOrder)
    expect(selector(state())).toEqual([a.id, b.id])
    emit({ queue: [b.id, a.id], concurrency: 3, directory: 'D:\\资料' })
    expect(selector(state())).toEqual([b.id, a.id])
    emit({})
    expect(state()).toMatchObject({ queue: [b.id, a.id], concurrency: 3, directory: 'D:\\资料' })
    emit({ queue: [] })
    expect(state().queue).toEqual([])
    stop()
  })
  it('增量分类、上传汇总、还原及彻底删除不重复计数', async () => {
    const torrent: Task = { ...base, status: 'seeding', uploadSpeed: 15, name: 'A.MKV' }
    const { emit, stop } = await start([torrent, { ...base, id: 'other', trashed: true }])
    const all = createListSelector('all', '', latest)
    expect(all(state())).toEqual([base.id])
    expect(state().summary).toMatchObject({ upload: 15, counts: { all: 1, seeding: 1, video: 1, trash: 1 } })
    emit({ tasks: [{ ...torrent, status: 'paused', revision: 2, trashed: true }] })
    expect(all(state())).toEqual([])
    expect(state().summary).toMatchObject({ upload: 0, counts: { all: 0, video: 0, trash: 2 } })
    emit({ tasks: [{ ...base, revision: 3 }], removed: ['other', 'other'] })
    expect(state().summary.counts).toMatchObject({ all: 1, document: 1, paused: 1, trash: 0 })
    stop()
  })
})
