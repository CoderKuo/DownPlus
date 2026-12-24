import { expect, test, type Page } from '@playwright/test'
import type { Input } from '../src/types/task'
import type { RenameRule } from '../src/features/naming/service'
import { base, choose, openApp } from './fixture'

const button = (page: Page, name: string) => page.getByRole('button', { name, exact: true })
const second = { ...base, id: 't2', name: 'notes2.pdf', createdAt: base.createdAt - 1 }

// Keep the normal fixture's Wails service validation and call history. Never
// perform an actual file operation or launch the operating system's shell.
async function mockNaming(page: Page) {
  await page.evaluate(({ base, second }) => {
    const bridge = window as typeof window & { invoke: (method: string, ...args: unknown[]) => Promise<unknown> }
    bridge.invoke = new Proxy(bridge.invoke, {
      async apply(invoke, receiver, args) {
        const value = await Reflect.apply(invoke, receiver, args)
        if (args[0] === 'CheckDuplicates') {
          const inputs = args[1] as Input[]
          return inputs.flatMap((input, index) => {
            const name = input.name || input.url.split('/').pop()!
            if (!['notes.pdf', 'other.pdf', 'occupied.pdf'].includes(name)) return []
            return [{ index, directory: base.directory, name, local: true, suggested: name.replace('.pdf', ' (1).pdf'),
              ...(name === base.name && { reason: 'url', historyID: base.id }) }]
          })
        }
        if (args[0] === 'PreviewRename') {
          const rule = args[2] as RenameRule
          return [base, second].map((task, index) => ({ id: task.id, revision: task.revision, before: task.name,
            ...(rule.template === 'same.pdf' ? { after: rule.template, problem: 'duplicate' }
              : { after: `${rule.date}-${String(rule.start + index).padStart(rule.digits, '0')}_copy.pdf` }) }))
        }
        if (args[0] === 'RenameBatch') return { renamed: [base.id, second.id] }
        return value
      },
    })
  }, { base, second })
}

test('重复提示只在提交后出现，定位不启动下载，跳过不保存密码', async ({ page }) => {
  const { calls } = await openApp(page, [base])
  await mockNaming(page)
  await button(page, '新建任务').click()
  await page.getByLabel('下载地址', { exact: true }).fill('sftp://example.org/notes.pdf')
  await page.getByLabel('用户名').fill('user')
  await page.getByLabel('密码（可选）').fill('test-only')
  expect(calls.some(([name]) => name === 'CheckDuplicates')).toBe(false)
  await button(page, '立即下载').click()
  await expect(page.getByRole('dialog', { name: '发现重复任务' })).toBeVisible()
  await button(page, '定位历史任务').click()
  await button(page, '定位文件').click()
  await expect.poll(() => calls.some(([name]) => name === 'LocateDuplicate')).toBe(true)
  await button(page, '跳过并关闭').click()
  await expect(page.getByRole('dialog')).toHaveCount(0)
  expect(calls).toContainEqual(['OpenFolder', base.id])
  expect(calls.some(([method]) => ['Create', 'CreateBatch', 'OpenFile', 'SetPassword'].includes(method))).toBe(false)
  expect(JSON.stringify(calls)).not.toContain('test-only')
  expect(JSON.stringify(calls)).not.toContain('username')
})

test('批量跳过与另存保留顺序和参数，再次检查阻止同名写入', async ({ page }) => {
  await page.setViewportSize({ width: 900, height: 600 })
  const { calls } = await openApp(page, [base])
  await mockNaming(page)
  await button(page, '新建任务').click()
  const other = 'https://example.org/other.pdf'
  const fresh = 'https://example.org/fresh.txt'
  await page.getByLabel('下载地址', { exact: true }).fill([base.url, other, fresh].join('\n'))
  await page.getByRole('radio', { name: '加入等待' }).check()
  await button(page, '加入等待（3）').click()
  await expect(page.getByText('将创建 1 项，跳过 2 项')).toBeVisible()
  await button(page, '全部另存').click()
  await page.getByRole('group', { name: `处理 ${base.name}` }).getByRole('button', { name: '跳过' }).click()
  const draft = page.getByLabel('另存文件名 2')
  await expect(draft).toHaveValue('other (1).pdf')
  await draft.fill('occupied.pdf')
  await button(page, '加入等待（2）').click()
  await expect(page.getByRole('alert')).toContainText('已被占用')
  expect(calls.some(([name]) => name.startsWith('Create'))).toBe(false)
  await draft.fill('copy.pdf')
  await button(page, '加入等待（2）').click()
  await expect(page.getByRole('dialog')).toHaveCount(0)
  expect(calls.filter(([name]) => name.startsWith('Create'))).toEqual([['CreateBatch', [
    expect.objectContaining({ name: 'copy.pdf', url: other, startPaused: true }),
    expect.objectContaining({ name: '', url: fresh, startPaused: true }),
  ]]])
})

test('批量改名冲突时禁止提交，确认时发送同一份逐项预览', async ({ page }) => {
  const { calls } = await openApp(page, [base, second])
  await mockNaming(page)
  await page.getByLabel('全选当前列表').check()
  await button(page, '批量重命名').click()
  await page.getByLabel('文件名模板').fill('same.pdf')
  await expect(page.getByText('2 项冲突')).toBeVisible()
  await expect(button(page, '确认重命名（0）')).toBeDisabled()
  await page.getByLabel('正则表达式（可选）').fill('^notes(.*)$')
  await page.getByLabel('替换为').fill('copy$1')
  await page.getByLabel('起始序号').fill('7')
  await choose(page.getByLabel('序号位数'), '001')
  const date = page.getByRole('combobox', { name: '模板日期' })
  await date.fill('2025-02-29')
  await expect(date).toHaveAttribute('aria-invalid', 'true')
  await expect(page.getByText('请输入有效的模板日期。')).toBeVisible()
  await date.fill('2025-11-30')
  const picker = button(page, '选择日期')
  await picker.click()
  await button(page, '下个月').click()
  await page.getByRole('gridcell', { name: '2025-12-10' }).click()
  await expect(picker).toBeFocused()
  await expect(date).toHaveValue('2025-12-10')
  await page.getByLabel('文件名模板').fill('{date}-{n}_{name}{ext}')
  await expect(page.getByText('2025-12-10-007_copy.pdf')).toBeVisible()
  expect(calls.some(([name]) => name === 'RenameBatch')).toBe(false)
  await button(page, '确认重命名（2）').click()
  await expect(page.getByRole('dialog')).toHaveCount(0)
  expect(calls.filter(([name]) => name === 'RenameBatch')).toEqual([['RenameBatch', {
    template: '{date}-{n}_{name}{ext}', pattern: '^notes(.*)$', replacement: 'copy$1', digits: 3, start: 7, date: '2025-12-10',
  }, [
    { id: base.id, revision: 1, before: base.name, after: '2025-12-10-007_copy.pdf' },
    { id: second.id, revision: 1, before: second.name, after: '2025-12-10-008_copy.pdf' },
  ]]])
  await expect(page.getByRole('group', { name: '批量操作' })).toHaveCount(0)
})
