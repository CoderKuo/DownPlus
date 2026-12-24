import { expect, test } from '@playwright/test'
import { decodeShare, encodeShare } from '../src/features/sharing/codec'
import type { ShareBundle } from '../src/features/sharing/codec'
import { base, openApp } from './fixture'

const button = (page: import('@playwright/test').Page, name: string) => page.getByRole('button', { name, exact: true })

async function openSharing(page: import('@playwright/test').Page) {
  await button(page, '工具箱').click()
  await button(page, '分享中心').click()
}

test('只分享安全筛选后的资源，生成本地二维码海报且不触发下载', async ({ page }) => {
  const privateTask = { ...base, id: 't2', name: 'private.zip', url: 'https://example.org/file.zip?token=not-for-sharing' }
  const { calls } = await openApp(page, [base, privateTask])
  await openSharing(page)
  await expect(page.getByText(/0 \/ 1 已选择；1 项因链接含敏感或私有信息而排除/)).toBeVisible()
  await page.locator('.sharing-resource-list input[type="checkbox"]').first().check()
  await button(page, '生成离线口令').click()

  const codeField = page.getByRole('textbox', { name: '离线分享口令' })
  await expect(codeField).toHaveValue(/^DP1\.p\./)
  await expect(page.getByRole('img', { name: '离线分享口令二维码' })).toBeVisible()
  const bundle = await decodeShare(await codeField.inputValue())
  expect(bundle.items).toEqual([{ name: 'notes.pdf', url: 'https://example.org/notes.pdf' }])
  expect(await button(page, '保存分享海报').isEnabled()).toBe(true)

  const downloadPromise = page.waitForEvent('download')
  await button(page, '保存分享海报').click()
  expect((await downloadPromise).suggestedFilename()).toMatch(/\.png$/)
  expect(calls.filter(([method]) => ['Create', 'CreateBatch', 'Resume', 'OpenFile'].includes(method))).toEqual([])
})

test('解析只预览；用户选择资源、目录并二次确认后才添加暂停任务', async ({ page }) => {
  const bundle: ShareBundle = {
    version: 1, title: '接收合集', note: '手动确认', createdAt: 1_700_000_000_000,
    items: [{ name: 'archive.zip', url: 'https://files.example.net/archive.zip', sha256: 'a'.repeat(64) }],
  }
  const code = await encodeShare(bundle)
  const { calls } = await openApp(page, [base])
  await openSharing(page)
  await button(page, '接收口令').click()
  await page.getByRole('textbox', { name: '粘贴 D+ 离线分享口令' }).fill(code)
  await button(page, '解析并预览').click()
  await expect(page.getByRole('heading', { name: '接收合集' })).toBeVisible()
  const checkbox = page.locator('.sharing-preview input[type="checkbox"]')
  await expect(checkbox).not.toBeChecked()
  expect(calls.filter(([method]) => ['Create', 'CreateBatch', 'Resume', 'OpenFile'].includes(method))).toEqual([])

  await checkbox.check()
  await button(page, '选择下载目录').click()
  await expect(page.getByText('D:\\资料', { exact: true })).toBeVisible()
  await button(page, '添加为暂停任务（1）').click()
  const dialog = page.getByRole('dialog')
  await expect(dialog).toContainText('任务创建后保持暂停')
  expect(calls.filter(([method]) => method === 'CreateBatch')).toEqual([])
  await button(page, '添加 1 个暂停任务').click()
  await expect.poll(() => calls.filter(([method]) => method === 'CreateBatch').length).toBe(1)
  expect(calls.find(([method]) => method === 'CreateBatch')).toEqual(['CreateBatch', [{
    url: 'https://files.example.net/archive.zip', name: 'archive.zip', directory: 'D:\\资料',
    expectedSHA256: 'a'.repeat(64), expectedSHA512: '', policy: 'smart', startPaused: true,
  }]])
})

const capability = 'a'.repeat(21) + 'Q'
const origin = 'http://127.0.0.1:17890'
const admin = Array.from({ length: 32 }, (_, n) => n.toString(16).padStart(2, '0')).join('')

async function openOnline(page: import('@playwright/test').Page, hold = false) {
  const { calls } = await openApp(page, [base])
  let sent = ''
  let release!: () => void
  const gate = new Promise<void>(done => { release = done })
  await page.exposeFunction('shareBridge', async (name: string, ...args: unknown[]) => {
    calls.push([name, ...args])
    const expiresAt = Date.now() + 3600_000
    if (name === 'PublishShare') {
      sent = String(args[3])
      return { id: capability, maxReads: args[5], expiresAt }
    }
    if (name === 'FetchShare') {
      if (hold) await gate
      return { code: sent || 'DP1.p.test', expiresAt }
    }
    if (name === 'CancelShareOperation') release()
  })
  await page.evaluate(() => {
    type Invoke = (method: string, ...args: unknown[]) => Promise<unknown>
    const win = window as typeof window & { invoke: Invoke; shareBridge: Invoke }
    const original = win.invoke
    win.invoke = (method, ...args) => ['PublishShare', 'RevokeShare', 'FetchShare', 'CancelShareOperation'].includes(method)
      ? win.shareBridge(method, ...args) : original(method, ...args)
  })
  await openSharing(page)
  return (name: string) => calls.filter(([method]) => method === name).map(([, ...args]) => args)
}

test('自托管分享须确认发布与撤销，取回不用授权且只填入离线口令', async ({ page }) => {
  const calls = await openOnline(page)
  await button(page, '全选可分享项').click()
  await button(page, '生成离线口令').click()
  const code = await page.getByLabel('离线分享口令', { exact: true }).inputValue()
  await button(page, '转为短口令').click()
  const server = page.getByLabel('分享服务地址')
  await expect(server).toHaveValue('')
  await expect(button(page, '发布短口令')).toBeDisabled()
  await server.fill(origin)
  const token = page.getByLabel(/管理令牌（/)
  await token.fill(admin)
  await button(page, '发布短口令').click()
  await expect(page.getByRole('dialog')).toContainText(origin)
  expect(calls('PublishShare')).toHaveLength(0)
  await button(page, '确认发布').click()
  await expect(page.getByLabel('在线短口令', { exact: true })).toHaveValue(`DPS1.${capability}`)
  expect(calls('PublishShare')[0]?.slice(1)).toEqual([origin, admin, code, 3600, 1])
  await button(page, '撤销短口令').click()
  expect(calls('RevokeShare')).toEqual([])
  await button(page, '确认撤销').click()
  await expect(page.getByText(/短口令已撤销/)).toBeVisible()
  expect(calls('RevokeShare')[0]?.slice(1)).toEqual([origin, admin, capability])
  await button(page, '发布短口令').click()
  await button(page, '确认发布').click()
  await button(page, '取回口令').click()
  await expect(page.getByLabel('粘贴 D+ 离线分享口令')).toHaveValue(code)
  expect(calls('FetchShare')[0]?.slice(1)).toEqual([origin, capability])
  await expect(page.locator('.sharing-preview')).toHaveCount(0)
  await button(page, '解析并预览').click()
  await expect(page.locator('.sharing-preview')).toContainText('notes.pdf')
  expect(calls('CreateBatch')).toHaveLength(0)
  expect(calls('Resume')).toHaveLength(0)
  const saved = await page.evaluate(() => JSON.stringify([localStorage, sessionStorage]))
  expect(saved).not.toContain(admin)
  expect(saved).not.toContain(capability)
  await button(page, '在线短口令').click()
  await expect(server).toHaveValue('')
  await expect(token).toHaveValue('')
})

test('更改服务清空管理令牌，取消后忽略迟到的取回结果', async ({ page }) => {
  const calls = await openOnline(page, true)
  await button(page, '在线短口令').click()
  const server = page.getByLabel('分享服务地址')
  await server.fill('https://example.org')
  const token = page.getByLabel(/管理令牌（/)
  await token.fill(admin)
  await server.fill(origin)
  await expect(token).toHaveValue('')
  await page.getByLabel('在线短口令', { exact: true }).fill(`DPS1.${capability}`)
  expect(calls('FetchShare')).toHaveLength(0)
  await button(page, '取回口令').click()
  await button(page, '取消请求').click()
  await expect.poll(() => calls('CancelShareOperation')).toEqual([[calls('FetchShare')[0]?.[0]]])
  await expect(page.getByText(/已取消等待/)).toBeVisible()
  await button(page, '接收口令').click()
  await expect(page.getByLabel('粘贴 D+ 离线分享口令')).toHaveValue('')
  expect(calls('HandoffStart')).toHaveLength(0)
})

test('分享中心只提供口令和历史，手机快传和电脑互传保留独立入口', async ({ page }) => {
  const { calls } = await openApp(page, [base])
  await openSharing(page)
  const tabs = page.getByRole('navigation', { name: '分享操作' }).getByRole('button')
  await expect(tabs).toHaveText(['创建分享口令', '接收口令', '在线短口令', '历史记录'])
  await button(page, '历史记录').click()
  await expect(button(page, '历史记录')).toHaveAttribute('aria-current', 'page')
  await expect(button(page, '手机快传')).toBeVisible()
  await expect(button(page, '电脑互传')).toBeVisible()
  expect(calls.filter(([op]) => op.startsWith('Handoff') || op === 'LANExchangeStart')).toEqual([])
})
