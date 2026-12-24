import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { allTasks, setView, useView } from '@/stores/view'
import { base } from '../../../tests/fixture'
import { emptyMark, maxNote, readLibrary } from './library'
import { connectOrganizer, saveOrganizer, setPersonalFilter, toggleFavorite, useOrganizer } from './library-store'
import { readPreference } from './preferences'
import { blankFolder, calendar, matcher, readFolders, validFolder } from './smart'
import { saveFolder, selectView, useSmart } from './smart-store'
import { summarizeUsage } from './usage'

beforeEach(() => {
  const store = new Map<string, string>()
  vi.stubGlobal('localStorage', { getItem: (key: string) => store.get(key), setItem: (key: string, value: string) => store.set(key, value) })
  useSmart.setState(useSmart.getInitialState(), true)
  useOrganizer.setState(useOrganizer.getInitialState(), true)
  useView.setState(useView.getInitialState(), true)
})
afterEach(() => { vi.unstubAllGlobals() })

it('本地日历按周一划分，处理年界、闰年、精确起止和历史交集', () => {
  const monday = new Date(2024, 0, 1, 15)
  const day = (n: number) => new Date(2024, 0, n).getTime()
  expect(calendar(monday)).toEqual({ today: [day(1), day(2)], yesterday: [day(0), day(1)], lastWeek: [day(-6), day(1)], lastMonth: [day(-30), day(1)] })
  expect(calendar(new Date(2024, 0, 7)).lastWeek).toEqual([day(-6), day(1)])
  const test = matcher({ ...blankFolder, period: 'lastMonth' }, 'yesterday', new Date(2024, 2, 1))
  expect(test({ ...base, createdAt: new Date(2024, 1, 29).getTime() })).toBe(true)
  expect(test({ ...base, createdAt: new Date(2024, 2, 1).getTime() })).toBe(false)
  expect(test({ ...base, createdAt: new Date(2024, 1, 28, 23, 59, 59).getTime() })).toBe(false)
})

it('智能规则根据文件、来源、大小、标记、备注和状态变化动态匹配，未知大小不误入', () => {
  const test = matcher({ ...blankFolder, type: 'document', status: 'paused', keyword: 'ＮＯＴＥ', domain: 'EXAMPLE.ORG',
    min: '10', max: '10', note: 'CHECK', category: 'a', tag: 'b', favorite: true }, '', new Date())
  const mark = { category: 'a', tags: ['b'], note: 'check\n2', favorite: true }
  expect(test(base, mark)).toBe(true)
  expect(test({ ...base, url: 'https://cdn.example.org/test' }, mark)).toBe(true)
  for (const task of [{ ...base, name: 'notes.mkv' }, { ...base, status: 'completed' as const }, { ...base, trashed: true },
    { ...base, total: -1 }, { ...base, total: base.total + 1 }, { ...base, url: 'https://notexample.org' }]) expect(test(task, mark)).toBe(false)
  expect(test(base, { ...mark, category: 'z' })).toBe(false)
  expect(test(base, { ...mark, note: '' })).toBe(false)
  expect(test(base)).toBe(false)
})

it('只持久化规则，拒绝损坏和空规则，切换时清除选区，全部任务和回收站重置视图', () => {
  const stop = connectOrganizer()
  try {
    const rule = { ...blankFolder, name: 'Test', max: '2' }
    expect(validFolder({ ...blankFolder, name: 'x' }, [])).toBe(false)
    expect(saveFolder({ ...rule, min: '3' })).toBe(false)
    expect(saveFolder(rule)).toBe(true)
    const first = useSmart.getState().folders[0]!
    expect(saveFolder({ ...rule, name: ' Ｔｅｓｔ ' })).toBe(false)
    expect(saveFolder({ ...first, max: '12' })).toBe(true)
    const saved = readPreference('downplus.smart-folders.v1')
    expect(saved).toEqual([{ ...first, max: '12' }])
    expect(readFolders([null, { ...first, status: 'wrong' }, first, first])).toEqual([first])
    setView({ selected: new Set(['x']), anchor: 'x' })
    selectView(first.id, 'lastWeek')
    expect(useView.getState()).toMatchObject({ selected: new Set(), anchor: null })
    allTasks()
    expect(useSmart.getState()).toMatchObject({ current: '', period: '' })
    selectView(first.id, 'today')
    setPersonalFilter(emptyMark)
    expect(useSmart.getState()).toMatchObject({ current: '', period: '' })
    selectView(first.id, 'yesterday')
    setView({ filter: 'trash' })
    expect(useSmart.getState()).toMatchObject({ current: '', period: '' })
    selectView('', '', [])
    expect(readPreference('downplus.smart-folders.v1')).toEqual([])
  } finally { stop() }
})

it('备注单独持久化，其他标记编辑不覆盖内容，空白备注和非法数据清理', () => {
  const restore = () => readLibrary(readPreference('downplus.organizer.v1')).marks
  const catalog = { tags: [], categories: [] }
  const note = '  <b>sample</b>\nnext line'
  saveOrganizer(catalog, { ...emptyMark, note }, base.id)
  expect(restore().get(base.id)?.note).toBe(note)
  toggleFavorite(base.id)
  expect(restore().get(base.id)).toEqual({ ...emptyMark, favorite: true, note })
  saveOrganizer(catalog, { ...emptyMark, note: '  \n' }, base.id)
  expect(restore().size).toBe(0)
  const marks = readLibrary({ marks: { invalid: { note: true }, long: { note: 'a'.repeat(5000) } } }).marks
  expect(marks.has('invalid')).toBe(false)
  expect(marks.get('long')?.note).toHaveLength(maxNote)
})

it('空间图按分配字节汇总同类文件并处理零字节', () => {
  const summary = summarizeUsage([{ extension: '.zip', files: 3, bytes: 3000, allocated: 4096 },
    { extension: '.rar', files: 1, bytes: 10, allocated: 4096 }, { extension: '.mp4', files: 1, bytes: 99999, allocated: 0 }])
  expect(summary).toMatchObject({ files: 5, allocated: 8192, bytes: 103009, rows: [{ category: 'archive', files: 4, percent: 100 }, { category: 'video', percent: 0 }] })
  expect(summarizeUsage([{ extension: '', files: 1, bytes: 0, allocated: 0 }]).rows[0]?.percent).toBe(0)
})
