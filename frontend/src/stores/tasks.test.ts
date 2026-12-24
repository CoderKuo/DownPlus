import { beforeEach, describe, expect, it, vi } from 'vitest'
import { base } from '../../tests/fixture'
import type { Progress, Snapshot } from '@/types/task'
import { connectTasks, useTaskStore } from './tasks'

const snapshot: Snapshot = { sequence: 1, tasks: [base], directory: base.directory, globalSpeedLimit: 2048 }
const next = { ...base, revision: 2, status: 'downloading' as const, speed: 1234 }
function source() {
  let send: (delta: Progress) => void = () => {}
  const unsubscribe = vi.fn()
  return {
    List: vi.fn<() => Promise<Snapshot>>().mockResolvedValue(snapshot),
    onProgress(listener: typeof send) { send = listener; return unsubscribe },
    emit: (sequence: number, tasks = [next], removed: string[] = [], globalSpeedLimit = snapshot.globalSpeedLimit) =>
      send({ sequence, tasks, removed, globalSpeedLimit }),
    unsubscribe,
  }
}

const state = useTaskStore.getState
beforeEach(() => { useTaskStore.setState(useTaskStore.getInitialState(), true) })

describe('任务进度同步', () => {
  it('先订阅再拉取，合并请求中到达的事件并拒绝旧序号和低版本', async () => {
    const api = source()
    const connection = connectTasks(api)
    api.emit(2)
    await Promise.resolve()
    expect(state().summary.speed).toBe(next.speed)
    api.emit(2, [{ ...next, revision: 3, speed: 9 }])
    api.emit(3, [{ ...next, revision: 1, speed: 1 }])
    expect(state().sequence).toBe(3)
    expect(state().tasks[base.id]).toEqual(next)
    api.emit(4, [], [base.id])
    expect(state().ids).toEqual([])
    expect(state().summary.speed).toBe(0)
    connection.stop()
    expect(api.unsubscribe).toHaveBeenCalledOnce()
  })
  it('增量漏号时只发起一次补拉，并重放补拉期间的变更', async () => {
    const api = source()
    const connection = connectTasks(api)
    await Promise.resolve()
    const created = { ...base, id: 'new', createdAt: base.createdAt + 1 }
    api.List.mockResolvedValueOnce({ ...snapshot, sequence: 3, tasks: [created, base] })
    api.emit(4)
    api.emit(5, [{ ...next, speed: 10, revision: 3 }])
    await Promise.resolve()
    expect(api.List).toHaveBeenCalledTimes(2)
    expect(state().ids).toEqual(['new', base.id])
    expect(state().summary.counts).toMatchObject({ downloading: 1, paused: 1, all: 2 })
    expect(state().summary.speed).toBe(10)
    expect(state().sequence).toBe(5)
    connection.stop()
  })
  it('纯全局变更保留任务和统计，解除限速的零值不被旧事件或快照覆盖', async () => {
    const api = source()
    const connection = connectTasks(api)
    await Promise.resolve()
    const { tasks, summary } = state()
    expect(state().globalSpeedLimit).toBe(2048)
    api.emit(2, [], [], 4096)
    expect(state().globalSpeedLimit).toBe(4096)
    expect(state().tasks).toBe(tasks)
    expect(state().summary).toBe(summary)
    api.emit(3, [], [], 0)
    api.emit(2, [], [], 8192)
    await connection.refresh()
    expect(state().globalSpeedLimit).toBe(0)
    expect(state().sequence).toBe(3)
    connection.stop()
  })
  it('补拉期间重放限速和分段信息，低版本任务不会覆盖新状态', async () => {
    const api = source()
    const connection = connectTasks(api)
    await Promise.resolve()
    const task = { ...next, segmented: true, connections: 3, maxConnections: 4, speedLimit: 8192 }
    api.List.mockResolvedValueOnce({ ...snapshot, sequence: 3 })
    api.emit(4, [task], [], 4096)
    api.emit(5, [next], [], 0)
    await Promise.resolve()
    expect(state().globalSpeedLimit).toBe(0)
    expect(state().tasks[task.id]).toEqual(task)
    connection.stop()
  })
  it('失败可手动重新同步，卸载后的快照不再写入', async () => {
    const api = source()
    api.List.mockRejectedValueOnce(new Error('连接中断'))
    const connection = connectTasks(api)
    await Promise.resolve()
    expect(state().syncError).toBe('连接中断')
    await connection.refresh()
    expect(state().syncError).toBe('')
    expect(state().ids).toEqual([base.id])
    api.List.mockResolvedValueOnce({ ...snapshot, sequence: 10, tasks: [] })
    const inFlight = connection.refresh()
    connection.stop()
    await inFlight
    expect(state().sequence).toBe(1)
  })
})
