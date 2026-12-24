import { expect, test, type Page } from '@playwright/test'
import { base, openApp } from './fixture'

async function interceptChecks(page: Page, mock: (...args: unknown[]) => Promise<unknown>) {
  await page.exposeFunction('linkCheckMock', mock)
  await page.evaluate(() => {
    const win = window as unknown as { invoke: (method: string, ...args: unknown[]) => Promise<unknown>; linkCheckMock: (...args: unknown[]) => Promise<unknown>; linkCalls: string[] }
    const invoke = win.invoke
    win.linkCalls = []
    win.invoke = (method, ...args) => {
      win.linkCalls.push(method)
      if (method === 'CheckLinks' || method === 'CheckTaskMirrors') return win.linkCheckMock(...args)
      return invoke(method, ...args)
    }
  })
}

test('仅用户点击后检查批量输入；未知状态和长度可见但不创建任务', async ({ page }) => {
  const { calls } = await openApp(page)
  const urls = ['https://files.example/a.bin', 'https://files.example/b.bin']
  await page.getByRole('button', { name: '添加下载链接' }).click()
  await page.getByLabel('下载地址', { exact: true }).fill(urls.join('\n'))
  expect(calls.some(([name]) => name === 'CheckLinks')).toBe(false)
  await interceptChecks(page, async () => [
    { status: 'available', size: 1024 }, { status: 'unknown' },
  ])
  await page.getByRole('button', { name: '批量体检' }).click()
  await expect(page.getByText(/可访问 · /)).toBeVisible()
  await expect(page.getByText('无法判断')).toBeVisible()
  expect(calls.some(([name]) => name === 'Create' || name === 'CreateBatch')).toBe(false)
  expect(await page.evaluate(() => (window as unknown as { linkCalls: string[] }).linkCalls)).toContain('CheckLinks')
})

test('任务镜像长度不匹配时不提供替代源采纳', async ({ page }) => {
  const mirror = 'https://mirror.example/file.bin'
  const task = { ...base, mirrors: [mirror] }
  await openApp(page, [task])
  await interceptChecks(page, async () => ({ revision: task.revision, results: [{ status: 'available', size: task.total + 1 }] }))
  await page.getByRole('listitem').filter({ hasText: task.name }).click({ button: 'right' })
  await page.getByRole('menuitem', { name: '更新地址续传' }).click()
  await page.getByText('替代源建议', { exact: true }).click()
  await page.getByRole('button', { name: '检查已配置镜像' }).click()
  await expect(page.getByText('未知长度或长度不匹配的来源不会推荐。')).toBeVisible()
  await expect(page.getByRole('button', { name: '填入更新地址' })).toHaveCount(0)
})

test('取消会取消请求，迟到结果不会覆盖已取消状态', async ({ page }) => {
  await openApp(page)
  let finish!: (value: unknown) => void
  const delayed = new Promise<unknown>(resolve => { finish = resolve })
  await interceptChecks(page, async () => delayed)
  await page.getByRole('button', { name: '添加下载链接' }).click()
  await page.getByLabel('下载地址', { exact: true }).fill(base.url)
  await page.getByRole('button', { name: '批量体检' }).click()
  await page.getByRole('button', { name: '取消检查' }).click()
  finish([{ status: 'available', size: base.total }])
  await expect(page.getByText('正在并发检查响应头…')).toHaveCount(0)
  expect(await page.evaluate(() => (window as unknown as { linkCalls: string[] }).linkCalls)).toContain('CancelLinkCheck')
  await expect(page.getByText(/可访问/)).toHaveCount(0)
})

test('仅同长度镜像可填入，确认前不更新地址也不启动下载', async ({ page }) => {
  const mirror = 'https://mirror.example/file.bin'
  const { calls } = await openApp(page, [{ ...base, mirrors: [mirror] }])
  await interceptChecks(page, async () => ({ revision: base.revision, results: [{ status: 'available', size: base.total }] }))
  await page.getByRole('listitem').filter({ hasText: base.name }).click({ button: 'right' })
  await page.getByRole('menuitem', { name: '更新地址续传' }).click()
  await page.getByText('替代源建议', { exact: true }).click()
  await page.getByRole('button', { name: '检查已配置镜像' }).click()
  await page.getByRole('button', { name: '填入更新地址' }).click()
  await expect(page.getByLabel('新下载地址')).toHaveValue(mirror)
  expect(calls).toContainEqual(['ValidateTaskMirror', base.id, mirror, base.revision])
  expect(calls.some(([name]) => name === 'UpdateURL' || name === 'Resume')).toBe(false)
})
