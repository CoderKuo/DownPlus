import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { createListSelector, latest, queueOrder } from '@/lib/tasks-list'
import { useTaskStore } from '@/stores/tasks'
import { allTasks, setView, useView } from '@/stores/view'
import { base } from '../../../tests/fixture'
import { colors, duplicateName, emptyMark, matchesMark, readLibrary, toggleTag, validName, withCatalog, withMark,
  type Catalog, type Mark } from './library'
import { connectOrganizer, saveOrganizer, setPersonalFilter, toggleFavorite, useOrganizer } from './library-store'
import { readPreference } from './preferences'

const catalog: Catalog = {
  tags: [{ id: 'a', name: '已完成', color: colors[0] }, { id: 'b', name: 'Team', color: colors[3] }],
  categories: [{ id: 'course', name: '课程资料', color: colors[2] }],
}
const both: Mark = { tags: ['a', 'b'], category: 'course', favorite: true }
const saved = new Map<string, string>()
const key = 'downplus.organizer.v1'

beforeEach(() => {
  saved.clear()
  vi.stubGlobal('localStorage', { getItem: (key: string) => saved.get(key), setItem: (key: string, data: string) => saved.set(key, data) })
  useTaskStore.setState(useTaskStore.getInitialState(), true)
  useView.setState(useView.getInitialState(), true)
  useOrganizer.setState(useOrganizer.getInitialState(), true)
})

afterEach(() => { vi.unstubAllGlobals() })

it('校验标记名称与颜色，忽略损坏条目、重复引用与悬空引用', () => {
  expect(validName('  ')).toBe(false)
  expect(validName('a'.repeat(25))).toBe(false)
  expect(duplicateName(catalog.tags, '  Ｔｅａｍ ')).toBe(true)
  expect(duplicateName(catalog.tags, 'team', 'b')).toBe(false)
  const library = readLibrary({ ...catalog, tags: [...catalog.tags, null, { name: 'test', id: 'bad', color: 'url(x)' }, catalog.tags[0]],
    marks: { first: { category: 'gone', tags: ['a', 'a', 'unknown'], favorite: 'true' }, second: null, third: { tags: [true] } } })
  expect(library.tags).toEqual(catalog.tags)
  expect(library.marks).toEqual(new Map([['first', { ...emptyMark, tags: ['a'] }]]))
  expect(toggleTag(toggleTag(['a'], 'b'), 'a')).toEqual(['b'])
  saved.set(key, 'not json')
  expect(readLibrary(readPreference(key))).toEqual({ tags: [], categories: [], marks: new Map() })
})

it('多标签为交集，可与收藏、分类、状态或资源类型、搜索叠加，静态选择器复用缓存', () => {
  const marks = new Map([['first', both], ['second', { ...both, tags: ['b'] }], ['trash', both], ['other', both]])
  const state = { tasks: {
    first: { ...base, id: 'first' }, second: { ...base, id: 'second' }, third: { ...base, id: 'third' },
    trash: { ...base, id: 'trash', trashed: true },
    other: { ...base, id: 'other', name: 'video.mp4', status: 'queued' as const },
  }, ids: ['first', 'second', 'third', 'trash', 'other'], sequence: 1, listRevision: 1,
  summary: { counts: { trash: 1 } }, queue: ['other'] }
  const include = (id: string) => matchesMark(marks.get(id), both)
  const select = createListSelector('document', 'notes', latest, include)
  const result = select(state)
  expect(result).toEqual(['first'])
  expect(select({ ...state, sequence: 2 })).toBe(result)
  expect(createListSelector('paused', 'example.org', latest, include)(state)).toEqual(['first'])
  expect(createListSelector('all', '', queueOrder, include)(state)).toEqual(['other', 'first'])
  expect(createListSelector('all', '', latest, () => false)({ ...state, summary: { counts: { trash: 0 } } })).toEqual([])
  expect(matchesMark({ ...both, category: '' }, both)).toBe(false)
  expect(matchesMark({ ...both, favorite: false }, both)).toBe(false)
})

it('按稳定 ID 保存，不写入文件名、链接、任务内容和临时筛选；更名不破坏引用，删除时清理', () => {
  saveOrganizer(catalog, both, base.id)
  setPersonalFilter(both)
  expect([...saved.keys()]).toEqual([key])
  expect(saved.get(key)).not.toContain(base.url)
  expect(saved.get(key)).not.toContain(base.name)
  const library = readLibrary(readPreference(key))
  expect(library.marks.get(base.id)).toEqual(both)
  const renamed = { ...catalog.tags[0]!, name: '新名称' }
  const edited = withCatalog(library, { tags: [renamed], categories: [] })
  expect(edited.marks.get(base.id)).toEqual({ ...both, tags: ['a'], category: '' })
  expect(withMark(edited, base.id, emptyMark).marks.size).toBe(0)
  expect(library.marks.get(base.id)).toEqual(both)
})

it('筛选立即清除旧选区；取消收藏仅移除刚隐藏的选区；查看全部任务及回收站重置筛选', () => {
  const stop = connectOrganizer()
  try {
    toggleFavorite('a')
    toggleFavorite('b')
    setView({ selected: new Set(['a', 'b', 'c']), anchor: 'c' })
    setPersonalFilter({ ...emptyMark, favorite: true })
    expect(useView.getState()).toMatchObject({ selected: new Set(), anchor: null })
    setView({ selected: new Set(['a', 'b']), anchor: 'b', detail: 'b' })
    toggleFavorite('b')
    expect(useView.getState()).toMatchObject({ selected: new Set(['a']), anchor: null, detail: null })
    allTasks()
    expect(useOrganizer.getState().filter).toEqual(emptyMark)
    setPersonalFilter(both)
    setView({ filter: 'trash' })
    expect(useOrganizer.getState().filter).toEqual(emptyMark)
  } finally { stop() }
})

it('加载前和回收站中不丢标记，永久删除后清理；存储被禁用时保留会话数据', () => {
  toggleFavorite(base.id)
  const stop = connectOrganizer()
  try {
    expect(useOrganizer.getState().library.marks.size).toBe(1)
    useTaskStore.setState({ tasks: { [base.id]: { ...base, trashed: true } }, ids: [base.id], sequence: 1 })
    expect(useOrganizer.getState().library.marks.size).toBe(1)
    useTaskStore.setState({ tasks: {}, ids: [], sequence: 2 })
    expect(readLibrary(readPreference(key)).marks.size).toBe(0)
    vi.stubGlobal('localStorage', undefined)
    toggleFavorite('session')
    expect(useOrganizer.getState().library.marks.get('session')?.favorite).toBe(true)
    expect(useView.getState().notice?.error).toBe(true)
  } finally { stop() }
})
