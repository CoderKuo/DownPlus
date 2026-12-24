import { expect, test, type Page } from '@playwright/test'
import type { FloatingStyle, FloatingSummary } from '../src/features/compact/compact'
import { base, choose, openApp } from './fixture'

const button = (page: Page, name: string) => page.getByRole('button', { name, exact: true })

// One browser page per native WebView. Relay only the same confirmed input
// suggestion the desktop service routes to the main window, not a task action.
async function openPanel(main: Page, style?: FloatingStyle) {
  const panel = await main.context().newPage()
  await panel.setViewportSize({ width: 320, height: 120 })
  const calls: [string, ...unknown[]][] = []
  const summary: FloatingSummary = { style, locale: 'zh-CN', active: 2, seeding: 0, speed: 1048576, upload: 2048, downloaded: 50, total: 200 }
  const errors = new Set<string>()
  await panel.exposeFunction('invoke', async (name: string, ...args: unknown[]) => {
    calls.push([name, ...args])
    if (errors.has(name)) throw new Error('unavailable')
    if (name === 'FloatingStats') return summary
    if (name === 'SetFloatingStyle' && style) {
      const [revision, opacity, snap, clickThrough] = args as [number, number, boolean, boolean]
      if (revision !== style.revision) throw new Error('stale revision')
      Object.assign(style, { revision: revision + 1, opacity, snap, clickThrough })
      return style
    }
    if (name === 'PrefillFloatingLinks') {
      await main.evaluate(detail => window.dispatchEvent(new CustomEvent('desktop:input', { detail })), args[0])
    }
  })
  await panel.route(/\/@wailsio\/runtime\/dist\/index\.js|\/@wailsio_runtime\.js/, route => route.fulfill({
    contentType: 'text/javascript',
    body: `
      export const Call = { ByName(name, ...args) {
        if (!name.startsWith('main.TaskService.')) throw new Error('unexpected service')
        return window.invoke(name.slice('main.TaskService.'.length), ...args)
      } }
      export const Events = { On() { throw new Error('unexpected main-window subscription') } }
      export const Window = {
        Close: () => window.invoke('Close'),
        SetAlwaysOnTop: value => window.invoke('SetAlwaysOnTop', value),
      }
    `,
  }))
  await panel.goto('/?window=floating')
  await expect(panel.getByRole('progressbar')).toHaveAttribute('aria-valuenow', '25')
  await expect(panel.locator('.floating-window header img')).toHaveJSProperty('naturalWidth', 128)
  const drop = (value: string) => panel.getByRole('main').evaluate((target, value) => {
    const dataTransfer = new DataTransfer()
    dataTransfer.setData('text/uri-list', value)
    return target.dispatchEvent(new DragEvent('drop', { bubbles: true, cancelable: true, dataTransfer }))
  }, value)
  return { panel, calls, summary, errors, drop }
}

test('迷你模式复用筛选、搜索、选区、进度和操作，返回保留列表偏好', async ({ page }) => {
  await page.setViewportSize({ width: 900, height: 600 })
  const { calls, emit } = await openApp(page, [base, { ...base, id: 'other', name: 'other.zip', url: 'https://example.org/other.zip' }])
  const mark = page.getByRole('img', { name: 'Down+', exact: true }).locator('img')
  await expect(mark).toHaveJSProperty('naturalWidth', 128)
  await expect(mark).toHaveCSS('width', '29px')
  await expect(mark).toHaveJSProperty('draggable', false)
  await expect(page.locator('link[rel=icon]')).toHaveAttribute('href', '/downplus.svg')
  const loads = () => calls.filter(([name]) => name === 'List').length
  const before = loads()
  await button(page, '已暂停').click()
  await page.getByLabel('搜索任务').fill('notes')
  await button(page, '标准视图').click()
  const selected = page.getByRole('checkbox', { name: `选择：${base.name}` })
  await selected.check()
  await button(page, '迷你模式').click()
  await expect(page.locator('.sidebar')).toBeHidden()
  await expect(mark).toBeVisible()
  await expect(mark).toHaveCSS('width', '25px')
  await expect(mark).toHaveCSS('height', '25px')
  await expect(page.getByLabel('筛选任务', { exact: true })).toHaveText('已暂停')
  await expect(page.getByLabel('搜索任务')).toHaveValue('notes')
  await expect(page.getByRole('list', { name: '任务列表' }).getByRole('listitem')).toHaveCount(1)
  await expect(page.locator('.tasks')).toHaveAttribute('data-compact', 'true')
  await expect(selected).toBeChecked()
  await button(page, '继续下载').click()
  await expect.poll(() => calls.filter(([name]) => name === 'Resume')).toEqual([['Resume', base.id]])
  await button(page, '返回完整界面').click()
  await expect(selected).toBeChecked()
  await expect(button(page, '已暂停')).toHaveAttribute('aria-current', 'page')
  await expect(button(page, '标准视图')).toHaveAttribute('aria-pressed', 'true')
  await expect(page.getByLabel('搜索任务')).toHaveValue('notes')
  await button(page, '迷你模式').click()
  await choose(page.getByLabel('筛选任务', { exact: true }), '全部任务')
  await expect(selected).not.toBeChecked() // actual filter changes still clear old selection
  await emit({ sequence: 2, tasks: [{ ...base, status: 'downloading', revision: 2, speed: 1024, downloaded: base.total * .75 }], removed: [], globalSpeedLimit: 0 })
  await expect(page.getByRole('progressbar')).toHaveAttribute('aria-valuenow', '75')
  await button(page, '暂停下载').click()
  await expect.poll(() => calls.filter(([name]) => name === 'Pause')).toEqual([['Pause', base.id]])
  await page.evaluate(() => window.dispatchEvent(new CustomEvent('downplus:locale', { detail: 'en-US' })))
  await expect(page.getByLabel('Filter tasks')).toHaveText('All tasks')
  await button(page, 'Return to full view').click()
  await expect(page.locator('.sidebar')).toBeVisible()
  expect(loads()).toBe(before)
  expect(calls.some(([method]) => method === 'OpenFloatingWindow' || method === 'FloatingStats')).toBe(false)
})

test('悬浮窗按需打开，失败不干扰主窗', async ({ page }) => {
  const { calls } = await openApp(page, [base], { OpenFloatingWindow: 'unavailable' })
  await button(page, '打开悬浮窗').click()
  await expect(page.getByRole('alert')).toContainText('无法打开悬浮窗')
  await expect(button(page, '打开悬浮窗')).toBeEnabled()
  await expect(page.getByRole('list', { name: '任务列表' })).toContainText(base.name)
  expect(calls.filter(([method]) => method === 'OpenFloatingWindow')).toHaveLength(1)
  expect(calls.some(([method]) => method === 'FloatingStats' || method === 'Close')).toBe(false)
})

test('悬浮窗独立刷新、断线重试、切换置顶、返回与关闭，不启动主窗列表', async ({ page }) => {
  await openApp(page)
  const { panel, calls, summary, errors } = await openPanel(page)
  await expect(panel.getByTitle('下载速度')).toHaveText('1 MB/s')
  await expect(panel.getByTitle('上传速度')).toHaveText('2 KB/s')
  const pin = button(panel, '悬浮窗置顶')
  await expect(pin).toHaveAttribute('aria-pressed', 'true')
  errors.add('SetAlwaysOnTop')
  await pin.click()
  await expect(panel.getByRole('status')).toContainText('操作失败')
  await expect(pin).toHaveAttribute('aria-pressed', 'true')
  errors.delete('SetAlwaysOnTop')
  await pin.click()
  await expect(pin).toHaveAttribute('aria-pressed', 'false')
  await pin.click()
  await expect(pin).toHaveAttribute('aria-pressed', 'true')
  errors.add('FloatingStats')
  await expect(panel.getByText('同步中断，正在重试…')).toBeVisible()
  summary.locale = 'en-US'
  summary.speed = 4096
  summary.total = -1
  errors.delete('FloatingStats')
  await expect(panel.getByTitle('Download speed')).toHaveText('4 KB/s')
  await expect(panel.getByRole('progressbar')).not.toHaveAttribute('aria-valuenow')
  await button(panel, 'Show main window').click()
  await button(panel, 'Close floating window').click()
  await expect.poll(() => calls.filter(([name]) => name !== 'FloatingStats')).toEqual([
    ['SetAlwaysOnTop', false], ['SetAlwaysOnTop', false], ['SetAlwaysOnTop', true], ['ShowMainWindow'], ['Close'],
  ])
  await panel.close()
})

test('悬浮窗绘制双向实时曲线，调整透明度和吸附，主窗打开后恢复鼠标', async ({ page }) => {
  const main = await openApp(page)
  const style: FloatingStyle = { revision: 1, opacity: 100, snap: true, clickThrough: false,
    canOpacity: true, canSnap: true, canClickThrough: true }
  const { panel, summary, calls } = await openPanel(page, style)
  const chart = panel.getByRole('img', { name: '下载和上传速度曲线（最近 60 秒）' })
  await expect(chart).toBeVisible()
  summary.speed = 2048
  summary.upload = 1048576
  await expect(chart.locator('.curve-download circle')).toHaveAttribute('cy', '35.9')
  await expect(chart.locator('.curve-upload circle')).toHaveAttribute('cy', '4.0')
  const settings = button(panel, '悬浮窗设置')
  await settings.click()
  const opacity = panel.getByRole('slider', { name: '不透明度' })
  await opacity.press('ArrowLeft')
  await expect(opacity).toHaveAttribute('aria-valuetext', '95%')
  const snap = panel.getByRole('switch', { name: '自动吸附' })
  await expect(snap).toBeChecked()
  await snap.click()
  await expect(snap).not.toBeChecked()
  await panel.getByRole('switch', { name: '鼠标穿透' }).click()
  await expect(panel.getByRole('status')).toContainText('恢复操作')
  await expect(chart).toBeVisible()
  expect(calls.filter(([method]) => method === 'SetFloatingStyle')).toEqual([
    ['SetFloatingStyle', 1, 95, true, false], ['SetFloatingStyle', 2, 95, false, false],
    ['SetFloatingStyle', 3, 95, false, true],
  ])
  const open = button(page, '打开悬浮窗')
  await expect(open).toHaveAttribute('title', '打开悬浮窗或关闭鼠标穿透')
  await open.click()
  await expect.poll(() => main.calls.filter(([name]) => name === 'OpenFloatingWindow')).toHaveLength(1)
  // The native open operation restores interaction; the next stats poll
  // reflects that change even if the original WebView was never reloaded.
  style.clickThrough = false
  style.revision++
  await expect(settings).toBeVisible()
  await settings.click()
  await expect(opacity).toHaveValue('95')
  await expect(snap).not.toBeChecked()
  await opacity.press('Escape')
  await expect(chart).toBeVisible()
  await panel.close()
})

test('不支持原生窗口特效时说明限制，保留传输曲线和置顶操作', async ({ page }) => {
  const { panel, calls } = await openPanel(page, { revision: 1, opacity: 100, snap: false, clickThrough: false,
    canOpacity: false, canSnap: false, canClickThrough: false })
  await button(panel, '悬浮窗设置').click()
  await expect(panel.getByText('当前平台不支持灰色选项')).toBeVisible()
  await expect(panel.getByRole('slider')).toBeDisabled()
  await expect(panel.getByRole('switch', { name: '自动吸附' })).toBeDisabled()
  await expect(panel.getByRole('switch', { name: '鼠标穿透' })).toBeDisabled()
  await button(panel, '悬浮窗设置').click()
  await expect(panel.locator('.floating-curve')).toBeVisible()
  await expect(button(panel, '悬浮窗置顶')).toBeEnabled()
  expect(calls.some(([method]) => method === 'SetFloatingStyle')).toBe(false)
  await panel.close()
})

test('悬浮窗拒绝非法拖入，合法链接待主窗确认且不覆盖新建草稿', async ({ page }) => {
  const main = await openApp(page)
  await button(page, '打开悬浮窗').click()
  const { panel, calls, drop } = await openPanel(page)
  await button(page, '新建任务').click()
  const address = page.getByLabel('下载地址', { exact: true })
  const draft = 'https://example.org/draft'
  const url = 'https://example.org/offered.zip?sig=private'
  await address.fill(draft)
  expect(await drop('file:///tmp/file')).toBe(false)
  await expect(panel.getByRole('status')).toContainText('请拖入有效的下载链接')
  expect(await drop(`# title\r\n${url}\r\n`)).toBe(false)
  await expect(panel.getByRole('status')).toContainText('已发送')
  await expect(address).toHaveValue(draft)
  await button(page, '取消').click()
  await expect(address).toHaveValue(url)
  expect(calls.filter(([name]) => name !== 'FloatingStats')).toEqual([['PrefillFloatingLinks', url]])
  expect(main.calls.some(([name]) => name.startsWith('Create'))).toBe(false)
  await panel.close()
})
