import { expect, test } from '@playwright/test'
import { openApp, base, choose } from './fixture'

const day = new Date(); day.setDate(day.getDate() + 1); day.setHours(10, 30, 0, 0)
const planned = { ...base, id: 'scheduled-1', name: '明日资料.zip', status: 'scheduled' as const, startAt: day.getTime() }
const key = `${day.getFullYear()}-${String(day.getMonth()+1).padStart(2,'0')}-${String(day.getDate()).padStart(2,'0')}`

test('下载计划：本地日期浏览、确认框修改任务时间、空间阈值保存错误', async ({ page }) => {
  const { calls } = await openApp(page, [planned])
  await page.evaluate(() => {
    const bridge = window as typeof window & { invoke: (name:string,...args:unknown[])=>Promise<unknown> }
    const invoke = bridge.invoke
    bridge.invoke = (name,...args) => {
      if (name === 'DiskSpace') return Promise.resolve({path:'C:\\Downloads',free:4*1024**3,total:100*1024**3})
      if (name === 'GetSpaceWarning') return Promise.resolve({threshold:5*1024**3})
      return invoke(name,...args)
    }
  })
  await page.getByRole('button', { name: '工具箱', exact: true }).click()
  await page.getByRole('button', { name: '下载计划', exact: true }).click()
  await page.getByRole('button', { name: '检查空间' }).click()
  await expect(page.getByText(/剩余 4 GiB/)).toBeVisible()
  await page.getByLabel('低于此值时预警（GiB，0 关闭）').fill('6')
  await page.getByRole('button', { name: '保存阈值' }).click()
  await expect(page.locator('.planning-warning')).toContainText('低于预警阈值')
  await expect.poll(() => calls.find(([name]) => name === 'SaveSpaceWarning')).toEqual(['SaveSpaceWarning', 6 * 1024 ** 3])
  await page.getByLabel('低于此值时预警（GiB，0 关闭）').fill('-1')
  await page.getByRole('button', { name: '保存阈值' }).click()
  await expect(page.locator('.planning-error')).toContainText('请输入有效')
  expect(calls.filter(([name]) => name === 'SaveSpaceWarning')).toHaveLength(1)
  await page.getByRole('gridcell', { name: key }).click()
  await expect(page.getByText('明日资料.zip')).toBeVisible()
  await page.getByRole('button', { name: '修改计划：明日资料.zip' }).click()
  await expect(page.getByRole('dialog')).toBeVisible()
  await page.getByRole('button', { name: '保存计划' }).click()
  await expect.poll(() => calls.find(([name]) => name === 'Schedule')).toEqual(['Schedule', planned.id, day.getTime()])
})

test('模板保存白名单设置，应用后不改地址也不自动提交', async ({ page }) => {
  const { calls } = await openApp(page)
  await page.getByRole('button', { name: '添加下载链接', exact: true }).click()
  const dialog = page.getByRole('dialog')
  const links = dialog.getByLabel('下载地址', { exact: true })
  await links.fill('https://example.org/first.pdf?key=private')
  await dialog.getByLabel('保存目录', { exact: true }).fill('D:\\资料')
  await dialog.getByRole('radio', { name: '加入等待' }).check()
  await dialog.getByLabel('模板名称', { exact: true }).fill('资料库')
  await dialog.getByRole('button', { name: '保存当前设置' }).click()
  const read = () => page.evaluate(() => JSON.parse(localStorage.getItem('downplus.download-templates') || '[]'))
  expect(await read()).toEqual([{ name: '资料库', directory: 'D:\\资料', mode: 'paused', policy: 'smart', priority: 0, speedLimit: 0, maxConnections: 0 }])
  await dialog.getByLabel('模板名称', { exact: true }).fill('资料库')
  await dialog.getByRole('button', { name: '保存当前设置' }).click()
  await expect(dialog.getByText('模板名称已存在。')).toBeVisible()
  await dialog.getByRole('radio', { name: '立即下载' }).check()
  await links.fill(base.url)
  await dialog.getByLabel('保存目录', { exact: true }).fill(base.directory)
  await choose(dialog.getByRole('combobox', { name: '已保存模板' }), '资料库')
  await expect(links).toHaveValue(base.url)
  await expect(dialog.getByLabel('保存目录', { exact: true })).toHaveValue('D:\\资料')
  await expect(dialog.getByRole('radio', { name: '加入等待' })).toBeChecked()
  await dialog.getByRole('button', { name: '删除', exact: true }).click()
  expect(await read()).toEqual([])
  expect(calls.some(([name]) => ['Create', 'CreateBatch', 'SetPassword'].includes(name))).toBe(false)
})
