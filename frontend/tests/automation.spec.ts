import { expect, test, type Page } from '@playwright/test'
import type { Config, Preview, Rule, View } from '../src/features/automation/model'
import { openApp } from './fixture'

const button = (page: Page, name: string) => page.getByRole('button', { name, exact: true })
const toggle = (page: Page, name: string) => page.getByRole('switch', { name, exact: true })
const MiB = 1024 * 1024
const rule = (name: string): Rule => ({
  name, domain: 'files.test', enabled: true, extensions: [], minBytes: 0, maxBytes: 0,
  action: { maxConnections: 4, speedLimit: 0, directory: '', priority: 0 },
})

// The Go tests exercise the real evaluator and wall clock. These fixtures
// exercise editing, wire payloads, ordering, errors and the explanation UI.
async function openAutomation(page: Page, rules: Rule[] = []) {
  const { calls } = await openApp(page)
  let config: Config = { sites: [], schedules: [], rules }
  function view(): View {
    return { config, regularLimit: 8 * MiB, active: config.schedules.findIndex(s => s.enabled) }
  }
  await page.exposeFunction('automationMock', (name: string, ...args: unknown[]) => {
    calls.push([name, ...args])
    if (name === 'SaveAutomation') {
      const next = args[0] as Config
      if (next.sites.some(site => site.domain.includes('/'))) throw new Error('域名不能包含路径')
      config = next
    }
    if (name === 'PreviewAutomation') {
      const result: Preview = {
        action: { maxConnections: 8, speedLimit: MiB, priority: 1, directory: 'D:\\资料' },
        steps: [
          { site: false, label: '大型压缩包', state: 'matched', changes: [{ field: 'connections', owner: 0 }, { field: 'speed', owner: 1 }] },
          { site: false, label: '慢速', state: 'disabled', changes: [] },
          { site: true, label: 'files.test', state: 'matched', changes: [{ field: 'speed', owner: 1 }, { field: 'directory', owner: 3 }] },
        ],
      }
      return result
    }
    return view()
  })
  await page.evaluate(() => {
    type Invoke = (name: string, ...args: unknown[]) => Promise<unknown>
    const bridge = window as typeof window & { invoke: Invoke; automationMock: Invoke }
    const invoke = bridge.invoke
    bridge.invoke = (name, ...args) => ['GetAutomation', 'SaveAutomation', 'PreviewAutomation'].includes(name)
      ? bridge.automationMock(name, ...args) : invoke(name, ...args)
  })
  await button(page, '工具箱').click()
  await button(page, '自动化规则').click()
  await expect(button(page, '站点规则')).toBeVisible()
  return { saved: () => config, requests: (method: string) => calls.filter(([n]) => method === n).map(([, ...args]) => args) }
}

test('站点规则：验证手动优先提示、失败保留草稿、编辑启停与确认删除', async ({ page }) => {
  await page.setViewportSize({ width: 900, height: 600 })
  const app = await openAutomation(page)
  await expect(page.getByText(/非默认目录和非零手动选项优先/)).toBeVisible()
  await button(page, '添加站点').click()
  const dialog = page.getByRole('dialog')
  await dialog.getByLabel('站点域名').fill('files.test/bad')
  await dialog.getByLabel('最大连接数').fill('65')
  await button(page, '保存').click()
  await expect(dialog.getByRole('alert')).toContainText('1 至 64')
  expect(app.requests('SaveAutomation')).toEqual([])
  await dialog.getByLabel('最大连接数').fill('64')
  await dialog.getByLabel('单任务限速').fill('1.5')
  await button(page, '选择目录').click()
  await expect(dialog.getByLabel('保存目录')).toHaveValue('D:\\资料')
  await button(page, '保存').click()
  await expect(dialog.getByRole('alert')).toContainText('域名不能包含路径')
  await expect(dialog.getByLabel('最大连接数')).toHaveValue('64')
  await dialog.getByLabel('站点域名').fill('files.test')
  await button(page, '保存').click()
  await expect(dialog).toHaveCount(0)
  expect(app.saved().sites).toEqual([{ ...rule(''), action: { maxConnections: 64, speedLimit: 1.5 * MiB, directory: 'D:\\资料', priority: 0 } }])
  await button(page, '编辑：files.test').click()
  await dialog.getByLabel('最大连接数').fill('12')
  await button(page, '保存').click()
  await expect(page.getByText('12 路', { exact: true })).toBeVisible()
  await toggle(page, '启用：files.test').click()
  await expect(toggle(page, '启用：files.test')).toHaveAttribute('aria-checked', 'false')
  expect(app.saved().sites[0]?.enabled).toBe(false)
  await button(page, '删除：files.test').click()
  await button(page, '取消').click()
  expect(app.saved().sites).toHaveLength(1)
  await button(page, '删除：files.test').click()
  await button(page, '确认删除').click()
  await expect(page.getByText('暂无站点规则')).toBeVisible()
  expect(app.saved().sites).toHaveLength(0)
})

test('分时限速：星期、跨午夜、常规值与禁用后的限速显示', async ({ page }) => {
  const app = await openAutomation(page)
  await button(page, '分时限速').click()
  await button(page, '添加时段').click()
  for (const day of ['周二', '周三', '周四', '周五']) await button(page, day).click()
  const dialog = page.getByRole('dialog')
  const start = dialog.getByRole('combobox', { name: '开始时间' })
  const end = dialog.getByRole('combobox', { name: '结束时间' })
  await start.fill('24:11')
  await button(page, '保存').click()
  await expect(start).toHaveAttribute('aria-invalid', 'true')
  await expect(dialog.getByRole('alert')).toContainText('HH:mm')
  expect(app.requests('SaveAutomation')).toHaveLength(0)
  await start.press('ArrowDown')
  const panel = page.getByRole('dialog', { name: '选择时间', exact: true })
  const hours = panel.getByRole('listbox', { name: '小时' })
  const minutes = panel.getByRole('listbox', { name: '分钟' })
  await expect(hours.getByRole('option')).toHaveCount(24)
  await expect(minutes.getByRole('option')).toHaveCount(60)
  await page.keyboard.press('End')
  await expect(hours.getByRole('option', { name: '23' })).toBeFocused()
  await page.keyboard.press('Enter')
  await page.keyboard.press('ArrowRight')
  await page.keyboard.press('Home')
  await expect(minutes.getByRole('option', { name: '00' })).toBeFocused()
  await minutes.getByRole('option', { name: '30' }).click()
  await expect(start).toBeFocused()
  await expect(start).toHaveValue('23:30')
  await expect(dialog.getByRole('alert')).toHaveCount(0)
  await end.fill('23:30')
  await button(page, '保存').click()
  await expect(dialog.getByRole('alert')).toContainText('不同的开始和结束时间')
  await end.fill('01:30')
  await expect(dialog).toContainText('跨午夜，次日 01:30 结束')
  await dialog.getByLabel('时段全局限速').fill('2')
  await button(page, '保存').click()
  await expect(page.getByText('生效中', { exact: true })).toBeVisible()
  expect(app.saved().schedules).toEqual([{ enabled: true, weekdays: [1], start: '23:30', end: '01:30', speedLimit: 2 * MiB }])
  await expect(page.locator('.automation-week figcaption')).toContainText('当前全局限速 2 MiB/s')
  await expect(page.locator('.automation-week figcaption')).toContainText('常规限速：8 MiB/s')
  await expect(page.locator('.automation-day i')).toHaveCount(2)
  await toggle(page, '启用：23:30 – 01:30').click()
  await expect(page.locator('.automation-week figcaption')).toContainText('当前全局限速 8 MiB/s')
  await expect(page.locator('.automation-day i')).toHaveCount(0)
  expect(app.requests('SetGlobalSpeedLimit')).toEqual([])
})

test('下载规则：组合条件、动作预设、优先级和离线冲突预览', async ({ page }) => {
  const app = await openAutomation(page, [rule('慢速')])
  await button(page, '下载规则').click()
  await button(page, '添加规则').click()
  const dialog = page.getByRole('dialog')
  await dialog.getByLabel('规则名称').fill('大型压缩包')
  await dialog.getByLabel('域名（可选）').fill('files.test')
  await dialog.getByLabel('文件类型（扩展名）').fill('zip, tar.gz')
  await dialog.getByLabel('最小值（MiB）').fill('1.5')
  await dialog.getByLabel('最大值（MiB）').fill('1')
  await button(page, '低占用 · 2 路').click()
  await button(page, '保存').click()
  await expect(dialog.getByRole('alert')).toContainText('最小值不能大于最大值')
  await dialog.getByLabel('最大值（MiB）').fill('10')
  await button(page, '保存').click()
  await button(page, '上移：大型压缩包').click()
  await expect(button(page, '上移：大型压缩包')).toBeDisabled()
  await toggle(page, '启用：慢速').click()
  await expect(toggle(page, '启用：慢速')).toHaveAttribute('aria-checked', 'false')
  expect(app.saved().rules).toEqual([
    { ...rule('大型压缩包'), minBytes: 1.5 * MiB, maxBytes: 10 * MiB, extensions: ['zip', 'tar.gz'],
      action: { maxConnections: 2, speedLimit: MiB, directory: '', priority: -1 } },
    { ...rule('慢速'), enabled: false },
  ])
  const savedCount = app.requests('SaveAutomation').length
  await button(page, '规则预览').click()
  await page.getByLabel('示例下载地址').fill('https://files.test/archive.zip')
  await page.getByLabel('文件大小（MiB）').fill('2')
  await page.getByText('模拟手动设置', { exact: true }).click()
  await page.getByLabel('最大连接数').fill('8')
  await button(page, '预览匹配').click()
  const trace = page.getByRole('region', { name: '匹配结果' })
  await expect(trace).toContainText('手动设置优先')
  await expect(trace).toContainText('冲突，沿用第 1 项')
  await expect(trace).toContainText('已禁用')
  expect(app.requests('PreviewAutomation')).toEqual([[{
    url: 'https://files.test/archive.zip', name: '', maxConnections: 8, speedLimit: 0, directory: '', priority: 0,
  }, 2 * MiB]])
  expect(app.requests('SaveAutomation')).toHaveLength(savedCount)
  for (const method of ['Resolve', 'Create', 'CreateBatch']) expect(app.requests(method)).toEqual([])
  await page.getByLabel('示例下载地址').fill('https://files.test/other')
  await expect(trace).toHaveCount(0)
})

test('自动化：切换语言时保留规则草稿和用户文本', async ({ page }) => {
  const app = await openAutomation(page)
  await button(page, '下载规则').click()
  await button(page, '添加规则').click()
  const dialog = page.getByRole('dialog')
  const title = '站点规则 $t(设置) {{0}}'
  await dialog.getByLabel('规则名称').fill(title)
  await dialog.getByLabel('文件类型（扩展名）').fill('zip')
  await page.evaluate(() => window.dispatchEvent(new CustomEvent('downplus:locale', { detail: 'en-US' })))
  await expect(dialog.getByLabel('Rule name')).toHaveValue(title)
  await expect(dialog.getByLabel('File extensions')).toHaveValue('zip')
  await button(page, 'Light · 2 connections').click()
  await button(page, 'Save').click()
  await expect(toggle(page, `Enable: ${title}`)).toHaveAttribute('aria-checked', 'true')
  expect(app.saved().rules[0]?.name).toBe(title)
  await button(page, 'Speed schedule').click()
  await button(page, 'Add window').click()
  await expect(button(page, 'Mon')).toHaveAttribute('aria-pressed', 'true')
  await expect(button(page, 'Sun')).toHaveAttribute('aria-pressed', 'false')
})
