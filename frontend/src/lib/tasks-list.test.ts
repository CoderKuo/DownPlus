import { describe, expect, it } from 'vitest'
import { base } from '../../tests/fixture'
import type { Task } from '@/types/task'
import { actionsFor, categoryOf, groupFor, menuActionsFor, progressOf, protocolOf } from './tasks'
import { clampWidth, columns, compactColumns, createListSelector, defaultColumns, latest, moveTarget, queueOrder, toggleSelection } from './tasks-list'
import { miniLayout } from '@/features/compact/mini'

const queued: Task = { ...base, status: 'queued' }
const bt: Task = { ...base, url: 'magnet:?xt=urn:btih:' + 'a'.repeat(40), status: 'seeding' }
const list = [queued, { ...queued, id: 'b' }, { ...queued, id: 'c' }, { ...queued, id: 'd', priority: 1 }]
const tasks: Record<string, Task> = Object.fromEntries(list.map(task => [task.id, task]))
const queue = list.map(task => task.id)
const state = { tasks, ids: queue.slice().reverse(), sequence: 1, listRevision: 1, queue, summary: { counts: { trash: 0 } } }

describe('工作区筛选与选择', () => {
  it('资源扩展名忽略大小写，无扩展名不误分类，自动排除回收站', () => {
    expect(['A.7z', 'x.mkv', '音乐.FLAC', 'photo.JPG', 'a.PDF', 'pdf', 'z.exe'].map(categoryOf))
      .toEqual(['archive', 'video', 'audio', 'image', 'document', 'other', 'other'])
    const data = { ...state, ids: ['a', 'b'], summary: { counts: { trash: 1 } }, tasks: {
      a: { ...base, id: 'a', name: 'KEEP.PDF' }, b: { ...base, id: 'b', trashed: true },
    } }
    expect(createListSelector('document', 'keep', latest)(data)).toEqual(['a'])
    expect(createListSelector('paused', '', latest)(data)).toEqual(['a'])
    expect(createListSelector('all', '', latest)(data)).toEqual(['a'])
    expect(createListSelector('trash', 'example.org', latest)(data)).toEqual(['b'])
  })
  it('单选切换，逆序连续选择保持锚点以外的选项，锚点失效时退化为单项切换', () => {
    const single = toggleSelection(new Set(), queue, 'd', null)
    const range = toggleSelection(single, queue, base.id, 'b')
    expect([...single]).toEqual(['d'])
    expect([...range]).toEqual(['d', base.id, 'b'])
    expect([...toggleSelection(range, queue, 'd', 'gone')]).toEqual([base.id, 'b'])
  })
  it('队列顺序独立于创建时间，拒绝跨优先级、非排队、原位和无效移动', () => {
    expect(createListSelector('queued', '', queueOrder)(state)).toEqual(['d', base.id, 'b', 'c'])
    expect(moveTarget(tasks, queue, 'c', base.id, false)).toBe(base.id)
    expect(moveTarget(tasks, queue, base.id, 'b', true)).toBe('c')
    expect(moveTarget(tasks, queue, base.id, 'c', true)).toBe('')
    expect(moveTarget(tasks, queue, 'b', 'd', false)).toBeNull()
    expect(moveTarget(tasks, queue, 'c', 'b', true)).toBeNull()
    expect(moveTarget(tasks, queue, 'gone', 'b', false)).toBeNull()
    expect(moveTarget({ ...tasks, [base.id]: base }, queue, base.id, 'c', true)).toBeNull()
  })
  it('列宽有上下限，按数字排序而非字典序，动态列在进度变化时重排', () => {
    expect(clampWidth('name', -1)).toBe(128)
    expect(clampWidth('size', 900)).toBe(600)
    const a = { ...base, id: 'a', name: '10.pdf', speed: 10 }
    const b = { ...base, id: 'b', name: '2.pdf', speed: 5 }
    const data = { ...state, ids: ['a', 'b'], tasks: { a, b } }
    expect(createListSelector('all', '', { key: 'name', desc: false })(data)).toEqual(['b', 'a'])
    const select = createListSelector('all', '', { key: 'speed', desc: true })
    expect(select(data)).toEqual(['a', 'b'])
    expect(select({ ...data, sequence: 2, tasks: { a, b: { ...b, speed: 20 } } })).toEqual(['b', 'a'])
  })
})

describe('紧凑表格列宽', () => {
  it('默认窗口保留首选宽度，小窗为队列手柄留出空间，宽屏优先扩展文件名和进度', () => {
    const standard = compactColumns(defaultColumns, {}, false, 972)
    expect(standard.tracks.map(t => t.width)).toEqual(defaultColumns.map(key => columns[key].width))
    for (const queued of [true, false]) {
      // 900px window minus the expanded sidebar and a thin vertical scrollbar.
      const small = compactColumns(defaultColumns, {}, queued, 682)
      expect(small.style.minWidth).toBeLessThanOrEqual(682)
      expect(small.tracks.every(t => t.width >= columns[t.key].min)).toBe(true)
    }
    const wide = compactColumns(defaultColumns, {}, false, 1600)
    expect(wide.style.minWidth).toBe(1600)
    expect(wide.tracks[0]!.width).toBeGreaterThan(columns.name.width)
    expect(wide.tracks[2]!.width).toBeGreaterThan(wide.tracks[1]!.width)
    expect(wide.tracks.every(t => t.width <= 600 && Number.isInteger(t.width))).toBe(true)
  })
  it('拖动不移动前方分隔线，超出空间时允许滚动而不覆盖用户设置', () => {
    const original = compactColumns(defaultColumns, { status: 145 }, false, 1600)
    const resized = compactColumns(defaultColumns, { status: 145, size: 200 }, false, 1600)
    expect(resized.tracks.slice(0, 3)).toEqual(original.tracks.slice(0, 3))
    expect(resized.tracks[3]!.width).toBe(200)
    expect(resized.style.minWidth).toBe(1600)
    const custom = compactColumns(defaultColumns, { name: 600, size: 220 }, false, 692)
    expect(custom.style.minWidth).toBeGreaterThan(692)
    expect(custom.tracks.map(t => t.width)).toEqual([600, 80, 70, 220, 90, 90])
  })
  it('迷你视图固定信息列，文件名填充剩余空间，隐藏列的偏好不参与计算', () => {
    const { visible, widths } = miniLayout
    for (const available of [900, 1080]) {
      const mini = compactColumns(visible, { ...widths, size: 600 }, false, available)
      expect(mini.style.minWidth).toBe(available)
      expect(mini.tracks.map(t => t.width)).toEqual([available - 508, 152, 112, 108])
    }
  })
})

describe('协议与任务操作', () => {
  it('仅 HTTP 文件显示续传控件，BT 禁止重命名、文件删除与打开', () => {
    expect(protocolOf({ ...base, url: 'https://example.org/list.M3U8?q=1' })).toBe('media')
    expect(actionsFor({ ...base, url: 'sftp://example.org/download.pdf' })).not.toContain('UpdateURL')
    expect(menuActionsFor(base)).toContain('UpdateURL')
    expect(menuActionsFor({ ...base, status: 'completed' })).toContain('OpenFile')
    for (const action of ['UpdateURL', 'OpenFile', 'Rename', 'RemoveWithFile']) {
      expect(menuActionsFor({ ...bt, status: 'completed' })).not.toContain(action)
    }
    expect(menuActionsFor({ ...bt, trashed: true })).toEqual(['Restore', 'Remove'])
    expect(menuActionsFor({ ...base, trashed: true })).toEqual(['Restore', 'Remove', 'RemoveWithFile'])
  })
  it('新状态允许暂停做种、提前启动及恢复已取消，活动任务必须先停止再删除', () => {
    expect(progressOf(bt)).toBe(100)
    expect(groupFor('processing')).toBe('downloading')
    expect(groupFor('scheduled')).toBe('queued')
    expect(actionsFor(bt)).toContain('Pause')
    for (const status of ['scheduled', 'cancelled'] as const) expect(actionsFor({ ...base, status })).toContain('Resume')
    expect(menuActionsFor(queued)).not.toContain('Trash')
    expect(menuActionsFor(queued)).toContain('Schedule')
    expect(menuActionsFor(queued)).toContain('Cancel')
    expect(menuActionsFor(bt)).not.toContain('Remove')
  })
})
