import { expect, test, type Page } from '@playwright/test'
import { choose, openApp } from './fixture'

const items = [
  { id: 'first', revision: 7, name: 'first.pdf', path: 'C:\\Old\\first.pdf', state: 'ready', size: 128 },
  { id: 'second', revision: 3, name: 'second.pdf', path: 'C:\\Old\\second.pdf', state: 'ready', size: 128 },
  { id: 'lost', revision: 9, name: 'lost.pdf', path: 'C:\\Old\\lost.pdf', state: 'missing', size: 128 },
]

async function library(page: Page, mock: (method: string) => unknown) {
  const { calls } = await openApp(page)
  await page.exposeFunction('libraryCall', (method: string, ...args: unknown[]) => {
    calls.push([method, ...args])
    if (method === 'ListLibraryFiles') return items
    return mock(method)
  })
  await page.evaluate(() => {
    type Invoke = (method: string, ...args: unknown[]) => Promise<unknown>
    const bridge = window as typeof window & { invoke: Invoke; libraryCall: Invoke }
    const original = bridge.invoke
    bridge.invoke = (method, ...args) => ['ListLibraryFiles', 'MoveCompletedFiles', 'FindMissingFiles', 'RecoverCompletedFiles', 'VerifyCompletedFiles', 'CancelFileCareScan'].includes(method)
      ? bridge.libraryCall(method, ...args) : original(method, ...args)
  })
  await page.getByRole('button', { name: '工具箱' }).click()
  await page.getByRole('button', { name: '文件维护' }).click()
  const panel = page.getByRole('region', { name: '批量文件操作' })
  await expect(panel).toBeVisible()
  expect(calls.some(([method]) => method === 'ListLibraryFiles')).toBe(false)
  return { calls, panel, button: (name: string) => panel.getByRole('button', { name, exact: true }) }
}

test('批量移动显示完整路径，取消不提交，确认后保留各项结果', async ({ page }) => {
  const { calls, button, panel } = await library(page, method => {
    if (method === 'MoveCompletedFiles') return [{ id: 'first', code: 'moved' }, { id: 'second', code: 'occupied' }]
    throw new Error(method)
  })
  await button('批量移动').click()
  await expect(panel.getByRole('checkbox')).toHaveCount(2)
  await button('全选当前列表').click()
  await expect(button('预览移动')).toBeDisabled()
  await button('选择目标目录').click()
  await button('预览移动').click()
  const dialog = page.getByRole('dialog', { name: '确认批量移动' })
  await expect(dialog).toContainText('C:\\Old\\first.pdf')
  await expect(dialog).toContainText('D:\\资料\\first.pdf')
  await dialog.getByRole('button', { name: '取消' }).click()
  expect(calls.some(([method]) => method === 'MoveCompletedFiles')).toBe(false)
  await button('预览移动').click()
  await dialog.getByRole('button', { name: '确认移动' }).click()
  await expect(panel.getByText('已移动并更新路径')).toBeVisible()
  await expect(panel.getByText('目标已占用，未覆盖')).toBeVisible()
  expect(calls).toContainEqual(['MoveCompletedFiles', [{ id: 'first', revision: 7 }, { id: 'second', revision: 3 }], 'D:\\资料'])
})

test('找回丢失文件只提交用户选定的相对路径和原任务版本', async ({ page }) => {
  const { calls, button, panel } = await library(page, method => {
    if (method === 'FindMissingFiles') return { checked: 3, skipped: 1, limited: false,
      items: [{ id: 'lost', code: 'found', matches: ['one.pdf', 'sub\\two.pdf'] }] }
    if (method === 'RecoverCompletedFiles') return [{ id: 'lost', code: 'recovered' }]
    throw new Error(method)
  })
  await button('找回丢失文件').click()
  await expect(panel.getByRole('checkbox')).toHaveCount(1)
  await panel.getByRole('checkbox', { name: 'lost.pdf' }).check()
  await button('选择查找目录').click()
  await button('开始查找').click()
  await expect(panel.getByText(/已核对 3 个候选文件/)).toBeVisible()
  await expect(button('预览关联')).toBeDisabled()
  await choose(panel.getByRole('combobox', { name: '选择匹配文件：lost.pdf' }), 'sub\\two.pdf')
  await button('预览关联').click()
  const dialog = page.getByRole('dialog', { name: '确认找回文件' })
  await expect(dialog).toContainText('D:\\资料\\sub\\two.pdf')
  expect(calls.some(([method]) => method === 'RecoverCompletedFiles')).toBe(false)
  await dialog.getByRole('button', { name: '确认关联' }).click()
  await expect(panel.getByText('已重新关联')).toBeVisible()
  expect(calls).toContainEqual(['FindMissingFiles', [{ id: 'lost', revision: 9 }], 'D:\\资料'])
  expect(calls).toContainEqual(['RecoverCompletedFiles', [{ id: 'lost', revision: 9, relative: 'sub\\two.pdf' }], 'D:\\资料'])
})

test('校验只检查所选任务，展示两个摘要、损坏和缺失结果', async ({ page }) => {
  const { calls, button, panel } = await library(page, method => {
    if (method === 'VerifyCompletedFiles') return [
      { id: 'first', code: 'mismatch', sha256: 'a'.repeat(64), sha512: 'b'.repeat(128) }, { id: 'lost', code: 'missing' },
    ]
    throw new Error(method)
  })
  await button('批量完整性校验').click()
  await panel.getByRole('checkbox', { name: 'first.pdf' }).check()
  await panel.getByRole('checkbox', { name: 'lost.pdf' }).check()
  await button('开始校验').click()
  await expect(panel.getByText('内容与下载记录不符')).toBeVisible()
  await expect(panel.getByText('文件缺失')).toBeVisible()
  await expect(panel.getByText('SHA-256 · ' + 'a'.repeat(64))).toBeVisible()
  await expect(panel.getByText('SHA-512 · ' + 'b'.repeat(128))).toBeVisible()
  expect(calls).toContainEqual(['VerifyCompletedFiles', [{ id: 'first', revision: 7 }, { id: 'lost', revision: 9 }]])
})

test('批量校验可取消，期间阻止重复提交及普通扫描', async ({ page }) => {
  let finish!: (value: unknown) => void
  const { button, panel } = await library(page, method => {
    if (method === 'VerifyCompletedFiles') return new Promise(resolve => { finish = resolve })
    if (method === 'CancelFileCareScan') { finish([{ id: 'first', code: 'cancelled' }]); return true }
    throw new Error(method)
  })
  await button('批量完整性校验').click()
  await panel.getByRole('checkbox', { name: 'first.pdf' }).check()
  await button('开始校验').click()
  await expect(page.getByRole('button', { name: '开始扫描' })).toBeDisabled()
  await expect(button('批量移动')).toBeDisabled()
  await button('取消操作').click()
  await expect(panel.getByText('已取消')).toBeVisible()
  await expect(page.getByRole('button', { name: '开始扫描' })).toBeEnabled()
})
