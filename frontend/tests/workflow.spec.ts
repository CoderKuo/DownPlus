import { expect, test } from '@playwright/test'
import type { Workflow, WorkflowView } from '../src/features/automation/workflow'
import { openApp } from './fixture'

test('下载工作流：限定范围、组合排序、持久启停和失败反馈', async ({ page }) => {
  await page.setViewportSize({ width: 900, height: 600 })
  await openApp(page)
  const state: WorkflowView = { rules: [], pending: 0, recent: [] }
  await page.exposeFunction('workflowMock', (name: string, rules?: Workflow[]) => {
    if (name === 'GetAutomation') return { config: { rules: [], sites: [], schedules: [] }, active: -1, regularLimit: 0 }
    if (name === 'SaveWorkflows' && rules) state.rules = rules
    return state
  })
  await page.evaluate(() => {
    type Invoke = (name: string, ...args: unknown[]) => Promise<unknown>
    const bridge = window as typeof window & { invoke: Invoke; workflowMock: Invoke }
    const invoke = bridge.invoke
    bridge.invoke = (name, ...args) => ['GetAutomation', 'GetWorkflows', 'SaveWorkflows'].includes(name)
      ? bridge.workflowMock(name, ...args) : invoke(name, ...args)
  })
  const click = (name: string) => page.getByRole('button', { name, exact: true }).click()
  const dialog = page.getByRole('dialog')
  await click('工具箱')
  await click('自动化规则')
  await click('下载工作流')
  await click('新建工作流')
  await expect(dialog.getByRole('switch', { name: '启用此项' })).toHaveAttribute('aria-checked', 'false')
  await dialog.getByLabel('工作流名称').fill('整理安装包')
  await click('保存')
  await expect(dialog.getByRole('alert')).toContainText('请指定')
  await dialog.getByLabel('文件类型（扩展名）').fill('.ZIP, 7z')
  await click('解压')
  await click('重命名')
  await click('上移：重命名')
  await click('同步到 NAS')
  await click('选择目录')
  await dialog.getByRole('switch', { name: '失败通知' }).click()
  await click('保存')
  await expect(dialog).toHaveCount(0)
  expect(state.rules[0]).toEqual({ name: '整理安装包', enabled: false, extensions: ['zip', '7z'], notifyFailure: true,
    steps: [{ kind: 'verify' }, { kind: 'rename', value: '{date}-{name}{ext}' }, { kind: 'extract' }, { kind: 'sync', value: 'D:\\资料' }] })
  const toggle = page.getByRole('switch', { name: '启用：整理安装包' })
  await toggle.click()
  await expect(toggle).toHaveAttribute('aria-checked', 'true')
  await click('站点规则')
  state.recent = [{ name: '整理安装包', file: 'source.zip', started: Date.now(), status: 'failed', kind: 'rename', step: 2, total: 4, problem: 'conflict' }]
  await click('下载工作流')
  await expect(toggle).toHaveAttribute('aria-checked', 'true')
  await expect(page.getByText('目标已存在，未覆盖。')).toBeVisible()
  await click('编辑：整理安装包')
  await click('删除：解压')
  await click('保存')
  await expect(dialog).toHaveCount(0)
  expect(state.rules[0]?.steps.map(s => s.kind)).toEqual(['verify', 'rename', 'sync'])
  await click('删除：整理安装包')
  await click('确认删除')
  await expect(page.getByText('暂无工作流')).toBeVisible()
  expect(state.rules).toEqual([])
})
