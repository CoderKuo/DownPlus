import { expect, test, type Page } from '@playwright/test'
import { base, choose, openApp, openOptions } from './fixture'

const button = (page: Page, name: string) => page.getByRole('button', { name, exact: true })
const switchTo = (page: Page, locale: 'zh-CN' | 'en-US') => page.evaluate(detail => {
  window.dispatchEvent(new CustomEvent('downplus:locale', { detail }))
}, locale)

test('语言设置：保存后切换，可原地切回中文，不丢失目录草稿', async ({ page }) => {
  await page.setViewportSize({ width: 900, height: 600 })
  const { calls } = await openApp(page)
  await button(page, '设置').click()
  const initialLists = calls.filter(([method]) => method === 'List').length
  const folder = 'D:\\任务\\设置'
  await page.getByLabel('默认下载目录').fill(folder)
  await choose(page.getByLabel('界面语言'), 'English (US)')
  await expect(page.locator('html')).toHaveAttribute('lang', 'zh-CN')
  await button(page, '保存设置').click()
  await expect(page.locator('html')).toHaveAttribute('lang', 'en-US')
  await expect(page.getByRole('heading', { name: 'Settings', exact: true })).toBeVisible()
  await expect(page.getByLabel('Interface language')).toHaveText('English (US)')
  await expect(page.getByLabel('Default download folder')).toHaveValue(folder)
  await expect(button(page, 'Save settings')).toBeDisabled()
  expect(calls.filter(([method]) => method === 'SaveSettings')).toEqual([
    ['SaveSettings', expect.objectContaining({ locale: 'en-US', directory: folder })],
  ])
  await page.getByLabel('Default download folder').fill('D:\\未保存')
  await switchTo(page, 'zh-CN')
  await expect(page.getByLabel('默认下载目录')).toHaveValue('D:\\未保存')
  await expect(page.getByLabel('界面语言')).toHaveText('English (US)')
  await choose(page.getByLabel('界面语言'), '简体中文')
  await button(page, '保存设置').click()
  await expect(button(page, '保存设置')).toBeDisabled()
  await expect(page.locator('html')).toHaveAttribute('lang', 'zh-CN')
  expect(calls.filter(([name]) => name === 'List')).toHaveLength(initialLists)
})

for (const [locale, name, settings, language, save, folder, all] of [
  ['zh-TW', '繁體中文', '設定', '介面語言', '儲存設定', '預設下載目錄', '全部任務'],
  ['ja-JP', '日本語', '設定', '表示言語', '設定を保存', '既定の保存先', 'すべてのタスク'],
  ['ko-KR', '한국어', '설정', '표시 언어', '설정 저장', '기본 다운로드 폴더', '모든 작업'],
] as const) {
  test(`语言设置 ${locale}：保存、重启恢复及热切换保留草稿`, async ({ page }) => {
    const { calls } = await openApp(page)
    await button(page, '设置').click()
    await choose(page.getByLabel('界面语言'), name)
    await expect(page.locator('html')).toHaveAttribute('lang', 'zh-CN')
    await button(page, '保存设置').click()
    await expect(page.locator('html')).toHaveAttribute('lang', locale)
    await expect(button(page, save)).toBeDisabled()
    const saved = calls.find(([method]) => method === 'SaveSettings')?.[1]
    expect(saved).toMatchObject({ locale })
    // A fresh webview requests the last committed settings from the desktop.
    await page.reload()
    await expect(page.locator('html')).toHaveAttribute('lang', locale)
    await expect(button(page, all)).toBeVisible()
    await button(page, settings).click()
    await expect(page.getByLabel(language)).toHaveText(name)
    await page.getByLabel(folder).fill('D:\\未保存')
    await switchTo(page, 'zh-CN')
    await expect(page.getByLabel('默认下载目录')).toHaveValue('D:\\未保存')
    await expect(page.getByLabel('界面语言')).toHaveText(name)
  })
}

test('列表与详情：切换时保留选区、用户文件名和网址，操作标识不变', async ({ page }) => {
  const task = { ...base, name: '新建任务', url: 'https://example.org/设置?item=已暂停' }
  const { calls } = await openApp(page, [task])
  await page.getByRole('checkbox', { name: '选择：新建任务' }).check()
  await switchTo(page, 'en-US')
  await expect(button(page, 'All tasks')).toBeVisible()
  await expect(page.getByRole('checkbox', { name: 'Select: 新建任务' })).toBeChecked()
  await expect(page.getByRole('list', { name: 'Task list' })).toContainText('Paused')
  await expect(page.getByText('1 task', { exact: true })).toBeVisible()
  await button(page, 'Clear selection').click()
  await button(page, 'View details: 新建任务').click()
  const panel = page.getByRole('complementary', { name: 'Task details' })
  await expect(panel.getByText(task.name, { exact: true })).toBeVisible()
  await expect(panel.getByText(task.url, { exact: true })).toBeVisible()
  await switchTo(page, 'zh-CN')
  await expect(page.getByRole('complementary', { name: '任务详情' })).toContainText(task.url)
  await switchTo(page, 'en-US')
  await panel.getByRole('button', { name: 'Resume download', exact: true }).click()
  await expect.poll(() => calls.filter(([method]) => method === 'Resume')).toEqual([['Resume', task.id]])
})

test('打开弹框时切换语言保留链接、名称、优先级和焦点，用户文本不作为模板解释', async ({ page }) => {
  const { calls } = await openApp(page)
  await button(page, '新建任务').click()
  const dialog = page.getByRole('dialog')
  const url = 'https://example.org/新建任务?x=设置'
  const name = '已暂停_{{0}}_$t(设置).pdf'
  await dialog.getByLabel('下载地址', { exact: true }).fill(url)
  await choose(dialog.getByLabel('任务优先级'), '高')
  await dialog.getByRole('button', { name: /高级选项/ }).click()
  await choose(dialog.getByLabel('最大连接数'), '最多 64 个')
  await dialog.getByLabel('文件名', { exact: true }).fill(name)
  await switchTo(page, 'en-US')
  await expect(dialog.getByLabel('File name', { exact: true })).toBeFocused()
  await expect(dialog.getByLabel('Download URL', { exact: true })).toHaveValue(url)
  await expect(dialog.getByLabel('File name', { exact: true })).toHaveValue(name)
  await expect(dialog.getByLabel('Task priority')).toHaveText('High')
  await expect(dialog.getByLabel('Max connections')).toHaveText('Up to 64')
  await expect(dialog.getByLabel('Max connections')).toHaveAccessibleDescription(/at least 256 MiB/)
  await openOptions(dialog.getByRole('combobox', { name: 'Max connections' }))
  await expect(dialog.getByRole('option', { name: 'Up to 64', selected: true, exact: true })).toHaveCount(1)
  await page.keyboard.press('Escape')
  await dialog.getByRole('button', { name: 'Download now', exact: true }).click()
  await expect.poll(() => calls.filter(([method]) => method === 'Create')).toEqual([
    ['Create', expect.objectContaining({ name, url, priority: 1, maxConnections: 64, policy: 'smart' })],
  ])
})
