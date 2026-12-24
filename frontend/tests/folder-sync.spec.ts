import { expect, test, type Page } from '@playwright/test'
import { choose, openApp } from './fixture'

const button = (page: Page, name: string) => page.getByRole('button', { name, exact: true })

async function syncPage(page: Page) {
  const { calls } = await openApp(page)
  const source = 'D:\\Photos', target = '\\\\nas\\share\\Photos'
  const report = { files: 1, folders: 0, bytes: 2048, same: 1, conflicts: 1, skipped: 0,
    changes: [{ path: 'family/pic.jpg', kind: 'copy' }, { path: 'notes.txt', kind: 'conflict' }] }
  const rule = { id: 'rule1', source, target, recursive: true, minutes: 0, last: 0, next: 0, failed: false, result: report }
  let saved = false, due = false, offline = false
  await page.exposeFunction('syncInvoke', (name: string, ...args: unknown[]) => {
    calls.push([name, ...args])
    if (name === 'FolderSyncRules') return saved ? [rule] : []
    if (name === 'ChooseFolderSync') return args[0] ? { token: 'src', path: source } : { token: 'dst', path: target }
    if (name === 'PreviewFolderSync') return report
    if (name === 'SaveFolderSync') {
      saved = true
      rule.recursive = Boolean(args[2]); rule.minutes = Number(args[3]); rule.next = rule.minutes ? Date.now() + rule.minutes * 60000 : 0
    }
    if (name === 'TickFolderSync' && due && saved) {
      rule.last = Date.now(); rule.failed = true; due = false
      return true
    }
    if (name === 'RunFolderSync') {
      if (offline) throw new Error('无法访问同步文件夹')
      rule.last = Date.now(); rule.failed = false
      return report
    }
    if (name === 'ChangeFolderSync') {
      rule.minutes = Number(args[1]); rule.next = 0; saved = !args[2]
    }
  })
  await page.evaluate(() => {
    type Invoke = (method: string, ...args: unknown[]) => Promise<unknown>
    const runtime = window as typeof window & { invoke: Invoke; syncInvoke: Invoke }
    const invoke = runtime.invoke
    runtime.invoke = (name, ...args) => name.includes('FolderSync') ? runtime.syncInvoke(name, ...args) : invoke(name, ...args)
  })
  await button(page, '工具箱').click()
  await button(page, '监控与迁移').click()
  await expect(page.getByRole('heading', { name: '电脑与 NAS 文件夹同步' })).toBeVisible()
  return {
    calls: (method: string) => calls.filter(([name]) => name === method).map(([, ...args]) => args),
    async select() {
      await button(page, '选择源文件夹').click()
      await expect(button(page, '同步预览')).toBeDisabled()
      await button(page, '选择目标文件夹').click()
      await expect(button(page, '选择目标文件夹')).toContainText(target)
    },
    async tick() { due = true; await page.evaluate(() => window.dispatchEvent(new Event('focus'))) },
    disconnect() { offline = true },
  }
}

test('文件夹同步只使用选择令牌，预览不复制，保存后手动执行并确认移除规则', async ({ page }) => {
  await page.setViewportSize({ width: 900, height: 600 })
  const sync = await syncPage(page)
  await expect(button(page, '保存同步规则')).toBeDisabled()
  await sync.select()
  await button(page, '同步预览').click()
  await expect(page.getByText('待复制 1 个文件', { exact: true })).toBeVisible()
  await expect(page.getByText('notes.txt', { exact: true })).toBeVisible()
  expect(sync.calls('PreviewFolderSync')).toEqual([['', 'src', 'dst', true]])
  expect(sync.calls('SaveFolderSync')).toEqual([])
  await page.getByRole('switch', { name: '包含子文件夹' }).click()
  await expect(page.getByText('待复制 1 个文件', { exact: true })).toHaveCount(0)
  await button(page, '保存同步规则').click()
  await expect(page.getByText('仅顶层文件')).toBeVisible()
  expect(sync.calls('SaveFolderSync')).toEqual([['src', 'dst', false, 0]])
  expect(sync.calls('RunFolderSync')).toEqual([])
  await button(page, '立即同步').click()
  await expect(page.getByText('已复制 1 个文件', { exact: true })).toBeVisible()
  expect(sync.calls('RunFolderSync')).toEqual([['rule1']])
  await button(page, '移除同步规则').click()
  await page.getByRole('dialog').getByRole('button', { name: '取消' }).click()
  expect(sync.calls('ChangeFolderSync')).toEqual([])
  await button(page, '移除同步规则').click()
  await button(page, '确认移除规则').click()
  await expect(button(page, '立即同步')).toHaveCount(0)
  expect(sync.calls('ChangeFolderSync')).toEqual([['rule1', 0, true]])
})

test('定时同步在唤醒后刷新失败信息，允许停用计划并手动重试', async ({ page }) => {
  const sync = await syncPage(page)
  await sync.select()
  const frequency = page.getByRole('combobox', { name: '同步周期' })
  await choose(frequency, '每 15 分钟')
  await button(page, '保存同步规则').click()
  await expect(page.getByText(/下次同步：/)).toBeVisible()
  expect(sync.calls('SaveFolderSync')).toEqual([['src', 'dst', true, 15]])
  await sync.tick()
  await expect(page.getByText(/上次同步未完成/)).toBeVisible()
  await choose(frequency.last(), '仅手动')
  await expect(page.getByText(/下次同步：/)).toHaveCount(0)
  expect(sync.calls('ChangeFolderSync')).toEqual([['rule1', 0, false]])
  sync.disconnect()
  await button(page, '立即同步').click()
  await expect(page.getByText(/无法访问同步文件夹/)).toBeVisible()
})
