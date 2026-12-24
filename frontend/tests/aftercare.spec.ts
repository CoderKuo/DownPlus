import { expect, test, type Page } from '@playwright/test'
import type { Action, AftercareView } from '../src/features/aftercare/bridge'
import { openApp } from './fixture'

const button = (page: Page, name: string) => page.getByRole('button', { name, exact: true })

// Test-only bridge: no filesystem, power or application lifecycle commands.
async function openAftercare(page: Page) {
  await page.setViewportSize({ width: 900, height: 600 })
  const { calls } = await openApp(page)
  const state: AftercareView = {
    autoExtract: false, sevenZip: false, result: '', archive: '', action: '', deadline: 0, outcome: '',
  }
  await page.exposeFunction('mockAftercare', (method: string, ...args: unknown[]) => {
    calls.push([method, ...args])
    switch (method) {
      case 'AftercareStatus': break
      case 'SetAutoExtract': state.autoExtract = Boolean(args[0]); break
      case 'ArmAftercare': state.action = args[0] as Action; state.outcome = ''; break
      case 'CancelAftercare': state.action = ''; state.deadline = 0; state.outcome = 'cancelled'; break
      default: throw new Error(method)
    }
    return { ...state }
  })
  await page.evaluate(() => {
    type Invoke = (method: string, ...args: unknown[]) => Promise<unknown>
    const bridge = window as typeof window & { invoke: Invoke; mockAftercare: Invoke }
    const original = bridge.invoke
    bridge.invoke = (method, ...args) => method.includes('Aftercare') || method === 'SetAutoExtract'
      ? bridge.mockAftercare(method, ...args) : original(method, ...args)
  })
  await button(page, '工具箱').click()
  await button(page, '完成后操作').click()
  await expect(page.getByRole('switch', { name: '下载完成后自动解压' })).toBeVisible()
  return { state, called: (method: string) => calls.filter(([name]) => name === method).map(([, ...args]) => args) }
}

test('自动解压默认关闭，提示缺少 7-Zip，切换语言时保留选项和文件名', async ({ page }) => {
  const { state, called } = await openAftercare(page)
  const toggle = page.getByRole('switch', { name: '下载完成后自动解压' })
  await expect(toggle).toHaveAttribute('aria-checked', 'false')
  await expect(page.getByText(/未检测到 7-Zip/)).toBeVisible()
  await page.getByText('解压位置与安全限制').click()
  await expect(page.getByText(/不覆盖已有文件夹/)).toBeVisible()
  state.archive = '设置.zip'
  state.result = 'extracted'
  await toggle.click()
  await expect(toggle).toHaveAttribute('aria-checked', 'true')
  await page.evaluate(() => window.dispatchEvent(new CustomEvent('downplus:locale', { detail: 'en-US' })))
  await expect(page.getByText('设置.zip.extracted', { exact: true })).toBeVisible()
  await expect(page.getByText(/7-Zip not found/)).toBeVisible()
  const english = page.getByRole('switch', { name: 'Extract archives after download' })
  await expect(english).toHaveAttribute('aria-checked', 'true')
  await english.click()
  await expect.poll(() => called('SetAutoExtract')).toEqual([[true], [false]])
  expect(called('ArmAftercare')).toEqual([])
})

test('打开目录和会话授权分别处理；离开工具箱后仍可撤销模拟倒计时', async ({ page }) => {
  const { state, called } = await openAftercare(page)
  await expect(page.getByText('未设置完成动作')).toBeVisible()
  for (const action of ['退出 DownPlus', '休眠', '关机']) {
    await button(page, action).click()
    const dialog = page.getByRole('dialog')
    await expect(dialog).toContainText('退出或重新启动 DownPlus 后授权失效。')
    await dialog.getByRole('button', { name: '取消', exact: true }).click()
  }
  expect(called('ArmAftercare')).toEqual([])
  await button(page, '打开文件夹').click()
  await button(page, '取消完成动作').click()
  await expect(page.getByText('已取消完成动作')).toBeVisible()
  await button(page, '关机').click()
  await button(page, '仅授权这一次').click()
  await expect(button(page, '关机')).toHaveAttribute('aria-pressed', 'true')
  expect(called('ArmAftercare')).toEqual([['folder', false], ['shutdown', true]])
  await button(page, '全部任务').click()
  state.deadline = Date.now() + 30_000
  const countdown = page.getByRole('dialog', { name: '全部下载已完成' })
  await expect(countdown).toContainText('关机')
  await expect(countdown).toContainText(/将在 \d+ 秒后执行/)
  await expect.poll(() => called('AftercareStatus')).toContainEqual([state.deadline])
  await countdown.getByRole('button', { name: '取消完成动作' }).click()
  await expect(countdown).toHaveCount(0)
  expect(called('CancelAftercare')).toHaveLength(2)
  expect(state.action).toBe('')
})
