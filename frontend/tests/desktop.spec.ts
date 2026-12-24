import { test, expect, type Page } from '@playwright/test'
import { base, openApp } from './fixture'

const button = (page: Page, name: string) => page.getByRole('button', { name, exact: true })

test('命令面板可搜索任务和工具，通知中心只记录状态变化，队列用已知大小估算', async ({ page }) => {
  const running = { ...base, status: 'downloading' as const, speed: 1024 ** 2 }
  const pending = { ...base, id: 'b', name: 'waiting.zip', status: 'queued' as const, total: -1 }
  const { emit } = await openApp(page, [running, pending])
  await expect(page.locator('.queue-estimate')).toHaveAttribute('title', /大小未知/)
  await emit({ sequence: 2, tasks: [{ ...pending, revision: 2, total: base.total }], removed: [], globalSpeedLimit: 0 })
  await expect(page.locator('.queue-estimate')).toHaveText(/预计完成\d\d:\d\d/)
  await page.keyboard.press('Control+k')
  const input = page.getByRole('combobox', { name: '搜索命令和任务' })
  await expect(input).toBeFocused()
  await input.fill('文件维护')
  await input.press('Enter')
  await expect(page.locator('.filecare')).toBeVisible()
  await button(page, '命令面板').click()
  await input.fill('notes')
  await input.press('Enter')
  await expect(page.locator('.detail')).toContainText(base.name)
  await emit({ sequence: 3, tasks: [{ ...running, revision: 2, status: 'completed' }], removed: [], globalSpeedLimit: 0 })
  await expect(button(page, '通知中心')).toHaveAttribute('data-unread', 'true')
  await button(page, '通知中心').click()
  await expect(page.getByRole('dialog')).toContainText(base.name)
  await button(page, '全部标为已读').click()
  await button(page, '清空通知').click()
  await expect(page.getByRole('dialog')).toContainText('暂无通知')
})

test('标签页保留设置草稿，侧栏固定、隐藏和快捷键持久化', async ({ page }) => {
  await page.setViewportSize({ width: 900, height: 600 })
  await openApp(page, [base])
  await button(page, '多标签页').click()
  await page.locator('.sidebar').getByRole('button', { name: '设置', exact: true }).click()
  await page.getByLabel('默认下载目录').fill('D:\\draft')
  const tabs = page.getByRole('group', { name: '工作区标签页' })
  await tabs.getByRole('button', { name: '下载管理' }).click()
  await expect(page.locator('.task-row')).toBeVisible()
  await tabs.getByRole('button', { name: '设置', exact: true }).click()
  await expect(page.getByLabel('默认下载目录')).toHaveValue('D:\\draft')
  await button(page, '自定义快捷键').click()
  const binding = page.getByRole('dialog').getByRole('button', { name: '命令面板', exact: true })
  await binding.press('Control+f')
  await expect(page.getByRole('alert')).toContainText('已被其他操作使用')
  await binding.press('Control+g')
  await expect(binding).toHaveText('Ctrl+G')
  await page.keyboard.press('Escape')
  await button(page, '自定义侧栏').click()
  await button(page, '固定 工具箱').click()
  await page.getByRole('checkbox', { name: '云服务' }).uncheck()
  await page.keyboard.press('Escape')
  await page.reload()
  await expect(page.locator('.desk-pins')).toContainText('工具箱')
  await expect(button(page, '云服务')).toHaveCount(0)
  await page.keyboard.press('Control+g')
  await expect(page.getByRole('dialog', { name: '命令面板' })).toBeVisible()
})

test('最小窗口切换五种语言时搜索框、工具栏和状态栏保持可用', async ({ page }) => {
  await page.setViewportSize({ width: 900, height: 600 })
  await openApp(page, [{ ...base, status: 'downloading', speed: 1024 ** 2 }])
  await button(page, '多标签页').click()
  for (const locale of ['zh-CN', 'en-US', 'zh-TW', 'ja-JP', 'ko-KR']) {
    await page.evaluate(detail => window.dispatchEvent(new CustomEvent('downplus:locale', { detail })), locale)
    await expect(page.locator('html')).toHaveAttribute('lang', locale)
    await expect(page.locator('.task-row').first()).toBeInViewport()
    const issues = await page.evaluate(() => {
      const selectors = ['.titlebar', '.statusbar', '.list-toolbar', '.personal-views', '.desk-tabs']
      const overflow = selectors.filter(selector => {
        const el = document.querySelector(selector)!
        return el.scrollWidth > el.clientWidth + 1
      })
      const search = document.querySelector('.search')!.getBoundingClientRect()
      const tools = document.querySelector('.desk-actions')!.getBoundingClientRect()
      if (search.right > tools.left) overflow.push('search')
      return overflow
    })
    expect(issues, locale).toEqual([])
  }
})
