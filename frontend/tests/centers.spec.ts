import { expect, test, type Page } from '@playwright/test'
import type { CloudRequest, Plugin, Subscription } from '../src/services/centers'
import { choose, openApp, openOptions } from './fixture'
import { readFileSync } from 'node:fs'

const { version } = JSON.parse(readFileSync(new URL('../package.json', import.meta.url), 'utf8'))
const button = (page: Page, name: string) => page.getByRole('button', { name, exact: true })
const toggle = (page: Page, name: string) => page.getByRole('switch', { name, exact: true })
const dialog = (page: Page) => page.getByRole('dialog')

type Handler = (...args: unknown[]) => unknown
// 复用 fixture 的运行时拦截和服务名检查，只在本测试页替换有状态的方法。
async function openCenter(page: Page, title: string, handlers: Record<string, Handler> = {}) {
  const { calls } = await openApp(page)
  await page.exposeFunction('centerMock', (name: string, ...args: unknown[]) => {
    calls.push([name, ...args])
    return handlers[name]!(...args)
  })
  await page.evaluate(names => {
    type Invoke = (name: string, ...args: unknown[]) => Promise<unknown>
    const bridge = window as typeof window & { invoke: Invoke; centerMock: Invoke }
    const invoke = bridge.invoke
    bridge.invoke = (name, ...args) => names.includes(name) ? bridge.centerMock(name, ...args) : invoke(name, ...args)
  }, Object.keys(handlers))
  await button(page, title).click()
  await expect(page.locator('main h1')).toContainText(title)
  return (method: string) => calls.filter(([name]) => name === method).map(([, ...args]) => args)
}

test('宽屏下各中心和工具按同一宽度居中，短页面紧贴导航，切换语言和小窗不会挤出导航', async ({ page }) => {
  await page.setViewportSize({ width: 2560, height: 1440 })
  await openCenter(page, '设置', { Plugins: () => [], Subscriptions: () => [] })
  async function aligned(body: string) {
    await expect(page.locator(body)).toBeVisible()
    const bounds = await page.locator('.center-page').evaluate((root, selector) => {
      const rect = (key: string) => root.querySelector(key)!.getBoundingClientRect()
      const area = root.getBoundingClientRect(), scroll = rect('.center-scroll'), inner = rect(selector)
      const edges = [...root.querySelectorAll('.center-toolbar, .setting-nav')].map(node => node.getBoundingClientRect())
      return {
        centered: Math.abs(inner.left - area.left - (area.right - inner.right)) < 1,
        aligned: edges.every(item => item.left === inner.left && item.right === inner.right),
        top: inner.top - scroll.top, width: inner.width, fullScroll: scroll.width === area.width,
      }
    }, body)
    expect(bounds).toEqual({ centered: true, aligned: true, top: 0, width: 1360, fullScroll: true })
  }
  await aligned('.setting-body')
  for (const [title, selector] of [['订阅管理', '.subscription-form'], ['插件中心', '.center-advice'], ['云服务', '.cloud-form'],
    ['工具箱', '.metrics-desk'], ['下载计划', '.planning'], ['文件维护', '.filecare'], ['外观与布局', '.appearance-panel']] as const) {
    await button(page, title).click()
    await aligned(selector)
  }
  const nav = page.locator('.tool-nav')
  for (const locale of ['zh-CN', 'en-US']) {
    await page.evaluate(detail => window.dispatchEvent(new CustomEvent('downplus:locale', { detail })), locale)
    await expect(page.locator('html')).toHaveAttribute('lang', locale)
    for (const [width, height] of [[3840, 2160], [1920, 1080], [1180, 760], [900, 600]] as const) {
      await page.setViewportSize({ width, height })
      const lines = await nav.evaluate(node => {
        const tops = [...node.children].map(child => Math.round(child.getBoundingClientRect().top))
        return [...new Set(tops)].map(y => tops.filter(top => top === y).length)
      })
      expect(lines).toEqual(width === 900 || (locale === 'en-US' && width === 1180) ? [7, 6] : [13])
      expect(await page.locator('.tool-nav, .tool-scroll').evaluateAll(nodes => nodes.map(n => n.scrollWidth - n.clientWidth))).toEqual([0, 0])
    }
  }
})

test('设置：目录、并发、限速与分享率校验；只有明确同意才保存系统集成并切换语言', async ({ page }) => {
  await page.setViewportSize({ width: 900, height: 600 })
  const calls = await openCenter(page, '设置')
  await button(page, '深色').click()
  await page.evaluate(() => window.addEventListener('downplus:locale', event => {
    document.documentElement.dataset.savedLocale = (event as CustomEvent<string>).detail
  }))
  const save = button(page, '保存设置')
  await expect(save).toBeDisabled()
  for (const label of ['系统托盘', '系统通知', '剪贴板识别', '开机启动', '文件与协议关联']) {
    await expect(toggle(page, label)).toHaveAttribute('aria-checked', 'false')
  }
  await button(page, '选择目录').click()
  await expect(page.getByLabel('默认下载目录')).toHaveValue('D:\\资料')
  const concurrency = page.getByLabel('最大并发任务数')
  const limits = await openOptions(concurrency)
  await expect(limits).toHaveCount(16)
  await limits.last().click()
  await choose(page.getByLabel('界面语言'), 'English (US)')
  await button(page, 'BT 设置').click()
  await page.getByLabel('上传限速').fill('-1')
  await expect(save).toBeDisabled()
  await page.getByLabel('上传限速').fill('1.5')
  await page.getByLabel('做种分享率').fill('10001')
  await expect(save).toBeDisabled()
  await page.getByLabel('做种分享率').fill('2.5')
  await toggle(page, '开机启动').click()
  await save.click()
  await expect(dialog(page)).toContainText('开机启动')
  await button(page, '取消').click()
  expect(calls('SaveSettings')).toEqual([])
  await expect(page.locator('html')).not.toHaveAttribute('data-saved-locale', 'en-US')
  await save.click()
  await button(page, '同意并保存').click()
  await expect(page.locator('html')).toHaveAttribute('data-saved-locale', 'en-US')
  expect(calls('SaveSettings')).toEqual([[{
    directory: 'D:\\资料', concurrency: 16, autoStart: true, tray: false, notifications: false, clipboard: false,
    associations: false, autoCategory: false, locale: 'en-US', uploadLimit: 1572864, seedRatio: 2.5,
  }]])
})

test('设置：保存失败保留草稿；本地更新不可用提示、安装确认仅传已检查版本', async ({ page }) => {
  let available = false
  const calls = await openCenter(page, '设置', {
    SaveSettings: () => { throw new Error('目录不可用') },
    CheckUpdate: () => {
      if (!available) throw new Error('未配置可信的更新服务')
      return { version: '2.0.1', notes: '修复下载问题' }
    },
  })
  await page.getByLabel('默认下载目录').fill('D:\\files')
  await button(page, '保存设置').click()
  await expect(page.getByRole('alert')).toContainText('目录不可用')
  await expect(page.getByLabel('默认下载目录')).toHaveValue('D:\\files')
  await button(page, '放弃更改').click()
  await button(page, '高级与关于').click()
  await expect(page.getByText(`当前版本 ${version}`)).toBeInViewport()
  await button(page, '检查更新').click()
  await expect(page.getByRole('alert')).toContainText('未配置可信的更新服务')
  available = true
  await button(page, '检查更新').click()
  await button(page, '安装更新').click()
  await expect(dialog(page)).toContainText('修复下载问题')
  await button(page, '取消').click()
  expect(calls('InstallUpdate')).toEqual([])
  await button(page, '安装更新').click()
  await button(page, '确认安装').click()
  await expect(page.getByRole('status')).toContainText('更新已提交')
  expect(calls('InstallUpdate')).toEqual([['2.0.1']])
})

test('插件中心：区分内置、显示授权域名与权限，更新后按服务快照启停及卸载', async ({ page }) => {
  const builtin: Plugin = {
    id: 'builtin', name: '内置解析器', version: '1.0.0', type: 'resolver', description: '解析资源', builtin: true, enabled: true,
    permissions: { network: [], storage: false, refresh: false, task: false, ui: false, settings: false },
  }
  let plugins = [builtin]
  const calls = await openCenter(page, '插件中心', {
    Plugins: () => plugins,
    InstallPlugin: () => {
      plugins.push({ ...builtin, id: 'extra', name: '资源插件', builtin: false, enabled: false,
        permissions: { ...builtin.permissions, network: ['cdn.example.org'], refresh: true, task: true } })
    },
    EnablePlugin: (id, enabled) => { plugins = plugins.map(p => p.id === id ? { ...p, enabled: !!enabled } : p) },
    UninstallPlugin: id => { plugins = plugins.filter(p => p.id !== id) },
  })
  await expect(toggle(page, '启用 内置解析器')).toHaveAttribute('aria-checked', 'true')
  await expect(button(page, '卸载 内置解析器')).toHaveCount(0)
  await button(page, '安装或更新插件').click()
  const enable = toggle(page, '启用 资源插件')
  await enable.click()
  await expect(dialog(page)).toContainText('cdn.example.org')
  await expect(dialog(page)).toContainText('刷新下载地址、提交任务')
  await button(page, '取消').click()
  expect(calls('EnablePlugin')).toHaveLength(0)
  await enable.click()
  await button(page, '允许并启用').click()
  await expect(enable).toHaveAttribute('aria-checked', 'true')
  await enable.click()
  await expect(enable).toHaveAttribute('aria-checked', 'false')
  expect(calls('EnablePlugin')).toEqual([['extra', true], ['extra', false]])
  await button(page, '卸载 资源插件').click()
  expect(calls('UninstallPlugin')).toHaveLength(0)
  await button(page, '确认卸载').click()
  await expect(enable).toHaveCount(0)
  expect(calls('UninstallPlugin')).toEqual([['extra']])
})

test('订阅管理：拒绝非法链接，添加、检查及确认取消订阅', async ({ page }) => {
  let feeds: Subscription[] = []
  const calls = await openCenter(page, '订阅管理', {
    Subscriptions: () => feeds,
    Subscribe: url => { feeds.push({ id: 'one', title: '示例订阅', url: String(url), lastCheck: 0, error: '' }) },
    Poll: () => { feeds[0]!.lastCheck = 1710000000000; feeds[0]!.error = '订阅内容不可用' },
    Unsubscribe: id => { feeds = feeds.filter(feed => feed.id !== id) },
  })
  await expect(page.getByText('还没有订阅')).toBeVisible()
  const input = page.getByLabel('订阅地址', { exact: true })
  await input.fill('file:///private')
  await button(page, '添加订阅').click()
  await expect(page.getByRole('alert')).toContainText('HTTP')
  expect(calls('Subscribe')).toEqual([])
  await input.fill('https://example.org/feed.xml')
  await button(page, '添加订阅').click()
  await expect(page.getByText('等待首次检查')).toBeVisible()
  await button(page, '立即检查').click()
  await expect(page.getByText('订阅内容不可用')).toBeVisible()
  expect(calls('Poll')).toEqual([['one']])
  await button(page, '取消订阅 示例订阅').click()
  expect(calls('Unsubscribe')).toEqual([])
  await button(page, '确认取消订阅').click()
  await expect(page.getByText('还没有订阅')).toBeVisible()
  expect(calls('Unsubscribe')).toEqual([['one']])
})

test('WebDAV：浏览、同源复制、移动、新建及删除逐次确认，无旧字段泄漏', async ({ page }) => {
  await page.setViewportSize({ width: 900, height: 600 })
  const root = 'https://example.org/dav/'
  const file = `${root}a.zip`
  const calls = await openCenter(page, '云服务', {
    Cloud: value => (value as CloudRequest).action === 'list' ? [{ url: file, directory: false, size: 1024, name: 'a.zip' }] : [],
  })
  const url = page.getByLabel('云端地址', { exact: true })
  const action = page.getByRole('combobox', { name: '操作类型' })
  await url.fill(root)
  await page.getByLabel('用户名（可选）').fill('demo')
  await button(page, '浏览目录').click()
  await expect(page.getByText('1 KB', { exact: true })).toBeVisible()
  await button(page, '复制 a.zip').click()
  await page.getByLabel('目标地址').fill('https://example.com/dav/b.zip')
  await button(page, '复制').click()
  await expect(page.getByRole('alert')).toContainText('同一 WebDAV 服务器')
  const request = { protocol: 'webdav', action: 'list', url: root, username: 'demo', path: '', destination: '', confirm: false }
  expect(calls('Cloud')).toEqual([[request]])
  await button(page, '返回目录').click()
  await button(page, '下载 a.zip').click()
  await expect(page.getByLabel('本地文件路径')).toHaveValue('a.zip')
  await button(page, '下载').click()
  await expect(page.getByRole('status')).toContainText('下载完成')
  expect(calls('Cloud').at(-1)).toEqual([{ ...request, action: 'download', url: file, path: 'a.zip' }])
  for (const [key, name] of [['copy', '复制'], ['move', '移动'], ['mkdir', '新建目录'], ['delete', '删除']] as const) {
    const before = calls('Cloud').length
    const target = key === 'mkdir' ? `${root}new/` : file
    const destination = key === 'copy' || key === 'move' ? `${root}b.zip` : ''
    await choose(action, name)
    await url.fill(target)
    if (destination) await page.getByLabel('目标地址').fill(destination)
    await button(page, name).click()
    await expect(dialog(page)).toContainText(target)
    await button(page, '取消').click()
    expect(calls('Cloud')).toHaveLength(before)
    await button(page, name).click()
    await button(page, `确认${name}`).click()
    await expect(page.getByRole('status')).toContainText(`${name}完成`)
    expect(calls('Cloud').at(-1)).toEqual([{ ...request, action: key, url: target, destination, confirm: true }])
  }
})

test('S3：仅允许预签名下载和上传，拒绝越界路径，确认框不显示临时签名', async ({ page }) => {
  const calls = await openCenter(page, '云服务', { Cloud: () => [] })
  await page.getByLabel('用户名（可选）').fill('demo')
  await button(page, 'S3').click()
  const url = page.getByLabel('S3 预签名地址')
  const action = page.getByRole('combobox', { name: '操作类型' })
  const path = page.getByLabel('本地文件路径')
  await expect(await openOptions(action)).toHaveText(['下载', '上传'])
  await page.keyboard.press('Escape')
  await expect(page.getByLabel('用户名（可选）')).toHaveCount(0)
  const file = 'https://example.org/bucket/key.zip'
  const signed = `${file}?X-Amz-Signature=test-only`
  await url.fill(file)
  await path.fill('../key.zip')
  await button(page, '下载').click()
  await expect(page.getByRole('alert')).toContainText('预签名')
  await url.fill(signed)
  await button(page, '下载').click()
  await expect(page.getByRole('alert')).toContainText('相对文件路径')
  expect(calls('Cloud')).toEqual([])
  await path.fill('docs/key.zip')
  await button(page, '下载').click()
  await expect(page.getByRole('status')).toContainText('下载完成')
  await expect(url).toHaveValue('')
  await choose(action, '上传')
  await url.fill(signed)
  await path.fill('docs/key.zip')
  await button(page, '上传').click()
  await expect(dialog(page)).toContainText(file)
  await expect(dialog(page)).not.toContainText('test-only')
  expect(calls('Cloud')).toHaveLength(1)
  await button(page, '确认上传').click()
  await expect(page.getByRole('status')).toContainText('上传完成')
  const expected = { protocol: 's3', url: signed, path: 'docs/key.zip', destination: '', username: '' }
  expect(calls('Cloud')).toEqual([[
    { ...expected, action: 'download', confirm: false },
  ], [
    { ...expected, action: 'upload', confirm: true },
  ]])
  expect(calls('Create')).toEqual([])
})
