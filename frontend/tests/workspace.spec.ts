import { expect, test, type Page } from '@playwright/test'
import type { Task } from '../src/types/task'
import { base, openApp, openOptions } from './fixture'

const button = (page: Page, name: string) => page.getByRole('button', { name, exact: true })
const choose = (page: Page, name: string) => page.getByRole('checkbox', { name: `选择：${name}`, exact: true })
const rows = (page: Page) => page.getByRole('list', { name: '任务列表' }).getByRole('listitem')
const entry = async (page: Page, action: string) => {
  await rows(page).first().click({ button: 'right' })
  await page.getByRole('menuitem', { name: action, exact: true }).click()
}
const other: Task = { ...base, id: 't2', name: 'music.FLAC', createdAt: base.createdAt - 1 }
const active: Task = { ...base, id: 't3', name: 'movie.mp4', createdAt: base.createdAt - 2, status: 'downloading' }

test('工作区多选：Shift 连选、混合状态跳过、过滤后不操作旧选区', async ({ page }) => {
  const { calls } = await openApp(page, [base, other, active])
  await choose(page, base.name).check()
  await choose(page, active.name).click({ modifiers: ['Shift'] })
  await expect(page.getByText('已选择 3 项')).toBeVisible()
  await button(page, '批量继续下载').click()
  await expect(page.getByRole('status')).toContainText('成功 2 项，跳过 1 项')
  expect(calls.filter(([name]) => name === 'Resume')).toEqual([['Resume', base.id], ['Resume', other.id]])
  await expect(choose(page, active.name)).toBeChecked()
  await page.getByLabel('搜索任务').fill('music')
  await expect(page.getByRole('group', { name: '批量操作' })).toHaveCount(0)
  await expect(rows(page)).toHaveCount(1)
  await page.getByLabel('全选当前列表').check()
  await button(page, '批量移入回收站').click()
  await expect(page.getByRole('dialog')).toContainText(other.name)
  await expect(page.getByRole('dialog')).not.toContainText(active.name)
  expect(calls.some(([method]) => method === 'Trash')).toBe(false)
  await button(page, '确认移入回收站').click()
  await expect(page.getByRole('dialog')).toHaveCount(0)
  expect(calls.at(-1)).toEqual(['Trash', other.id])
})

test('万条列表保持虚拟渲染，支持全选、清除、跳转末项、按资源筛选与调整列', async ({ page }) => {
  await openApp(page)
  await page.evaluate(source => {
    const tasks = Array.from({ length: 10001 }, (_, index) => ({ ...source, id: `task-${index}`,
      name: index === 10000 ? 'last.ZIP' : `notes-${index}.pdf`, createdAt: source.createdAt - index }))
    window.dispatchEvent(new CustomEvent('task:progress', { detail: { sequence: 2, tasks, removed: [], globalSpeedLimit: 0 } }))
  }, base)
  await expect(rows(page).first()).toContainText('notes-0.pdf')
  expect(await rows(page).count()).toBeLessThan(60)
  await page.keyboard.press('Control+a')
  await expect(page.getByText('已选择 10001 项')).toBeVisible()
  await page.keyboard.press('Escape')
  await expect(page.getByRole('group', { name: '批量操作' })).toHaveCount(0)
  await button(page, '紧凑视图').click()
  await expect(rows(page).first()).toHaveCSS('height', '40px')
  await page.locator('.task-scroller').evaluate(element => { element.scrollTop = element.scrollHeight })
  await expect(rows(page).last()).toContainText('last.ZIP')
  expect(await rows(page).count()).toBeLessThan(60)
  await button(page, '资源分类').click()
  await button(page, '压缩包').click()
  await expect(rows(page)).toHaveCount(1)
  await page.getByLabel('自定义列').click()
  await page.getByRole('checkbox', { name: '上传速度', exact: true }).check()
  await page.keyboard.press('Escape')
  await expect(button(page, '按上传速度排序')).toBeVisible()
  const resize = page.getByRole('separator', { name: '调整大小列宽' })
  await resize.press('ArrowRight')
  await expect(resize).toHaveAttribute('aria-valuenow', '100')
  await button(page, '全部任务').click()
  await button(page, '按文件名排序').click()
  await expect(rows(page).first()).toContainText('last.ZIP')
})

test('窗口缩放与详情面板改变可用宽度时，任务工具栏、表头和虚拟行保持对齐', async ({ page }) => {
  await openApp(page, Array.from({ length: 64 }, (_, i) => ({ ...base, id: `file-${i}`, name: `file-${i}.pdf` })))
  const header = page.locator('.task-header')
  const checkGrid = async (limit: number, height: number) => {
    await expect(rows(page).first()).toHaveCSS('height', `${height}px`)
    await expect.poll(() => page.locator('.tasks').evaluate((root, cap) => {
      const scroll = root.querySelector('.task-scroller')!
      const head = root.querySelector('.task-header')!.getBoundingClientRect()
      const outer = root.getBoundingClientRect()
      const aligned = [...root.querySelectorAll('.list-toolbar, .queue-groups, .selection-bar')].every(item => {
        const rect = item.getBoundingClientRect()
        return !rect.width || (Math.abs(rect.left - head.left) < 1 && rect.width === cap)
      })
      const cols = (selector: string) => getComputedStyle(root.querySelector(selector)!).gridTemplateColumns
      return {
        overflow: scroll.scrollWidth - scroll.clientWidth,
        width: head.width === Math.min(cap, scroll.clientWidth),
        centered: outer.width <= cap || (aligned && Math.abs(head.left - outer.left - (outer.right - head.right)) < 1),
        tracks: cols('.task-header') === cols('.task-row'),
      }
    }, limit)).toEqual({ overflow: 0, width: true, centered: true, tracks: true })
  }
  await page.getByLabel('全选当前列表').check()
  for (const [width, height] of [[1180, 760], [1920, 1080], [2560, 1440], [3440, 1440], [3840, 2160], [900, 600]] as const) {
    await page.setViewportSize({ width, height })
    await button(page, '标准视图').click()
    await checkGrid(1600, 64)
    await button(page, '紧凑视图').click()
    await checkGrid(1600, 40)
    expect(await header.locator('.column-header').first().evaluate(node => node.clientWidth)).toBeLessThanOrEqual(600)
  }
  await page.setViewportSize({ width: 1920, height: 1080 })
  await rows(page).first().locator('.task-file').click()
  await expect(page.getByRole('complementary', { name: '任务详情' })).toBeVisible()
  await checkGrid(1600, 40)
  await button(page, '关闭详情').click()
  await button(page, '迷你模式').click()
  await checkGrid(1080, 40)
  await button(page, '返回完整界面').click()
  await checkGrid(1600, 40)
  await page.locator('.task-scroller').evaluate(node => { node.scrollTop = node.scrollHeight })
  await expect(rows(page).last()).toHaveAttribute('aria-posinset', '64')
  await checkGrid(1600, 40)
})

test('宽屏拖动和键盘调列从真实宽度开始；仅保存手动列宽，恢复默认后重新自适应', async ({ page }) => {
  await page.setViewportSize({ width: 2560, height: 1440 })
  await openApp(page, [base])
  await button(page, '紧凑视图').click()
  const handle = page.getByRole('separator', { name: '调整大小列宽' })
  const width = () => button(page, '按大小排序').evaluate(node => node.getBoundingClientRect().width)
  const original = await width()
  expect(original).toBeGreaterThan(90)
  const box = (await handle.boundingBox())!
  const x = box.x + 4, y = box.y + box.height / 2
  await page.mouse.move(x, y)
  await page.mouse.down()
  await page.mouse.move(x + 36, y, { steps: 4 })
  await page.mouse.up()
  await expect(handle).toHaveAttribute('aria-valuenow', String(original + 36))
  expect((await handle.boundingBox())!.x - box.x).toBeCloseTo(36)
  await handle.press('ArrowLeft')
  expect(await width()).toBe(original + 26)
  await expect.poll(() => page.evaluate(() => JSON.parse(localStorage.getItem('task-columns') ?? '{}').widths)).toEqual({ size: original + 26 })
  await page.setViewportSize({ width: 900, height: 600 })
  expect(await width()).toBe(original + 26)
  await page.getByLabel('自定义列').click()
  await button(page, '恢复默认列宽与列').click()
  await expect.poll(() => page.locator('.task-scroller').evaluate(node => node.scrollWidth - node.clientWidth)).toBe(0)
  await page.setViewportSize({ width: 2560, height: 1440 })
  await expect.poll(width).toBe(original)
})

test('右键文件操作、导入导出均须确认，回收站还原不删文件', async ({ page }) => {
  const completed: Task = { ...base, status: 'completed', downloaded: base.total }
  const { calls, emit } = await openApp(page, [completed])
  const submit = async (name: string) => {
    await button(page, name).click()
    await expect(page.getByRole('dialog')).toHaveCount(0)
  }
  await button(page, '导入任务').click()
  await submit('取消')
  await button(page, '导出任务').click()
  await submit('取消')
  await button(page, '导出任务').click()
  await expect(page.getByRole('dialog')).toContainText(completed.name)
  expect(calls.some(([name]) => name === 'Import' || name === 'Export')).toBe(false)
  await submit('选择位置并导出')
  expect(calls.at(-1)).toEqual(['Export', [completed.id]])
  await button(page, '导入任务').click()
  await submit('选择文件并导入')
  expect(calls.at(-1)).toEqual(['Import'])
  await entry(page, '打开文件')
  expect(calls.some(([name]) => name === 'OpenFile')).toBe(false)
  await submit('确认打开')
  expect(calls.at(-1)).toEqual(['OpenFile', completed.id])
  await entry(page, '重命名')
  await page.getByLabel('新文件名').fill('新笔记.pdf')
  await submit('确认重命名')
  expect(calls.at(-1)).toEqual(['Rename', completed.id, '新笔记.pdf'])
  await entry(page, '移入回收站')
  await submit('确认移入回收站')
  await emit({ sequence: 2, tasks: [{ ...completed, trashed: true, revision: 2 }], removed: [], globalSpeedLimit: 0 })
  await expect(rows(page)).toHaveCount(0)
  await button(page, '回收站').click()
  await entry(page, '删除任务及文件')
  await expect(page.getByRole('dialog')).toContainText('无法撤销')
  await submit('取消')
  await button(page, '还原任务').click()
  await expect.poll(() => calls.at(-1)).toEqual(['Restore', completed.id])
  expect(calls.some(([name]) => name === 'RemoveWithFile' || name === 'Remove')).toBe(false)
  await emit({ sequence: 3, tasks: [{ ...completed, revision: 3 }], removed: [], globalSpeedLimit: 0 })
  await expect(rows(page)).toHaveCount(0)
  await button(page, '全部任务').click()
  await entry(page, '删除任务及文件')
  await submit('确认删除任务及文件')
  expect(calls.at(-1)).toEqual(['RemoveWithFile', completed.id])
})

test('队列按后端顺序呈现，键盘移位、修改优先级与设置计划时间', async ({ page }) => {
  const { calls, emit } = await openApp(page, [{ ...base, status: 'queued' }, { ...other, status: 'queued' }])
  await emit({ sequence: 2, tasks: [], removed: [], globalSpeedLimit: 0, queue: [other.id, base.id] })
  await button(page, '等待下载').click()
  await expect(rows(page).first()).toContainText(other.name)
  await button(page, `调整队列：${base.name}`).press('ArrowUp')
  await expect.poll(() => calls.at(-1)).toEqual(['MoveBefore', base.id, other.id])
  await emit({ sequence: 3, tasks: [], removed: [], globalSpeedLimit: 0, queue: [base.id, other.id] })
  await expect(rows(page).first()).toContainText(base.name)
  await button(page, `调整队列：${other.name}`).dragTo(rows(page).first(), { targetPosition: { x: 130, y: 10 } })
  await expect.poll(() => calls.at(-1)).toEqual(['MoveBefore', other.id, base.id])
  await entry(page, '设置下载优先级')
  await page.getByRole('radio', { name: '高', exact: true }).check()
  await button(page, '保存优先级').click()
  await expect(page.getByRole('dialog')).toHaveCount(0)
  expect(calls.at(-1)).toEqual(['SetPriority', base.id, 1])
  await entry(page, '定时下载')
  const at = '2099-01-01T08:30'
  await page.getByRole('combobox', { name: '开始时间' }).fill(at)
  await button(page, '保存计划').click()
  await expect(page.getByRole('dialog')).toHaveCount(0)
  expect(calls.at(-1)).toEqual(['Schedule', base.id, await page.evaluate(time => Date.parse(time), at)])
})

test('BT 详情仅显示真实元数据、分享率与上传曲线；HTTP 分块和日志按需读取', async ({ page }) => {
  const torrent: Task = { ...other, status: 'seeding', seed: true, uploaded: 1048576, uploadSpeed: 2048,
    url: `magnet:?xt=urn:btih:${'a'.repeat(40)}`, bt: {
      name: '音频', hash: 'a'.repeat(40), files: [{ index: 0, path: 'album/one.flac', size: 1000, downloaded: 1000, priority: 2 }],
      peers: ['127.0.0.1:6881'], trackers: ['https://example.org/announce'], pieces: 20, completedPieces: 20, seeds: 1, leeches: 2,
    } }
  const { calls } = await openApp(page, [torrent, base])
  await expect(page.getByRole('contentinfo')).toContainText('2 KB/s')
  await button(page, '正在做种').click()
  await rows(page).first().click()
  const detail = page.getByRole('complementary', { name: '任务详情' })
  const tab = (name: string) => detail.getByRole('tab', { name, exact: true })
  await expect(detail).toContainText('累计上传1 MB')
  await tab('文件').click()
  await expect(detail).toContainText('album/one.flac')
  await tab('分片').click()
  await expect(detail).toContainText('20 / 20')
  await tab('连接').click()
  await expect(detail).toContainText('127.0.0.1:6881')
  await tab('Tracker').click()
  await expect(detail).toContainText('https://example.org/announce')
  await tab('速度').click()
  await expect(detail.getByRole('img', { name: '实时下载及上传曲线' })).toBeVisible()
  await button(page, '已暂停').click()
  await rows(page).first().click()
  await expect(tab('Tracker')).toHaveCount(0)
  expect(calls.some(([name]) => name === 'Details')).toBe(false)
  await tab('分片').click()
  await expect(detail).toContainText('暂无已保存的校验块')
  await tab('日志').click()
  await expect(detail).toContainText('暂无运行记录')
  expect(calls.at(-1)).toEqual(['Details', base.id])
})

test('做种可暂停或经确认结束，不会删除本地文件', async ({ page }) => {
  const { calls } = await openApp(page, [{ ...base, status: 'seeding', seed: true,
    url: `magnet:?xt=urn:btih:${'a'.repeat(40)}`, downloaded: base.total }])
  await rows(page).first().click()
  const detail = page.getByRole('complementary', { name: '任务详情' })
  await detail.getByRole('button', { name: '结束做种', exact: true }).click()
  await expect(page.getByRole('dialog')).toContainText('已下载的文件会保留')
  expect(calls.some(([name]) => name === 'FinishSeeding')).toBe(false)
  await button(page, '确认结束做种').click()
  await expect.poll(() => calls.at(-1)).toEqual(['FinishSeeding', base.id])
})

test('文件处理插件须手动预览，建议只回填，最后一步才重命名', async ({ page }) => {
  const completed: Task = { ...base, name: 'A   book.pdf', status: 'completed', downloaded: base.total }
  const { calls } = await openApp(page, [completed])
  const previews: unknown[][] = []
  await page.exposeFunction('suggest', (...args: unknown[]) => { previews.push(args); return 'A book.pdf' })
  await page.evaluate(() => {
    type Invoke = (method: string, ...args: unknown[]) => Promise<unknown>
    const bridge = window as typeof window & { invoke: Invoke; suggest: (...args: unknown[]) => Promise<string> }
    const invoke = bridge.invoke
    bridge.invoke = async (method, ...args) => {
      if (method === 'Plugins') return [
        { id: 'disabled', name: '已禁用', type: 'processor', enabled: false },
        { id: 'resolver', name: '网页', type: 'resolver', enabled: true },
        { id: 'organize', name: '文件整理', type: 'processor', enabled: true, version: '1.0.0' },
      ]
      return method === 'SuggestName' ? bridge.suggest(...args) : invoke(method, ...args)
    }
  })
  await entry(page, '重命名')
  await page.getByText('文件名建议', { exact: true }).click()
  await expect(await openOptions(page.getByLabel('选择文件处理插件'))).toHaveText(['文件整理 · 1.0.0'])
  await page.keyboard.press('Escape')
  expect(previews).toEqual([])
  await button(page, '预览建议').click()
  await expect(button(page, '使用建议')).toBeVisible()
  expect(previews).toEqual([[completed.id, 'organize']])
  await expect(page.getByLabel('新文件名')).toHaveValue(completed.name)
  await button(page, '使用建议').click()
  await expect(page.getByLabel('新文件名')).toHaveValue('A book.pdf')
  expect(calls.some(([name]) => name === 'Rename')).toBe(false)
  await button(page, '确认重命名').click()
  await expect(page.getByRole('dialog')).toHaveCount(0)
  expect(calls.at(-1)).toEqual(['Rename', completed.id, 'A book.pdf'])
})
