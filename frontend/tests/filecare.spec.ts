import { expect, test, type Page } from '@playwright/test'
import { choose, openApp } from './fixture'

type Item = {
  taskId: string
  revision: number
  name: string
  directory: string
  size: number
  sha256: string
  sha512: string
  canModify: boolean
  suggestedName?: string
}
type Report = { totalBytes: number; skipped: number; duplicates: string[][]; items: Item[] }
type Mock = (method: string, ...args: unknown[]) => unknown | Promise<unknown>

const digestA = 'a'.repeat(64)
const digestB = 'b'.repeat(128)
const sampleReport: Report = {
  totalBytes: 12,
  skipped: 2,
  duplicates: [['task-a', 'task-b']],
  items: [
    { taskId: 'task-a', revision: 7, name: 'archive-copy.zip', directory: 'C:/Downloads/A', size: 6, sha256: digestA, sha512: digestB, canModify: true },
    { taskId: 'task-b', revision: 3, name: 'archive.zip', directory: 'C:/Downloads/B', size: 6, sha256: digestA, sha512: digestB, canModify: true, suggestedName: '压缩包 - archive.zip' },
  ],
}

async function openFileCare(page: Page, mock: Mock) {
  const { calls } = await openApp(page)
  await page.exposeFunction('mockFileCare', async (method: string, ...args: unknown[]) => {
    calls.push([method, ...args])
    return mock(method, ...args)
  })
  await page.evaluate(() => {
    const bridge = window as typeof window & {
      invoke: (method: string, ...args: unknown[]) => Promise<unknown>
      mockFileCare: (method: string, ...args: unknown[]) => Promise<unknown>
    }
    const original = bridge.invoke
    bridge.invoke = (method, ...args) => ['ScanFileCare', 'CancelFileCareScan', 'PreviewFileCare', 'RemoveFileCareDuplicate', 'OrganizeFileCare', 'Details'].includes(method)
      ? bridge.mockFileCare(method, ...args)
      : original(method, ...args)
  })
  await page.getByRole('button', { name: '工具箱' }).click()
  await page.getByRole('button', { name: '文件维护' }).click()
  return calls
}

async function scanOnce(page: Page) {
  await page.getByRole('button', { name: '开始扫描' }).click()
  await expect(page.getByRole('region', { name: '完整性校验' }).getByText('archive-copy.zip', { exact: true })).toBeVisible()
}

test('扫描由用户启动，显示哈希、占用分类和按需历史', async ({ page }) => {
  const calls = await openFileCare(page, async method => {
    if (method === 'ScanFileCare') return sampleReport
    if (method === 'Details') return { events: [{ at: 1700000000000, message: '已完成' }] }
    throw new Error(`Unexpected call ${method}`)
  })

  expect(calls.some(([method]) => method === 'ScanFileCare')).toBe(false)
  await scanOnce(page)
  await expect(page.locator('.filecare-stats article').first()).toContainText('12 B')
  await expect(page.getByRole('region', { name: '完整性校验' }).getByText('SHA-512 ' + digestB)).toHaveCount(2)
  await expect(page.getByText('跳过项目')).toBeVisible()
  await expect(page.getByRole('region', { name: '完整性校验' }).getByText('archive.zip', { exact: true })).toBeVisible()
  expect(calls.filter(([method]) => method === 'Details')).toHaveLength(0)

  await choose(page.getByRole('combobox', { name: '选择任务查看历史事件' }), 'archive-copy.zip')
  await expect(page.locator('.filecare-event')).toContainText('已完成')
  expect(calls.filter(([method]) => method === 'Details')).toEqual([['Details', 'task-a']])
})

test('扫描可取消，取消后不展示伪造报告', async ({ page }) => {
  let rejectScan: (() => void) | undefined
  const calls = await openFileCare(page, method => {
    if (method === 'ScanFileCare') return new Promise<Report>((_resolve, reject) => { rejectScan = () => reject(new Error('cancelled')) })
    if (method === 'CancelFileCareScan') { rejectScan?.(); return true }
    throw new Error(`Unexpected call ${method}`)
  })

  await page.getByRole('button', { name: '开始扫描' }).click()
  await page.getByRole('button', { name: '取消扫描' }).click()
  await expect(page.getByRole('status').filter({ hasText: '扫描已取消' })).toBeVisible()
  await expect(page.getByText('archive-copy.zip', { exact: true })).toHaveCount(0)
  expect(calls.filter(([method]) => method === 'CancelFileCareScan')).toHaveLength(1)
})

test('清理副本先显示双方身份并可拒绝，二次确认后才提交', async ({ page }) => {
  const calls = await openFileCare(page, async method => {
    if (method === 'ScanFileCare') return sampleReport
    if (method === 'RemoveFileCareDuplicate') return
    throw new Error(`Unexpected call ${method}`)
  })
  await scanOnce(page)
  await page.getByRole('radio').nth(1).check()
  const cleanup = page.getByRole('button', { name: '清理此副本', exact: true })
  await cleanup.click()
  const dialog = page.getByRole('dialog', { name: '确认清理重复副本' })
  await expect(dialog).toContainText('archive-copy.zip')
  await expect(dialog).toContainText('archive.zip')
  await expect(dialog).toContainText('C:/Downloads/A')
  await expect(dialog).toContainText(digestA)
  await dialog.getByRole('button', { name: '取消', exact: true }).click()
  expect(calls.some(([method]) => method === 'RemoveFileCareDuplicate')).toBe(false)

  await cleanup.click()
  await page.getByRole('dialog', { name: '确认清理重复副本' }).getByRole('button', { name: '删除副本与任务记录' }).click()
  await expect(page.getByText('副本及其任务记录已移除。请重新扫描以更新报告。')).toBeVisible()
  expect(calls).toContainEqual(['RemoveFileCareDuplicate', 'task-a', 7, 'task-b', 3, digestA])
  await expect(page.getByRole('button', { name: '清理此副本', exact: true })).toHaveCount(0)
})

test('不可修改的文件不能清理；整理先预览，取消不提交，确认后才执行', async ({ page }) => {
  const readonlyReport = { ...sampleReport, items: sampleReport.items.map(item => ({ ...item, canModify: false })) }
  let scanCount = 0
  const calls = await openFileCare(page, async method => {
    if (method === 'ScanFileCare') return ++scanCount === 1 ? readonlyReport : sampleReport
    if (method === 'OrganizeFileCare') return
    throw new Error(`Unexpected call ${method}`)
  })
  await page.getByRole('button', { name: '开始扫描' }).click()
  await expect(page.getByRole('region', { name: '完整性校验' }).getByText('archive-copy.zip', { exact: true })).toBeVisible()
  await expect(page.getByRole('button', { name: '预览整理', exact: true })).toHaveCount(0)
  await page.getByRole('radio').nth(1).check()
  await expect(page.getByRole('button', { name: '清理此副本', exact: true })).toBeDisabled()

  await page.getByRole('button', { name: '重新扫描' }).click()
  await expect(page.getByRole('button', { name: '预览整理', exact: true })).toBeVisible()
  const organize = page.getByRole('button', { name: '预览整理', exact: true }).last()
  await organize.click()
  const dialog = page.getByRole('dialog', { name: '确认整理文件' })
  await expect(dialog).toContainText('archive.zip')
  await expect(dialog).toContainText('压缩包 - archive.zip')
  await dialog.getByRole('button', { name: '取消', exact: true }).click()
  expect(calls.some(([method]) => method === 'OrganizeFileCare')).toBe(false)

  await organize.click()
  await page.getByRole('dialog', { name: '确认整理文件' }).getByRole('button', { name: '确认重命名' }).click()
  await expect(page.getByText('整理完成。请重新扫描以更新报告。')).toBeVisible()
  expect(calls).toContainEqual(['OrganizeFileCare', 'task-b', 3, digestA, '压缩包 - archive.zip'])
  await expect(page.getByRole('button', { name: '预览整理', exact: true })).toHaveCount(0)
})

test('文件预览按任务和版本读取，文本不执行，迟到响应不覆盖新报告', async ({ page }) => {
  let finish!: (value: unknown) => void
  let reads = 0
  const calls = await openFileCare(page, method => {
    if (method === 'ScanFileCare') return sampleReport
    if (method === 'PreviewFileCare') {
      if (++reads === 1) return { kind: 'text', content: '<b>plain text</b>' }
      return new Promise(resolve => { finish = resolve })
    }
    throw new Error(method)
  })
  await scanOnce(page)
  const button = page.getByRole('button', { name: '预览', exact: true }).first()
  await button.click()
  const dialog = page.getByRole('dialog', { name: '本地预览' })
  await expect(dialog.locator('pre')).toHaveText('<b>plain text</b>')
  expect(calls).toContainEqual(['PreviewFileCare', 'task-a', 7])
  await page.keyboard.press('Escape')
  await expect(dialog).toHaveCount(0)
  await button.click()
  await expect.poll(() => reads).toBe(2)
  await page.getByRole('button', { name: '重新扫描' }).click()
  finish({ kind: 'text', content: 'old preview' })
  await expect(page.getByRole('button', { name: '重新扫描' })).toBeEnabled()
  await expect(dialog).toHaveCount(0)
})
