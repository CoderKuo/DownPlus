import { expect, test, type Page } from '@playwright/test'
import type { WatchStatus } from '../src/features/porting/bridge'
import { base, openApp } from './fixture'

const button = (page: Page, name: string) => page.getByRole('button', { name, exact: true })

async function portingPage(page: Page) {
  const { calls } = await openApp(page, [
    base, { ...base, id: 't2', name: 'manual.zip' },
    { ...base, id: 't3', name: 'private.bin', url: 'http://127.0.0.1/file?signature=private' },
    { ...base, id: 't4', name: 'running.bin', status: 'downloading' },
    { ...base, id: 't5', name: 'playlist.ts', url: 'http://127.0.0.1/file.m3u8' },
    { ...base, id: 't6', name: 'grant.txt', url: 'http://127.0.0.1/passkey/private/grant.txt' },
  ])
  const state: WatchStatus = { directory: '', enabled: false, waiting: 0, invalid: 0, pending: [], warning: '' }
  let imports = 0
  await page.exposeFunction('portingCall', (name: string, ...args: unknown[]) => {
    calls.push([name, ...args])
    if (name === 'WatchFolderStatus') return state
    if (name === 'ChooseWatchFolder') {
      state.directory = 'D:\\Inbox'
      state.enabled = true
      state.pending = [
        { id: 'review1', kind: 'txt', name: 'links.txt', count: 2, origin: '127.0.0.1' },
        { id: 'review2', kind: 'torrent', name: 'debian.torrent', count: 1, origin: 'abcdef0123456789' },
      ]
    }
    if (name === 'EnableWatchFolder') state.enabled = !!args[0]
    if (name === 'ReviewWatched') {
      state.pending = state.pending.filter(p => p.id !== args[0])
      return args[1] ? 2 : 0
    }
    if (name === 'ExportMigration') return { name: base.name, bytes: 5242880, blocks: 2, skipped: 0 }
    if (name === 'ImportMigration') {
      if (imports++ > 0) throw new Error('目标文件名已被占用')
      return { name: 'copy.iso', bytes: 4194304, blocks: 1, skipped: 1 }
    }
  })
  await page.evaluate(() => {
    type Invoke = (method: string, ...args: unknown[]) => Promise<unknown>
    const runtime = window as typeof window & { invoke: Invoke; portingCall: Invoke }
    const invoke = runtime.invoke
    const methods = ['WatchFolderStatus', 'ChooseWatchFolder', 'EnableWatchFolder', 'ReviewWatched', 'ExportMigration', 'ImportMigration']
    runtime.invoke = (name, ...args) => methods.includes(name) ? runtime.portingCall(name, ...args) : invoke(name, ...args)
  })
  await button(page, '工具箱').click()
  await button(page, '监控与迁移').click()
  await expect(page.getByRole('heading', { name: '文件夹监控' })).toBeVisible()
  return (method: string) => calls.filter(([name]) => name === method).map(([, ...args]) => args)
}

test('监控：只在选择目录后开启；可筛选、取消、确认或忽略，不向服务传文件路径', async ({ page }) => {
  await page.setViewportSize({ width: 900, height: 600 })
  const calls = await portingPage(page)
  const toggle = page.getByRole('switch', { name: '文件夹监控' })
  await expect(toggle).toBeDisabled()
  await button(page, '选择文件夹并启用').click()
  await expect(toggle).toHaveAttribute('aria-checked', 'true')
  await expect(page.getByText('D:\\Inbox')).toBeVisible()
  const filter = page.getByRole('searchbox', { name: '筛选待确认文件' })
  await filter.fill('TXT')
  await expect(button(page, '导入 debian.torrent')).toHaveCount(0)
  await button(page, '导入 links.txt').click()
  await page.getByRole('dialog').getByRole('button', { name: '取消' }).click()
  expect(calls('ReviewWatched')).toEqual([])
  await button(page, '导入 links.txt').click()
  await button(page, '确认导入').click()
  await expect(page.getByText('已添加 2 个暂停任务，重复链接已跳过。')).toBeVisible()
  await filter.clear()
  await button(page, '忽略 debian.torrent').click()
  await button(page, '确认忽略').click()
  await expect(page.getByText('没有待确认的文件。')).toBeVisible()
  expect(calls('ReviewWatched')).toEqual([['review1', true], ['review2', false]])
  await toggle.click()
  await expect(toggle).toHaveAttribute('aria-checked', 'false')
  expect(calls('EnableWatchFolder')).toEqual([[false]])
  expect(calls('ChooseWatchFolder')).toEqual([[]])
})

test('迁移：筛选暂停的公开任务，显示坏块及重名反馈，不自动继续', async ({ page }) => {
  const calls = await portingPage(page)
  await expect(page.getByRole('button', { name: /导出 .* 的续传包/ })).toHaveCount(2)
  const filter = page.getByRole('searchbox', { name: '筛选可导出任务' })
  await filter.fill('notes')
  await expect(button(page, '导出 manual.zip 的续传包')).toHaveCount(0)
  await button(page, '导出 notes.pdf 的续传包').click()
  await expect(page.getByText('已导出：notes.pdf')).toBeVisible()
  expect(calls('ExportMigration')).toEqual([['t1']])
  await button(page, '导入续传包').click()
  await expect(page.getByText('已导入并暂停：copy.iso')).toBeVisible()
  await expect(page.getByText('跳过 1 个损坏分块，继续时将重新下载。')).toBeVisible()
  expect(calls('Resume')).toEqual([])
  await button(page, '导入续传包').click()
  await expect(page.getByRole('alert')).toContainText('目标文件名已被占用')
  expect(calls('ImportMigration')).toEqual([[], []])
})
