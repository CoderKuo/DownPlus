import { expect, test, type Page } from '@playwright/test'
import type { Task } from '../src/types/task'
import { base, openApp } from './fixture'

const movie: Task = { ...base, id: 'video', name: 'movie.mp4', url: 'https://example.invalid/movie.mp4', status: 'downloading' }
const source = '/__downplus_preview/' + 'a'.repeat(64)

async function previewApp(page: Page, open: () => string | Promise<string>) {
  const app = await openApp(page, [movie, base])
  await page.exposeFunction('openPreviewMock', open)
  await page.evaluate(() => {
    const bridge = window as unknown as {
      invoke(method: string, ...args: unknown[]): Promise<unknown>
      openPreviewMock(): Promise<string>
    }
    const invoke = bridge.invoke
    bridge.invoke = async (method, ...args) => {
      const value = await invoke(method, ...args)
      if (method === 'OpenVideoPreview') return bridge.openPreviewMock()
      if (method === 'RenewVideoPreview') return true
      return value
    }
  })
  await page.getByRole('button', { name: `查看详情：${movie.name}` }).click()
  return app
}

test('用户点播后才加载同源 video；切换任务时停止加载并且只撤销一次', async ({ page }) => {
  let finish!: () => void
  const pending = new Promise<void>(resolve => { finish = resolve })
  await page.route('**/__downplus_preview/**', async route => {
    await pending
    await route.abort().catch(() => {})
  })
  try {
    const { calls, emit } = await previewApp(page, () => source)
    const player = page.locator('video')
    await expect(player).toHaveCount(0)
    expect(calls.some(([action]) => action === 'OpenVideoPreview')).toBe(false)
    const request = page.waitForRequest('**/__downplus_preview/**')
    await page.getByRole('button', { name: '边下边播' }).click()
    const initial = await request
    expect(initial.url()).toBe(new URL(source, page.url()).href)
    expect(initial.headers().range).toMatch(/^bytes=0-/)
    expect(calls).toContainEqual(['OpenVideoPreview', movie.id])
    await expect(player).toHaveAttribute('src', source)
    await expect(player).toHaveJSProperty('controls', true)
    await emit({ sequence: 2, tasks: [{ ...movie, downloaded: movie.downloaded + 100, revision: 2 }], removed: [], globalSpeedLimit: 0 })
    await expect(player).toHaveAttribute('src', source)
    await page.getByRole('button', { name: `查看详情：${base.name}` }).click()
    await expect(player).toHaveCount(0)
    await expect.poll(() => calls.filter(([name]) => name === 'CloseVideoPreview')).toEqual([['CloseVideoPreview', source]])
    expect(calls.some(([action]) => action === 'OpenFile')).toBe(false)
  } finally {
    finish()
  }
})

test('关闭详情后才返回的预览立即撤销，不显示旧任务', async ({ page }) => {
  let resolve!: (path: string) => void
  const delayed = new Promise<string>(done => { resolve = done })
  const { calls } = await previewApp(page, () => delayed)
  await page.getByRole('button', { name: '边下边播' }).click()
  await expect(page.getByRole('button', { name: '关闭预览' })).toBeVisible()
  await page.getByRole('button', { name: '关闭详情' }).click()
  resolve(source)
  await expect.poll(() => calls.filter(([name]) => name === 'CloseVideoPreview')).toEqual([['CloseVideoPreview', source]])
  await expect(page.locator('video')).toHaveCount(0)
})

test('不把任意返回路径或任务地址作为播放源', async ({ page }) => {
  const { calls } = await previewApp(page, () => '/unrelated.mp4')
  await page.getByRole('button', { name: '边下边播' }).click()
  await expect(page.getByRole('alert')).toContainText('视频开头尚未就绪')
  await expect(page.locator('video')).toHaveCount(0)
  expect(calls.some(([action]) => action === 'OpenFile')).toBe(false)
})
