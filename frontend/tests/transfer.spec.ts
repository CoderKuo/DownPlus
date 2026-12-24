import { expect, test } from '@playwright/test'
import { base, choose, openApp } from './fixture'
import type { Task } from '../src/types/task'

const active: Task = { ...base, status: 'downloading', total: 1024 ** 4, downloaded: 100, maxConnections: 8, connections: 3, segmented: true, mirrors: ['https://example.org/file'] }

test('同一 HTTP 任务调整上限、恢复自动及错误回显', async ({ page }) => {
  const errors: Record<string, string> = {}
  const { calls, emit } = await openApp(page, [active], errors)
  await page.getByRole('listitem').click()
  const edit = page.getByRole('combobox', { name: '调整连接数' })
  await expect(edit).toHaveText('最多 8 个')
  await choose(edit, '最多 64 个')
  await expect.poll(() => calls.filter(([k]) => k === 'SetMaxConnections')).toEqual([['SetMaxConnections', active.id, 64]])
  await emit({ sequence: 2, globalSpeedLimit: 0, tasks: [{ ...active, revision: 2, maxConnections: 64 }], removed: [] })
  await expect(edit).toHaveText('最多 64 个')
  await choose(edit, '自动（推荐）')
  await expect.poll(() => calls.filter(([k]) => k === 'SetMaxConnections').at(-1)).toEqual(['SetMaxConnections', active.id, 0])
  await emit({ sequence: 3, globalSpeedLimit: 0, tasks: [{ ...active, revision: 3, maxConnections: 0 }], removed: [] })
  errors.SetMaxConnections = '更新失败，请重试'
  await choose(edit, '最多 1 个')
  await expect(page.getByText(errors.SetMaxConnections)).toBeVisible()
  await expect(edit).toHaveText('自动（推荐）')
  expect(calls.filter(([k]) => ['Create', 'Restart', 'Pause', 'Resume'].includes(k))).toHaveLength(0)
})

test('分段图限制为 128 格，按键查看区间，诊断仅显示已有证据', async ({ page }) => {
  await page.setViewportSize({ width: 900, height: 600 })
  const { emit } = await openApp(page, [active], {}, 1024 ** 2)
  await page.evaluate(() => {
    const api = window as typeof window & { invoke: (k: string, ...args: unknown[]) => Promise<unknown> }
    const original = api.invoke
    let count = 0
    api.invoke = async (key, ...args) => key === 'TransferStats' ? {
      cellBytes: 2 ** 33, cells: (count++ ? 'sswap' : 's.wa.').padEnd(128, '.'), synced: 2 ** 33,
      mode: 'segmented', target: 3, ceiling: 8, decision: 'no-gain', mirrors: 1, replaced: 1,
    } : original(key, ...args)
  })
  await page.getByRole('listitem').click()
  await page.getByRole('tab', { name: '分片' }).click()
  const grid = page.getByRole('group', { name: '文件区间' })
  await expect(grid.getByRole('button')).toHaveCount(128)
  await expect(grid.locator('[data-cell=p]')).toHaveCount(1)
  await grid.getByRole('button').first().press('End')
  await expect(grid.getByRole('button').last()).toBeFocused()
  await expect(page.locator('.piece-cursor')).toContainText('1,099,511,627,775')
  await page.getByRole('tab', { name: '速度' }).click()
  const panel = page.locator('.transfer-check')
  await expect(panel).toContainText('增加连接未明显提速')
  await expect(panel).toContainText('1 MiB/s')
  await expect(panel).toContainText('仅凭当前速度无法判断瓶颈')
  await emit({ sequence: 2, tasks: [{ ...active, revision: 2, status: 'retry_wait', retry: { attempt: 1, limit: 3, reason: 'HTTP 429', at: Date.now() + 30000 } }], removed: [], globalSpeedLimit: 0 })
  await expect(panel).toContainText('HTTP 429')
  await expect(panel).not.toContainText('增加连接未明显提速')
})

test('按稀疏块编号翻页，日志不沿用分块游标', async ({ page }) => {
  await openApp(page, [active])
  await page.evaluate(() => {
    const api = window as typeof window & { invoke: (k: string, ...args: unknown[]) => Promise<unknown> }
    const original = api.invoke
    api.invoke = async (key, ...args) => {
      if (key === 'Details') return { blocks: Array.from({ length: 30 }, (_, i) => ({ index: i * 4096, length: 123 })), hasMore: true, events: [] }
      if (key === 'BlockPage' && args[1] === 29 * 4096 + 1) return { blocks: [{ index: 245760, length: 99 }] }
      return original(key, ...args)
    }
  })
  await page.getByRole('listitem').click()
  await page.getByRole('tab', { name: '分片' }).click()
  await expect(page.locator('.insight-list li')).toHaveCount(30)
  await page.getByRole('button', { name: '下一页' }).click()
  await expect(page.locator('.insight-list li')).toHaveText(/块 245761/)
  await page.getByRole('button', { name: '上一页' }).click()
  await expect(page.locator('.insight-list li')).toHaveCount(30)
  await page.getByRole('tab', { name: '日志' }).click()
  await expect(page.getByText('暂无运行记录')).toBeVisible()
})
