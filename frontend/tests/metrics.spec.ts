import { expect, test, type Page } from '@playwright/test'
import type { MetricsReport } from '../src/features/metrics/Metrics'
import { base, openApp } from './fixture'

const button = (page: Page, name: string) => page.getByRole('button', { name, exact: true })
const empty = { bytes: 0, average: null, peak: null, successRate: null, successes: 0, failures: 0 }
const report: MetricsReport = {
  started: '2026-12-01 08:00:00', updated: '2026-12-13 10:30:00',
  from: '2026-12-07', to: '2026-12-13', saveFailed: false,
  days: [
    { date: '2026-12-13', bytes: 5 * 1024 ** 3, average: 2 * 1024 ** 2, peak: 4 * 1024 ** 2, successRate: 1, successes: 2, failures: 0 },
    { ...empty, date: '2026-12-09', failures: 1, successRate: 0 },
  ],
  total: { bytes: 5 * 1024 ** 3, average: 2 * 1024 ** 2, peak: 4 * 1024 ** 2, successRate: 2 / 3, successes: 2, failures: 1 },
}

async function openMetrics(page: Page, load: (range: number) => MetricsReport) {
  await openApp(page, [{ ...base, status: 'completed', downloaded: base.total }])
  const calls: unknown[][] = []
  await page.exposeFunction('metricsCall', (range: number, ...rest: unknown[]) => {
    calls.push([range, ...rest])
    return load(range)
  })
  await page.evaluate(() => {
    type Invoke = (...args: unknown[]) => Promise<unknown>
    const runtime = window as typeof window & { invoke: Invoke; metricsCall: Invoke }
    const invoke = runtime.invoke
    runtime.invoke = (name, ...args) => name === 'DownloadMetrics' ? runtime.metricsCall(...args) : invoke(name, ...args)
  })
  await button(page, '工具箱').click()
  await button(page, '下载统计').click()
  return calls
}

test('下载统计：仅显示有记录的日期；范围切换只传天数，原地切换语言', async ({ page }) => {
  await page.setViewportSize({ width: 900, height: 600 })
  const calls = await openMetrics(page, days => ({ ...report, from: days === 30 ? '2026-11-14' : report.from }))
  const table = page.getByRole('table', { name: '每日流量' })
  await expect(table.getByRole('row')).toHaveCount(3)
  const latest = table.getByRole('row', { name: /2026-12-13/ })
  await expect(latest.getByRole('cell')).toHaveText(['5 GB', '2 MB/s', '4 MB/s', '2 / 0', '100%'])
  await expect(table.getByRole('row', { name: /2026-12-09/ }).getByRole('cell'))
    .toHaveText(['0 B', '—', '—', '0 / 1', '0%'])
  await expect(page.getByText('66.7%', { exact: true })).toBeVisible()
  expect(calls[0]).toEqual([7])
  await button(page, '近 30 天').click()
  await expect(page.getByText(/2026-11-14 – 2026-12-13/)).toBeVisible()
  expect(calls.at(-1)).toEqual([30])
  await page.getByText('统计口径', { exact: true }).click()
  await expect(page.getByText(/这不是网卡流量/)).toBeVisible()
  await page.evaluate(() => window.dispatchEvent(new CustomEvent('downplus:locale', { detail: 'en-US' })))
  await expect(button(page, 'Last 30 days')).toHaveAttribute('aria-pressed', 'true')
  await expect(page.getByRole('table', { name: 'Daily downloads' })).toBeVisible()
  await expect(page.getByText(/This is not network usage/)).toBeVisible()
})

test('下载统计：获取失败后重试，不从旧任务补历史，保存失败显示警告', async ({ page }) => {
  let failed = true
  await openMetrics(page, () => {
    if (failed) throw new Error('read error')
    return { ...report, saveFailed: true, days: [], total: empty }
  })
  await expect(page.getByRole('alert')).toContainText('无法读取下载统计')
  failed = false
  await button(page, '重试').click()
  await expect(page.getByRole('heading', { name: '这段时间没有下载记录' })).toBeVisible()
  await expect(page.getByText(/仅显示有记录的日期/)).toBeVisible()
  await expect(page.getByRole('alert')).toContainText('统计未能写入磁盘')
  await expect(page.getByRole('table')).toHaveCount(0)
})
