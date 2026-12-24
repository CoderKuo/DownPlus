import { expect, test, type Locator, type Page } from '@playwright/test'
import { base, openApp, watchMotion } from './fixture'

const button = (page: Page, name: string) => page.getByRole('button', { name, exact: true })

async function aligned(group: Locator) {
  const mark = group.locator('.selection-line:visible, .selection-plate:visible')
  await expect(mark).toHaveCount(1)
  await expect(mark).toHaveCSS('pointer-events', 'none')
  await expect(mark).toHaveCSS('transform', 'none')
  const errors = await mark.evaluate(node => {
    const owner = node.parentElement!
    if (!owner.matches('[aria-current], [aria-selected=true], [aria-pressed=true]')) return ['wrong button']
    const button = owner.getBoundingClientRect(), rect = node.getBoundingClientRect()
    return [rect.left - button.left, rect.right - button.right, rect.bottom - button.bottom,
      rect.height - (node.classList.contains('selection-line') ? 2 : button.height)].filter(delta => Math.abs(delta) > .5)
  })
  expect(errors).toEqual([])
}

test('工具箱：连续切换后选中线归位，语言和窗口改变时跟随按钮，跨行就地显现', async ({ page }) => {
  await page.emulateMedia({ reducedMotion: 'no-preference' })
  await openApp(page)
  const motion = await watchMotion(page, '.selection-line')
  await button(page, '工具箱').click()
  const nav = page.locator('.tool-nav')
  await aligned(nav)
  expect(await motion.jsonValue()).toEqual([])
  const tools = nav.getByRole('button')
  await tools.evaluateAll(async buttons => {
    for (const index of [1, 2, 1, 0]) {
      (buttons[index] as HTMLButtonElement).click()
      await Promise.resolve()
    }
  })
  await expect(tools.first()).toHaveAttribute('aria-current', 'page')
  await aligned(nav)
  const slides = await motion.jsonValue()
  expect(slides).toHaveLength(4)
  expect(slides[0]).toEqual({ start: expect.stringContaining('translate'), duration: 200 })

  await page.setViewportSize({ width: 900, height: 600 })
  await page.evaluate(() => window.dispatchEvent(new CustomEvent('downplus:locale', { detail: 'en-US' })))
  await expect(tools.first()).toHaveText('Statistics')
  await aligned(nav)
  // The minimum desktop width can still fit one row with a narrow system font.
  // Exercise a smaller CSS viewport as well, as with increased display scaling.
  await page.setViewportSize({ width: 740, height: 600 })
  const nextRow = await tools.evaluateAll(nodes => nodes.findIndex(node => node.getBoundingClientRect().top > nodes[0]!.getBoundingClientRect().top + 5))
  expect(nextRow).toBeGreaterThan(0)
  await tools.nth(nextRow).click()
  await expect(tools.nth(nextRow)).toHaveAttribute('aria-current', 'page')
  expect((await motion.jsonValue()).at(-1)).toEqual({ start: expect.stringContaining('scaleX'), duration: 150 })
  await aligned(nav)
  await page.setViewportSize({ width: 1280, height: 760 })
  await aligned(nav)
  await page.evaluate(() => window.dispatchEvent(new CustomEvent('downplus:locale', { detail: 'zh-CN' })))
  await expect(tools.first()).toHaveText('下载统计')
  await aligned(nav)
  expect(await motion.jsonValue()).toHaveLength(5)
})

for (const reducedMotion of ['no-preference', 'reduce'] as const) {
  const animate = reducedMotion === 'no-preference'
  test(`设置滚动和详情键盘分页即时生效，选中线不拦截焦点 (${reducedMotion})`, async ({ page }) => {
    await page.emulateMedia({ reducedMotion })
    await openApp(page, [base])
    const motion = await watchMotion(page, '.selection-line')
    await button(page, '设置').click()
    await button(page, '下载与网络').click()
    await expect(button(page, '下载与网络')).toHaveAttribute('aria-current', 'location')
    await page.locator('.settings-scroll').evaluate(node => { node.scrollTop = node.scrollHeight })
    await expect(button(page, '高级与关于')).toHaveAttribute('aria-current', 'location')
    await aligned(page.locator('.setting-nav'))
    expect((await motion.jsonValue()).length > 0).toBe(animate)

    await button(page, '全部任务').click()
    await button(page, `查看详情：${base.name}`).click()
    const tabs = page.getByRole('tablist')
    await tabs.getByRole('tab', { name: '基本信息' }).press('ArrowRight')
    await expect(tabs.getByRole('tab', { name: '速度', selected: true })).toBeFocused()
    await page.keyboard.press('End')
    await expect(tabs.getByRole('tab', { name: '日志', selected: true })).toBeFocused()
    await page.keyboard.press('Home')
    await expect(tabs.getByRole('tab', { name: '基本信息', selected: true })).toBeFocused()
    await aligned(tabs)
    expect((await motion.jsonValue()).length).toBe(animate ? 5 : 0)
  })

  test(`分类收起后子项立即退出 Tab 顺序，主题和密度底板跟随横竖布局 (${reducedMotion})`, async ({ page }) => {
    await page.emulateMedia({ reducedMotion })
    await openApp(page, [base])
    const toggle = button(page, '资源分类'), items = page.locator('#resource-categories')
    await expect(items).toHaveCSS('height', '0px')
    await expect(items).toHaveCSS('transition-property', animate ? /grid-template-rows/ : 'none')
    await toggle.press('Space')
    await expect(toggle).toHaveAttribute('aria-expanded', 'true')
    await page.keyboard.press('Tab')
    await expect(button(page, '视频')).toBeFocused()
    await page.keyboard.press('Shift+Tab')
    await page.keyboard.press('Enter')
    await expect(items).toHaveJSProperty('inert', true)
    await items.locator('button').first().evaluate(el => (el as HTMLButtonElement).focus())
    await expect(toggle).toBeFocused()
    await page.keyboard.press('Tab')
    await expect(button(page, '工具箱')).toBeFocused()
    await expect(items).toHaveCSS('height', '0px')

    const motion = await watchMotion(page, '.selection-plate')
    await button(page, '深色').click()
    await aligned(page.locator('.theme-switch'))
    await button(page, '折叠侧栏').click()
    await button(page, '浅色').click()
    await aligned(page.locator('.theme-switch'))
    await button(page, '紧凑视图').click()
    await expect(page.getByRole('listitem')).toHaveCSS('height', '40px')
    await aligned(page.locator('.density'))
    await button(page, '工具箱').click()
    await button(page, '外观与布局').click()
    await button(page, '标准视图').click()
    await aligned(page.locator('.appearance-panel .segmented'))
    expect(await motion.jsonValue()).toHaveLength(animate ? 4 : 0)
  })

  test(`按压与收藏不改变点击范围，下载进度和速度更新不重播动效 (${reducedMotion})`, async ({ page }) => {
    await page.emulateMedia({ reducedMotion })
    const active = { ...base, status: 'downloading' as const }
    const { emit, calls } = await openApp(page, [active])
    const minimise = button(page, '最小化')
    await expect(page.locator('.titlebar')).toHaveCSS('--wails-draggable', 'drag')
    await expect(minimise).toHaveCSS('--wails-draggable', 'no-drag')
    await minimise.hover()
    await page.mouse.down()
    await expect(minimise.locator('svg')).toHaveCSS('scale', 'none')
    await page.mouse.up()
    await expect.poll(() => calls.some(([name]) => name === 'Minimise')).toBe(true)

    const star = page.locator('.personal-star'), icon = star.locator('svg')
    const rect = await star.boundingBox()
    await star.hover()
    await page.mouse.down()
    await expect(icon).toHaveCSS('scale', animate ? '0.9' : 'none')
    expect(await star.boundingBox()).toEqual(rect)
    await page.mouse.up()
    await expect(star).toHaveAttribute('aria-pressed', 'true')
    await expect(icon).toHaveCSS('scale', animate ? '1.1' : 'none')
    await expect(page.locator('.detail')).toHaveCount(0)
    const row = page.getByRole('listitem')
    const initial = await row.boundingBox()
    for (const revision of [2, 3, 4]) {
      const task = { ...active, revision, speed: 1024 * revision, downloaded: (revision + 4) * 1024 ** 2 }
      await emit({ sequence: revision, globalSpeedLimit: 0, tasks: [task], removed: [] })
      await expect(row.getByRole('progressbar')).toHaveAttribute('aria-valuenow', String((revision + 4) * 10))
      await expect(page.locator('.statusbar strong').first()).toHaveText(`${revision} KB/s`)
      expect(await row.boundingBox()).toEqual(initial)
      expect(await page.locator('.personal-star svg, .statusbar strong, .task-row .task-speed, [role=listitem]')
        .evaluateAll(nodes => nodes.some(el => el.getAnimations().length))).toBe(false)
    }
  })
}
