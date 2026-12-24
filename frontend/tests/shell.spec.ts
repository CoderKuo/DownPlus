import { expect, test } from '@playwright/test'
import { openApp } from './fixture'

test('外部链接只预填，不覆盖编辑中的表单，也不会自动下载', async ({ page }) => {
  const { calls } = await openApp(page)
  const offer = (url: string) => page.evaluate(detail => window.dispatchEvent(new CustomEvent('desktop:input', { detail })), url)
  await offer('https://example.org/a.zip')
  const input = page.getByLabel('下载地址', { exact: true })
  await expect(input).toHaveValue('https://example.org/a.zip')
  await input.fill('https://example.org/edited.zip')
  await offer('https://example.org/b.zip')
  await expect(input).toHaveValue('https://example.org/edited.zip')
  await page.getByRole('button', { name: '取消', exact: true }).click()
  await expect(input).toHaveValue('https://example.org/b.zip')
  await page.keyboard.press('Escape')
  await expect(page.getByRole('dialog')).toHaveCount(0)
  expect(calls.some(([method]) => method.startsWith('Create'))).toBe(false)
})

test('从托盘恢复时补取隐藏期间的任务状态', async ({ page }) => {
  const { calls } = await openApp(page)
  const count = () => calls.filter(([method]) => method === 'List').length
  const before = count()
  await page.evaluate(() => window.dispatchEvent(new CustomEvent('desktop:resync')))
  await expect.poll(count).toBe(before + 1)
})
