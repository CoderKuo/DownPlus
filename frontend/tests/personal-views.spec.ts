import { expect, test, type Page } from '@playwright/test'
import { base, choose, openApp } from './fixture'

const button = (page: Page, name: string) => page.getByRole('button', { name, exact: true })
const rows = (page: Page) => page.getByRole('list', { name: '任务列表' }).getByRole('listitem')

test('任务备注可取消、重载和清空，智能文件夹随状态和备注动态变化', async ({ page }) => {
  const other = { ...base, id: '2', name: 'report.pdf' }
  const { emit } = await openApp(page, [base, other])
  const edit = button(page, `标签与分类：${base.name}`)
  const note = page.getByRole('textbox', { name: '任务备注' })
  await edit.click()
  await note.fill('review\n<b>today</b>')
  await button(page, '保存标记').click()
  await page.reload()
  await edit.click()
  await expect(note).toHaveValue('review\n<b>today</b>')
  await note.fill('cancelled')
  await button(page, '取消').click()
  await button(page, '新建智能文件夹').click()
  await page.getByLabel('文件夹名称').fill('阅读清单')
  await expect(button(page, '保存并查看')).toBeDisabled()
  await page.getByLabel('备注包含').fill('REVIEW')
  await choose(page.getByRole('combobox', { name: '任务状态' }), '已暂停')
  await button(page, '保存并查看').click()
  await expect(rows(page)).toHaveCount(1)
  await expect(rows(page)).toContainText(base.name)
  await emit({ tasks: [{ ...base, revision: 2, status: 'downloading' }], removed: [], sequence: 2, globalSpeedLimit: 0 })
  await expect(rows(page)).toHaveCount(0)
  await page.reload()
  await choose(page.getByRole('combobox', { name: '智能文件夹' }), '阅读清单')
  await edit.click()
  await note.clear()
  await button(page, '保存标记').click()
  await expect(rows(page)).toHaveCount(0)
  await button(page, '编辑智能文件夹').click()
  await button(page, '移除文件夹').click()
  await button(page, '确认移除文件夹').click()
  await expect(rows(page)).toHaveCount(2)
  await edit.click()
  await expect(note).toHaveValue('')
})

test('历史时间轴按本地日历筛选，返回全部任务时重置', async ({ page }) => {
  await page.clock.setFixedTime(new Date('2025-05-21T12:00:00Z'))
  const stamps = await page.evaluate(() => [21, 20, 14, 0].map(d => new Date(2025, 4, d, 8).getTime()))
  const tasks = stamps.map((createdAt, i) => ({ ...base, createdAt, id: `date${i}`, name: `file-${i}.zip` }))
  await openApp(page, tasks)
  for (const [index, name] of ['今天', '昨天', '上周', '上月'].entries()) {
    await button(page, name).click()
    await expect(rows(page)).toHaveCount(1)
    await expect(rows(page)).toContainText(tasks[index]!.name)
  }
  await button(page, '全部任务').click()
  await expect(rows(page)).toHaveCount(4)
})

test('目录分析按实际占用显示类别和大文件，只向服务提交任务 ID', async ({ page }) => {
  await openApp(page, [{ ...base, directory: 'D:\\外置' }])
  await page.evaluate(() => {
    const bridge = window as typeof window & { invoke: (method: string, ...args: unknown[]) => Promise<unknown> }
    const original = bridge.invoke
    bridge.invoke = async (method, ...args) => {
      if (method !== 'AnalyzeDownloadSpace') return original(method, ...args)
      if (args.length !== 1 || args[0] !== 't1') throw new Error('Expected task ID')
      return { directory: 'D:\\外置', groups: [{ extension: '.mp4', files: 1, bytes: 8192, allocated: 4096 }, { extension: '.zip', files: 2, bytes: 12288, allocated: 12288 }],
        largest: [{ name: 'files/big.zip', bytes: 8192, allocated: 8192 }], skipped: 1, links: 0, partial: false }
    }
  })
  await button(page, '工具箱').click()
  await page.getByRole('button', { name: '文件维护' }).click()
  const region = page.getByRole('region', { name: '下载目录空间分析' })
  await choose(region.getByRole('combobox'), 'D:\\外置')
  await button(page, '分析空间').click()
  await expect(region).toContainText('16 KB')
  await expect(region).toContainText('75.0%')
  await expect(region).toContainText('已跳过 1 项')
  await region.getByText('占用最大的文件').click()
  await expect(region.getByText('files/big.zip')).toBeVisible()
})
