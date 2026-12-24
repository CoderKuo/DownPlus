import { expect, test } from '@playwright/test'
import { base, openApp } from './fixture'

// Diagnostic only: rAF cadence in the test browser is not a measurement of
// native compositor presentation. Use --headed on the designated test rig.
test('万条列表滚动帧间隔与进度刷新采样', async ({ page }) => {
  test.skip(process.env.DOWNPLUS_FRAME_TEST !== '1', '仅在指定设备上按需运行')
  await openApp(page)
  await page.evaluate(source => {
    const tasks = Array.from({ length: 10001 }, (_, i) => ({ ...source, id: `f-${i}`,
      name: `archive-${i}.zip`, createdAt: source.createdAt - i, status: 'downloading' }))
    window.dispatchEvent(new CustomEvent('task:progress', { detail: { sequence: 2, tasks, removed: [], globalSpeedLimit: 0 } }))
  }, base)
  const list = page.locator('.task-scroller')
  await expect(list.getByRole('listitem').first()).toContainText('archive-0.zip')
  const results = await list.evaluate(async (element, source) => {
    await document.fonts.ready
    const frame = () => new Promise<number>(resolve => requestAnimationFrame(resolve))
    const start = await frame()
    const gaps: number[] = []
    let previous = start, lastUpdate = start, updates = 0
    while (previous - start < 5500) {
      const now = await frame()
      if (document.hidden) throw new Error('测试窗口不可见，无法测量')
      // 500 ms warmup, then five seconds at 1200 CSS pixels/second.
      if (previous - start >= 500) gaps.push(now - previous)
      element.scrollTop = Math.round((now - start) * 1.2)
      if (now - lastUpdate >= 250) {
        lastUpdate += 250
        updates++
        const index = Math.floor(element.scrollTop / 64)
        const tasks = Array.from({ length: 5 }, (_, i) => ({ ...source, id: `f-${index + i}`,
          name: `archive-${index + i}.zip`, createdAt: source.createdAt - index - i,
          revision: updates + 1, status: 'downloading', speed: 262144, downloaded: source.downloaded + updates * 65536 }))
        window.dispatchEvent(new CustomEvent('task:progress', { detail: { sequence: 2 + updates, tasks, removed: [], globalSpeedLimit: 0 } }))
      }
      previous = now
    }
    const sorted = gaps.sort((a, b) => a - b)
    const duration = sorted.reduce((sum, value) => sum + value, 0)
    return { samples: sorted.length, durationMs: Math.round(duration), updates,
      fps: Math.round(sorted.length * 10000 / duration) / 10,
      p95Ms: Math.round(sorted[Math.ceil(sorted.length * .95) - 1]! * 10) / 10,
      over50Ms: sorted.filter(gap => gap > 50).length, scrollTop: element.scrollTop }
  }, base)
  console.log('Chromium rAF (10001 tasks, 4 Hz synthetic updates):', JSON.stringify(results))
  expect(results.durationMs).toBeGreaterThan(4500)
  expect(results.updates).toBeGreaterThanOrEqual(20)
  expect(results.scrollTop).toBeGreaterThan(6000)
  await expect(list.getByRole('listitem').first()).not.toContainText('archive-0.zip')
  await expect(page.getByText('同步中断')).toHaveCount(0)
})
