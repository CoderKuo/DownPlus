import { expect, test } from '@playwright/test'
import { base, openApp } from './fixture'

test('本地备份仅通过系统选择目录，支持周期、保留、立即备份和受控导入', async ({ page }) => {
  const { calls } = await openApp(page, [base])
  const policy = { enabled: false, directory: '', hours: 24, keep: 7, last: 0, next: 0, file: '', problem: '' }
  let fail = true
  await page.exposeFunction('backupCall', (method: string, ...args: unknown[]) => {
    calls.push([method, ...args])
    if (method === 'BackupStatus') return policy
    if (method === 'ChooseBackupDirectory') policy.directory = 'D:\\Backups'
    if (method === 'ConfigureBackup') {
      policy.enabled = !!args[0]
      policy.hours = Number(args[1])
      policy.keep = Number(args[2])
      policy.next = Date.now() + policy.hours * 3_600_000
    }
    if (method === 'RunBackup') {
      if (fail) { fail = false; throw new Error('写入失败') }
      policy.file = 'DownPlus-sample.json'
      policy.last = Date.now()
      policy.next = Date.now() + policy.hours * 3_600_000
      return true
    }
    if (method === 'PreviewBackup') return { token: 'selected', created: Date.now(), tasks: 1, eligible: 1, labels: 1, rules: 1 }
    if (method === 'ImportBackup') return { added: 0, skipped: 1, library: { tags: [{ id: 'new', name: '恢复的标签', color: '#008477' }] } }
  })
  await page.evaluate(() => {
    type Invoke = (name: string, ...args: unknown[]) => Promise<unknown>
    const w = window as typeof window & { invoke: Invoke; backupCall: Invoke }
    const invoke = w.invoke
    w.invoke = (name, ...args) => name.includes('Backup') ? w.backupCall(name, ...args) : invoke(name, ...args)
  })
  const click = (name: string) => page.getByRole('button', { name, exact: true }).click()
  const methods = (name: string) => calls.filter(call => call[0] === name)
  await click('工具箱')
  await click('监控与迁移')
  const toggle = page.getByRole('switch', { name: '定期备份' })
  await expect(toggle).toBeDisabled()
  await click('选择备份目录')
  await expect(page.getByText('D:\\Backups')).toBeVisible()
  expect(methods('ChooseBackupDirectory')).toEqual([['ChooseBackupDirectory']])
  await page.getByRole('combobox', { name: '备份周期' }).click()
  await page.getByRole('option', { name: '每周' }).click()
  await page.getByRole('combobox', { name: '备份保留数量' }).click()
  await page.getByRole('option', { name: '14 份' }).click()
  await toggle.click()
  await expect(toggle).toHaveAttribute('aria-checked', 'true')
  expect(methods('ConfigureBackup').at(-1)).toEqual(['ConfigureBackup', true, 168, 14])
  await click('立即备份')
  await expect(page.getByText(/写入失败/)).toBeVisible()
  await click('立即备份')
  await expect(page.getByText('DownPlus-sample.json')).toBeVisible()
  expect(methods('RunBackup').at(-1)).toEqual(['RunBackup', { tags: [], categories: [], marks: {} }, false])
  await click('从备份导入')
  await page.getByRole('dialog').getByRole('button', { name: '取消' }).click()
  expect(methods('ImportBackup')).toHaveLength(0)
  await click('从备份导入')
  await expect(page.getByRole('switch', { name: '覆盖下载设置' })).toHaveAttribute('aria-checked', 'false')
  await click('确认导入')
  await expect(page.getByText('新增 0 个暂停任务，跳过 1 条记录。')).toBeVisible()
  expect(methods('ImportBackup')).toEqual([['ImportBackup', 'selected', false, true]])
  expect(await page.evaluate(() => localStorage.getItem('downplus.organizer.v1'))).toContain('恢复的标签')
  await click('全部任务')
  policy.next = Date.now() - 1
  await page.evaluate(() => window.dispatchEvent(new Event('focus')))
  await expect.poll(() => methods('RunBackup').at(-1)?.[2]).toBe(true)
})
