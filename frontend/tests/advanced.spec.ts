import { expect, test, type Page } from '@playwright/test'
import { base, choose, openApp } from './fixture'
import type { Task } from '../src/types/task'

const button = (page: Page, name: string) => page.getByRole('button', { name, exact: true })
const links = (page: Page) => page.getByLabel('下载地址', { exact: true })
const showAdvanced = (page: Page) => page.getByRole('button', { name: /高级选项/ }).click()
const second = 'http://example.org/file?key=First%2FSecond'
const active: Task = {
  ...base, status: 'downloading', maxConnections: 4, connections: 3, segmented: true,
  speedLimit: 512 * 1024, route: 'environment', speed: 2048,
}

test('批量下载：行号校验、去重、整批提交，失败保留表单且不复用摘要和文件名', async ({ page }) => {
  await page.setViewportSize({ width: 900, height: 600 })
  const errors: Record<string, string> = { CreateBatch: '第 2 项：请选择有效的下载目录' }
  const { calls } = await openApp(page, [], errors)
  await button(page, '深色').click()
  await button(page, '新建任务').click()
  const dialog = page.getByRole('dialog')
  await links(page).fill(base.url)
  await page.getByLabel('文件名').fill('只适用于原文件.pdf')
  await showAdvanced(page)
  await page.getByLabel(/SHA-256/).fill('a'.repeat(64))
  await page.getByLabel(/SHA-512/).fill('b'.repeat(128))
  await links(page).fill(`${base.url}\n \ngopher://invalid\nhttps://user:pass@host\n${second}\n${base.url}`)
  await expect(links(page)).toHaveAttribute('aria-invalid', 'true')
  await expect(dialog).toContainText('第 3 行、第 4 行')
  await expect(dialog).toContainText('有效 2 个')
  await expect(dialog).toContainText('已去重 1 个')
  await expect(page.getByLabel('文件名', { exact: true })).toHaveCount(0)
  await expect(page.getByLabel(/SHA-/)).toHaveCount(0)
  await button(page, '立即下载（2）').click()
  await expect(page.getByRole('alert')).toContainText('HTTP')
  expect(calls.some(([name]) => name.startsWith('Create'))).toBe(false)
  const text = ` ${base.url} \n\n${second}\n${base.url}#section`
  await links(page).fill(text)
  await choose(page.getByLabel('最大连接数'), '最多 4 个')
  await page.getByLabel('单任务限速').fill('1.5')
  await page.getByLabel('严格').check()
  await button(page, '立即下载（2）').click()
  await expect(page.getByRole('alert')).toContainText(errors.CreateBatch!)
  await expect(links(page)).toHaveValue(text)
  const expected = [base.url, second].map(url => ({
    url, name: '', directory: base.directory, policy: 'strict', expectedSHA256: '', expectedSHA512: '',
    maxConnections: 4, speedLimit: 1572864,
  }))
  expect(calls.filter(([name]) => name.startsWith('Create'))).toEqual([['CreateBatch', expected]])
  delete errors.CreateBatch
  await button(page, '立即下载（2）').click()
  await expect(dialog).toHaveCount(0)
  await expect(page.getByRole('status')).toContainText('已创建 2 个下载任务')
  expect(calls.at(-1)).toEqual(['CreateBatch', expected])
  await expect(page.getByRole('listitem')).toHaveCount(0)
})

test('批量下载：TXT 小文件追加，去重后允许 100 个，超量不截断、不提交', async ({ page }) => {
  const { calls } = await openApp(page)
  await page.keyboard.press('Control+n')
  await links(page).fill(base.url)
  const load = (text: string) => page.locator('input[type=file]').setInputFiles({
    name: 'links.txt', mimeType: 'text/plain', buffer: Buffer.from(text),
  })
  await load('a'.repeat(256 * 1024 + 1))
  await expect(page.getByRole('alert')).toContainText('256 KiB')
  await expect(links(page)).toHaveValue(base.url)
  const other = Array.from({ length: 100 }, (_, i) => `https://example.org/${i}`)
  await load([base.url, ...other].join('\r\n'))
  await expect(links(page)).toHaveValue([base.url, base.url, ...other].join('\n'))
  await expect(page.getByRole('dialog')).toContainText('第 102 行超出上限')
  await links(page).press('Control+Enter')
  await expect(page.getByRole('alert')).toContainText('100 个不同链接')
  expect(calls.some(([name]) => name.startsWith('Create'))).toBe(false)
  await links(page).fill([base.url, base.url, ...other.slice(0, 99)].join('\n'))
  await links(page).press('Control+Enter')
  await expect(page.getByRole('dialog')).toHaveCount(0)
  const creates = calls.filter(([name]) => name.startsWith('Create'))
  expect(creates).toHaveLength(1)
  expect(creates[0]?.[0]).toBe('CreateBatch')
  expect(creates[0]?.[1]).toHaveLength(100)
})

test('单条高级下载：自动、单流、限速校验和切回单条后摘要清空', async ({ page }) => {
  const { calls } = await openApp(page)
  await button(page, '新建任务').click()
  await links(page).fill(base.url)
  await showAdvanced(page)
  await expect(page.getByLabel('最大连接数')).toHaveText('自动（推荐）')
  await expect(page.getByLabel('单任务限速')).toHaveValue('0')
  await page.getByLabel(/SHA-256/).fill('f'.repeat(64))
  await links(page).fill(`${base.url}\n${second}`)
  await links(page).fill(second)
  await expect(page.getByLabel(/SHA-256/)).toHaveValue('')
  await choose(page.getByLabel('最大连接数'), '1（单流）')
  await choose(page.getByLabel('限速单位'), 'KiB/s')
  await page.getByLabel('单任务限速').fill('1.1')
  await button(page, '立即下载').click()
  await expect(page.getByRole('alert')).toContainText('整数')
  expect(calls.some(([name]) => name.startsWith('Create'))).toBe(false)
  await page.getByLabel('单任务限速').fill('64')
  await button(page, '立即下载').click()
  await expect(page.getByRole('dialog')).toHaveCount(0)
  expect(calls.at(-1)).toEqual(['Create', {
    url: second, name: '', directory: base.directory, policy: 'smart', expectedSHA256: '', expectedSHA512: '',
    maxConnections: 1, speedLimit: 65536,
  }])
})

test('高并发档位：显示所需剩余大小，混合批量只对 HTTP 文件设置上限', async ({ page }) => {
  const { calls } = await openApp(page)
  await button(page, '新建任务').click()
  await links(page).fill(base.url)
  await showAdvanced(page)
  const max = page.getByLabel('最大连接数')
  await expect(max).toHaveText('自动（推荐）')
  for (const count of [16, 32, 64]) {
    await choose(max, `最多 ${count} 个`)
    await expect(max).toHaveAccessibleDescription(new RegExp(`${count * 4} MiB`))
    await expect(page.getByRole('button', { name: /高级选项/ })).toContainText(`最多 ${count} 个连接`)
  }
  const ftp = 'ftp://example.org/test.bin'
  const magnet = 'magnet:?xt=urn:btih:0123456789012345678901234567890123456789'
  await links(page).fill([base.url, ftp, magnet].join('\n'))
  await button(page, '立即下载（3）').click()
  await expect(page.getByRole('dialog')).toHaveCount(0)
  const batch = calls.find(([name]) => name === 'CreateBatch')?.[1]
  expect(batch).toEqual([
    expect.objectContaining({ url: base.url, maxConnections: 64 }),
    expect.objectContaining({ url: ftp }), expect.objectContaining({ url: magnet }),
  ])
  expect(batch).not.toEqual(expect.arrayContaining([expect.objectContaining({ url: ftp, maxConnections: expect.anything() })]))
  expect(batch).not.toEqual(expect.arrayContaining([expect.objectContaining({ url: magnet, maxConnections: expect.anything() })]))
})
test('全局限速：底栏读取快照，仅使用服务端进度更新，纯全局事件可解除限速', async ({ page }) => {
  const errors: Record<string, string> = { SetGlobalSpeedLimit: '设置未保存' }
  const { calls, emit } = await openApp(page, [active], errors, 2048)
  const trigger = page.getByRole('contentinfo').getByRole('button', { name: /全局限速/ })
  await expect(trigger).toContainText('2 KiB/s')
  await trigger.click()
  const amount = page.getByLabel('下载速度上限')
  await expect(amount).toHaveValue('2')
  await expect(page.getByLabel('限速单位')).toHaveText('KiB/s')
  await amount.fill('0.5')
  await button(page, '保存限速').click()
  await expect(page.getByRole('alert')).toContainText('1 KiB/s')
  expect(calls.some(([name]) => name === 'SetGlobalSpeedLimit')).toBe(false)
  await choose(page.getByLabel('限速单位'), 'MiB/s')
  await button(page, '保存限速').click()
  await expect(page.getByRole('alert')).toContainText('设置未保存')
  await expect(amount).toHaveValue('0.5')
  delete errors.SetGlobalSpeedLimit
  await button(page, '保存限速').click()
  await expect(page.getByRole('dialog')).toHaveCount(0)
  expect(calls.at(-1)).toEqual(['SetGlobalSpeedLimit', 524288])
  await expect(trigger).toContainText('2 KiB/s')
  await emit({ sequence: 2, tasks: [], removed: [], globalSpeedLimit: 524288 })
  await expect(trigger).toContainText('512 KiB/s')
  await trigger.click()
  await page.getByRole('radio', { name: '不限速' }).check()
  await button(page, '解除限速').click()
  await expect(page.getByRole('dialog')).toHaveCount(0)
  expect(calls.at(-1)).toEqual(['SetGlobalSpeedLimit', 0])
  await emit({ sequence: 3, tasks: [], removed: [], globalSpeedLimit: 0 })
  await expect(trigger).toContainText('不限速')
  await expect(page.getByRole('listitem')).toHaveCount(1)
})

test('任务限速：动态分段、活跃请求和代理共存，保留编辑草稿，零值解除', async ({ page }) => {
  const { calls, emit } = await openApp(page, [active], {}, 2097152)
  await page.getByRole('listitem').click()
  const detail = page.getByRole('complementary', { name: '任务详情' })
  await expect(detail).toContainText('环境变量代理')
  await expect(detail).toContainText('分段下载已启用')
  await expect(detail).toContainText('活跃请求3 个')
  await expect(detail).toContainText('最大连接数4')
  await expect(detail).toContainText('单任务限速512 KiB/s')
  await button(page, '调整限速').click()
  await expect(page.getByRole('dialog')).toContainText('当前全局：2 MiB/s')
  await page.getByRole('radio', { name: '2 MiB/s' }).check()
  await emit({ sequence: 2, tasks: [{ ...active, connections: 1, revision: 2 }], removed: [], globalSpeedLimit: 0 })
  await expect(page.getByLabel('下载速度上限')).toHaveValue('2')
  await button(page, '保存限速').click()
  await expect(page.getByRole('dialog')).toHaveCount(0)
  expect(calls.at(-1)).toEqual(['SetSpeedLimit', active.id, 2097152])
  await expect(detail).toContainText('单任务限速512 KiB/s')
  await expect(detail).toContainText('活跃请求1 个')
  const updated = { ...active, connections: 0, speedLimit: 2097152, revision: 3 }
  await emit({ sequence: 3, tasks: [updated], removed: [], globalSpeedLimit: 0 })
  await expect(detail).toContainText('活跃请求0 个')
  await expect(detail).toContainText('分段下载已启用')
  await expect(detail).toContainText('单任务限速2 MiB/s')
  await button(page, '调整限速').click()
  await page.getByLabel('下载速度上限').fill('0')
  await button(page, '解除限速').click()
  await expect(page.getByRole('dialog')).toHaveCount(0)
  expect(calls.at(-1)).toEqual(['SetSpeedLimit', active.id, 0])
  await emit({ sequence: 4, tasks: [{ ...updated, speedLimit: 0, revision: 4 }], removed: [], globalSpeedLimit: 0 })
  await expect(detail).toContainText('单任务限速不限速')
  await button(page, '调整限速').click()
  await emit({ sequence: 5, tasks: [], removed: [active.id], globalSpeedLimit: 0 })
  await expect(page.getByRole('dialog')).toHaveCount(0)
  await expect(detail).toHaveCount(0)
})
