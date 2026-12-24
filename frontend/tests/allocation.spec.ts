import { expect, test } from '@playwright/test'
import { base, openApp } from './fixture'

test('新建任务：HTTP 预分配说明随高级选项、资源类型和语言切换', async ({ page }) => {
  await openApp(page)
  await page.getByRole('button', { name: '新建任务', exact: true }).click()
  const dialog = page.getByRole('dialog')
  const links = dialog.getByLabel('下载地址', { exact: true })
  const hint = dialog.getByText(/自动预留磁盘空间/)
  await links.fill(base.url)
  await expect(hint).toHaveCount(0)
  await dialog.getByRole('button', { name: /高级选项/ }).click()
  await expect(hint).toContainText('大小未知或文件系统不支持预分配时，边下载边分配')
  await links.fill('https://example.org/stream.m3u8')
  await expect(hint).toHaveCount(0)
  await links.fill(`${base.url}\nhttps://example.org/other.bin`)
  await expect(hint).toBeVisible()
  await page.evaluate(() => window.dispatchEvent(new CustomEvent('downplus:locale', { detail: 'en-US' })))
  await expect(dialog.getByText(/Disk space is reserved/)).toContainText('preallocation is unavailable')
})
