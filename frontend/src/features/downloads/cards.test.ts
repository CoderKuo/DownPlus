import { afterEach, expect, it, vi } from 'vitest'
import { createElement } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
import { setLocale } from '@/i18n'
import { base } from '../../../tests/fixture'
import { CardControls } from './TaskCards'
import { TaskRow } from './TaskRow'
import { useAppearance } from '../personal/appearance-store'
import { useView } from '@/stores/view'
import { cardBox, cardLayout, cardsInBox, gap, readCards, saveCards, thumbnail, useCards } from './cards'

vi.mock('@wailsio/runtime', () => ({ Call: { ByName: vi.fn() }, Events: {} }))
// Server rendering uses the store's initial snapshot.
vi.mock('@/stores/tasks', async () => {
  const { create } = await import('zustand')
  const { base } = await import('../../../tests/fixture')
  return { useTaskStore: create(() => ({ tasks: { [base.id]: base } })) }
})
const defaults = { enabled: false, size: thumbnail.initial }
afterEach(() => {
  setLocale('zh-CN')
  useCards.setState(defaults, true)
  useAppearance.setState({ compact: false })
  useView.setState({ notice: null })
  vi.unstubAllGlobals()
})

it('卡片模式与尺寸分别保存，损坏的设置安全降级，外观设置切换回紧凑列表', () => {
  let value = '{'
  vi.stubGlobal('localStorage', { getItem: () => value, setItem: (_: string, raw: string) => { value = raw } })
  expect(readCards()).toEqual(defaults)
  for (const size of [-10, 81, null, '128', 10000]) {
    value = JSON.stringify({ enabled: '1', size })
    expect(readCards()).toEqual(defaults)
  }
  saveCards({ enabled: true })
  saveCards({ size: thumbnail.max })
  expect(readCards()).toEqual({ enabled: true, size: thumbnail.max })
  useAppearance.setState({ compact: true })
  expect(readCards()).toEqual({ enabled: false, size: thumbnail.max })
})

it('本地存储禁用时，仍可在会话中切换模式和尺寸', () => {
  vi.stubGlobal('localStorage', { setItem() { throw new Error() } })
  saveCards({ enabled: true, size: thumbnail.min })
  expect(useCards.getState()).toEqual({ enabled: true, size: thumbnail.min })
  expect(useView.getState().notice?.error).toBe(true)
})

it('卡片沿用标准视图的状态、操作与进度，无图片时仅渲染图标，英文文案已注册', () => {
  const props = { ids: [base.id], id: base.id, onEdit: vi.fn() }
  const render = (card: boolean) => renderToStaticMarkup(createElement(TaskRow, { ...props, card }))
  for (const html of [render(false), render(true)]) {
    expect(html).toContain('已暂停')
    expect(html).toContain('aria-label="继续下载"')
    expect(html).toContain('aria-valuenow="50"')
    expect(html).toContain('aria-label="选择：notes.pdf"')
  }
  expect(render(false)).not.toContain('card-cover')
  expect(render(true)).toContain('class="file-icon"')
  expect(render(true)).not.toContain('<img')
  setLocale('en-US')
  const controls = renderToStaticMarkup(createElement(CardControls, { ids: props.ids }))
  expect(controls).toContain('aria-label="Thumbnail size"')
  expect(controls + render(true)).not.toMatch(/\p{Script=Han}/u)
})

it('网格响应宽度及缩略图尺寸，列宽与间隔始终填满可用宽度', () => {
  expect(cardLayout(0, 128).columns).toBe(1)
  expect(cardLayout(547, 128).columns).toBe(1)
  expect(cardLayout(548, 128).columns).toBe(2)
  const large = cardLayout(1293, thumbnail.max), small = cardLayout(1293, thumbnail.min)
  expect(large.columns).toBeLessThan(small.columns)
  expect(large.row - small.row).toBe(thumbnail.max - thumbnail.min)
  expect(small.columns * small.stride + gap).toBeCloseTo(1293)
})

it('框选支持反向、追加、行列间隙和末尾不满一行', () => {
  const grid = cardLayout(548, 128), ids = ['a', 'b', 'c', 'd', 'e']
  const { row, stride } = grid
  const box = cardBox({ x: stride + 24, y: row * 3 }, { x: stride + 16, y: 20 })
  expect([...cardsInBox(ids, grid, box, new Set(['c']))]).toEqual(['c', 'b', 'd'])
  expect([...cardsInBox(ids, grid, { left: stride, top: 0, width: gap, height: 800 })]).toEqual([])
  expect([...cardsInBox(ids, grid, { left: 0, top: row, width: 500, height: gap })]).toEqual([])
  expect([...cardsInBox(ids, grid, { left: 13, top: row, width: 500, height: 800 })]).toEqual(['c', 'd', 'e'])
})

it('跨虚拟窗口选中一万条记录中的指定列，不误选相邻列', () => {
  const grid = cardLayout(820, 128)
  const ids = Array.from({ length: 10001 }, (_, i) => String(i))
  const selected = cardsInBox(ids, grid, { left: grid.stride + 15, top: 0, width: 0, height: 999999 })
  expect([...selected]).toEqual(ids.filter((_, i) => i % grid.columns === 1))
})
