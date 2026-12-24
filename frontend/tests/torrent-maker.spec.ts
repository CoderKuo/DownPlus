import { expect, test, type Page } from '@playwright/test'
import type { MakerStatus } from '../src/features/torrent-maker/bridge'
import { openApp, watchMotion } from './fixture'

const button = (page: Page, name: string) => page.getByRole('button', { name, exact: true })
const file = { id: 'file-token', name: '新建任务 {0}.iso', directory: false }
const folder = { id: 'folder-token', name: 'photos', directory: true }
const idle: MakerStatus = {
  id: '', name: '', directory: false, phase: 'idle', files: 0, size: 0, done: 0, pieceLength: 0,
  pieces: 0, output: '', hash: '', magnet: '', uploaded: 0, peers: 0,
}
const hashing: MakerStatus = { ...idle, ...folder, phase: 'hashing', files: 7, size: 8 * 1024 ** 2,
  done: 3 * 1024 ** 2, pieceLength: 256 * 1024, pieces: 32 }
const hash = '0123456789abcdef0123456789abcdef01234567'
const saved: MakerStatus = { ...hashing, phase: 'done', done: hashing.size, output: 'photos.torrent', hash,
  magnet: `magnet:?xt=urn:btih:${hash}&dn=photos&tr=udp%3A%2F%2Fexample.org%3A1234` }

async function openMaker(page: Page, initial = idle, failRead = false) {
  const { calls } = await openApp(page)
  const state = { job: initial, cancel: '', fail: new Set(failRead ? ['Status'] : []), lostReply: false,
    pending: undefined as Promise<MakerStatus> | undefined, copied: '' }
  await page.exposeFunction('makerCall', (op: string, ...args: unknown[]) => {
    calls.push([op, ...args])
    if (state.fail.has(op)) throw new Error('private-diagnostic')
    switch (op) {
      case 'Status': return state.pending ?? state.job
      case 'Pick': return state.cancel === op ? null : args[0] ? folder : file
      case 'Start':
        if (state.cancel === op) return null
        state.job = { ...idle, ...(args[0] === folder.id ? folder : file), phase: 'scanning' }
        if (state.lostReply) throw new Error('private-diagnostic')
        return state.job
      case 'Stop':
        state.job = { ...state.job, phase: state.job.phase === 'seeding' ? 'done' : 'cancelled' }
        return state.job
      case 'Copy': state.copied = String(args[0]); return
      default: throw new Error('Unexpected method')
    }
  })
  await page.evaluate(() => {
    type Invoke = (method: string, ...args: unknown[]) => Promise<unknown>
    const runtime = window as typeof window & { invoke: Invoke; makerCall: Invoke }
    const invoke = runtime.invoke
    runtime.invoke = (name, ...args) => name.startsWith('TorrentMaker') ?
      runtime.makerCall(name.slice('TorrentMaker'.length), ...args) : invoke(name, ...args)
    Object.defineProperty(navigator, 'clipboard', { value: { writeText: (value: string) => runtime.makerCall('Copy', value) } })
  })
  await button(page, '工具箱').click()
  expect(calls.filter(([op]) => op === 'Status')).toHaveLength(0)
  await button(page, '制作种子').click()
  return { state, calls: (op: string) => calls.filter(([name]) => op === name).map(([, ...args]) => args) }
}

async function checkFit(page: Page) {
  const overflow = await page.locator('.tool-nav, .tool-scroll').evaluateAll(elements =>
    elements.map(el => [el.scrollWidth - el.clientWidth, el.scrollHeight - el.clientHeight]))
  expect(overflow).toEqual([[0, 0], [0, 0]])
}

test('制作种子：小窗口中英文切换保留选择，取消另存为不消耗令牌，默认不做种且空 Tracker 可用', async ({ page }) => {
  await page.setViewportSize({ width: 900, height: 600 })
  await page.clock.install()
  const mock = await openMaker(page)
  await expect(button(page, '开始制作')).toBeDisabled()
  await expect(page.getByRole('switch', { name: '制成后立即做种' })).not.toBeChecked()
  await expect(page.getByText(/含隐藏文件.*不支持链接.*私人文件/)).toBeVisible()
  await expect(page.getByText(/公开 Tracker 地址/)).toBeVisible()
  await expect(page.getByText(/自动分片/)).toBeVisible()
  await checkFit(page)
  await page.clock.fastForward(4000)
  expect(mock.calls('Status')).toEqual([[]])
  await button(page, '选择文件').click()
  await expect(page.getByText(file.name)).toBeVisible()
  mock.state.cancel = 'Pick'
  await button(page, '选择文件夹').click()
  await expect(button(page, '开始制作')).toBeEnabled()
  expect(mock.calls('Pick')).toEqual([[false], [true]])
  await page.evaluate(() => window.dispatchEvent(new CustomEvent('downplus:locale', { detail: 'en-US' })))
  await expect(page.getByRole('region', { name: 'Create torrent' })).toBeVisible()
  await expect(page.getByText(file.name)).toBeVisible()
  await expect(page.getByLabel('Trackers')).toHaveAccessibleDescription(/Leave blank to use DHT/)
  await checkFit(page)
  for (const width of [1060, 1180]) {
    await page.setViewportSize({ width, height: 760 })
    await checkFit(page)
  }
  mock.state.cancel = 'Start'
  const start = button(page, 'Create and save')
  await start.click()
  await expect(start).toBeEnabled()
  await expect(page.getByText(file.name)).toBeVisible()
  mock.state.cancel = ''
  await start.click()
  await expect(page.getByText('Scanning files…')).toBeVisible()
  expect(mock.calls('Start')).toEqual([[file.id, '', false], [file.id, '', false]])
  await expect(page.getByRole('progressbar')).toHaveCount(0)
  await button(page, 'Cancel creation').click()
  await expect(page.getByText('Creation canceled')).toBeVisible()
  expect(mock.calls('Stop')).toEqual([[file.id]])
  await button(page, 'Create another').click()
  await expect(start).toBeDisabled()
  await expect(page.getByText(file.name)).toHaveCount(0)
})

test('Tracker 按非空行和 UTF-8 字节限制校验，禁止凭据、片段、无端口 UDP', async ({ page }) => {
  const mock = await openMaker(page)
  await button(page, '选择文件').click()
  const trackers = page.getByLabel('Tracker 地址')
  const start = button(page, '开始制作')
  for (const invalid of ['ftp://example.org', 'udp://example.org/a', 'udp://example.org:0',
    'https://a:b@example.org', 'https://@example.org', 'https://example.org/a#']) {
    await trackers.fill(`https://example.org\n\n${invalid}`)
    await expect(start).toBeDisabled()
    await expect(page.getByRole('alert')).toContainText('第 3 行')
  }
  await trackers.fill(`http://example.org/${'字'.repeat(1400)}`)
  await expect(page.getByRole('alert')).toContainText('4096 字节')
  await trackers.fill(`http://example.org/${'字'.repeat(1200)}\n`.repeat(5))
  await expect(page.getByRole('alert')).toContainText('16 KiB')
  const valid = Array.from({ length: 32 }, (_, i) => `https://example.org/${i}`).join('\n\n')
  await trackers.fill(`${valid}\nhttp://example.org`)
  await expect(page.getByRole('alert')).toContainText('32 个')
  await expect(start).toBeDisabled()
  await trackers.fill(valid)
  await expect(start).toBeEnabled()
  expect(mock.calls('Start')).toEqual([])
})

test('文件夹自动分片，显示真实哈希字节和做种统计，离开后恢复，可复制磁力并停止做种', async ({ page }) => {
  await page.clock.install()
  const mock = await openMaker(page)
  const addresses = 'https://example.org/announce\nudp://example.org:1234'
  await button(page, '选择文件夹').click()
  await page.getByLabel('Tracker 地址').fill(addresses)
  await page.getByRole('switch', { name: '制成后立即做种' }).click()
  await button(page, '开始制作').click()
  await expect(page.getByText('正在扫描文件…')).toBeVisible()
  expect(mock.calls('Start')).toEqual([[folder.id, addresses, true]])
  mock.state.job = hashing
  await page.clock.fastForward(1000)
  await expect(page.getByRole('progressbar', { name: '哈希进度' })).toHaveAttribute('aria-valuenow', '37.5')
  await expect(page.getByText('已哈希 3 MB / 8 MB')).toBeVisible()
  await expect(page.getByText('37.5%')).toBeVisible()
  await expect(page.locator('.maker-stats dd')).toHaveText(['7', '8 MB', '256 KB', '32'])
  await expect(button(page, '选择文件')).toHaveCount(0)
  await checkFit(page)
  await button(page, '全部任务').click()
  const reads = mock.calls('Status').length
  await page.clock.fastForward(4000)
  expect(mock.calls('Status')).toHaveLength(reads)
  expect(mock.calls('Stop')).toEqual([])
  mock.state.job = { ...saved, phase: 'seeding', uploaded: 2048, peers: 2 }
  await page.setViewportSize({ width: 900, height: 600 })
  await button(page, '工具箱').click()
  await button(page, '制作种子').click()
  await expect(page.getByText(saved.output)).toBeVisible()
  await expect(page.getByText(hash)).toBeVisible()
  await expect(page.getByLabel('磁力链接', { exact: true })).toHaveValue(saved.magnet)
  await expect(button(page, '重新制作')).toHaveCount(0)
  await expect(page.getByText('累计上传 2 KB')).toBeVisible()
  mock.state.job = { ...mock.state.job, peers: 5 }
  await page.clock.fastForward(1000)
  await expect(page.getByText('连接数 5')).toBeVisible()
  await checkFit(page)
  await button(page, '复制磁力链接').click()
  await expect(page.getByText('已复制磁力链接。')).toBeVisible()
  expect(mock.state.copied).toBe(saved.magnet)
  await button(page, '停止做种').click()
  await expect(page.getByText('制作完成')).toBeVisible()
  await expect(page.getByText(hash)).toBeVisible()
  expect(mock.calls('Stop')).toEqual([[folder.id]])
  const finalReads = mock.calls('Status').length
  await page.clock.fastForward(4000)
  expect(mock.calls('Status')).toHaveLength(finalReads)
  await button(page, '重新制作').click()
  await expect(button(page, '开始制作')).toBeDisabled()
  await expect(page.getByRole('switch')).not.toBeChecked()
  await expect(page.getByLabel('Tracker 地址')).toHaveValue('')
})

test('桥接异常不回显诊断；开始回执丢失时重读状态，轮询失败后恢复并显示变更原因', async ({ page }) => {
  const mock = await openMaker(page, idle, true)
  const alert = page.getByRole('alert')
  await expect(alert).toContainText('无法读取制作状态')
  await expect(button(page, '开始制作')).toHaveCount(0)
  mock.state.fail.delete('Status')
  await button(page, '重试').click()
  mock.state.fail.add('Pick')
  await button(page, '选择文件').click()
  await expect(alert).toContainText('无法读取所选内容')
  await expect(alert).not.toContainText('private-diagnostic')
  mock.state.fail.delete('Pick')
  await button(page, '选择文件夹').click()
  mock.state.fail.add('Start')
  await button(page, '开始制作').click()
  await expect(alert).toContainText('无法开始制作')
  mock.state.fail.delete('Start')
  mock.state.lostReply = true
  mock.state.fail.add('Status')
  await button(page, '开始制作').click()
  await expect(alert).toContainText('无法确认制作状态')
  await expect(button(page, '开始制作')).toBeDisabled()
  mock.state.fail.delete('Status')
  await button(page, '重试').click()
  await expect(page.getByText('正在扫描文件…')).toBeVisible()
  expect(mock.calls('Start')).toHaveLength(2)
  mock.state.fail.add('Status')
  await expect(alert).toContainText('无法更新制作状态')
  mock.state.fail.clear()
  mock.state.job = { ...hashing, phase: 'failed', issue: 'changed' }
  await expect(alert).toContainText('源文件发生了变化')
  await expect(page.locator('body')).not.toContainText('private-diagnostic')
  await expect(button(page, '复制磁力链接')).toHaveCount(0)
  await button(page, '重新制作').click()
  await expect(button(page, '开始制作')).toBeDisabled()
})

test('取消失败可重试；较晚返回的旧进度不会覆盖取消结果', async ({ page }) => {
  const mock = await openMaker(page, hashing)
  let release!: (job: MakerStatus) => void
  mock.state.pending = new Promise(resolve => { release = resolve })
  mock.state.fail.add('Stop')
  await button(page, '取消制作').click()
  await expect(page.getByRole('alert')).toContainText('未能确认已停止')
  mock.state.fail.clear()
  await expect.poll(() => mock.calls('Status').length).toBeGreaterThan(1)
  await button(page, '取消制作').click()
  await expect(page.getByText('已取消制作')).toBeVisible()
  release(hashing)
  await page.evaluate(() => new Promise<void>(resolve => requestAnimationFrame(() => resolve())))
  await expect(button(page, '重新制作')).toBeVisible()
  await expect(page.getByRole('progressbar')).toHaveCount(0)
})

test('做种失败仍可查看已保存的种子；剪贴板失效时可手动复制', async ({ page }) => {
  const mock = await openMaker(page, { ...saved, issue: 'seed' })
  await expect(page.getByRole('alert')).toContainText('种子已保存，但做种失败')
  await expect(button(page, '停止做种')).toHaveCount(0)
  mock.state.fail.add('Copy')
  await button(page, '复制磁力链接').click()
  await expect(page.getByText(/手动复制磁力链接/)).toBeVisible()
  await expect(page.getByLabel('磁力链接', { exact: true })).toHaveValue(saved.magnet)
  await expect(page.locator('body')).not.toContainText('private-diagnostic')
  await expect(button(page, '重新制作')).toBeEnabled()
})

for (const reducedMotion of ['no-preference', 'reduce'] as const) {
  test(`制种反馈：完成后只播放一次，更新连接数、停止做种和重新打开不重播 (${reducedMotion})`, async ({ page }) => {
    await page.emulateMedia({ reducedMotion })
    await page.clock.install()
    const mock = await openMaker(page, hashing)
    const motion = await watchMotion(page, '.maker-source > svg, .maker-result')
    await expect(page.getByRole('progressbar')).toHaveAttribute('aria-valuenow', '37.5')
    mock.state.job = { ...hashing, done: hashing.size / 2 }
    await page.clock.fastForward(1000)
    await expect(page.getByRole('progressbar')).toHaveAttribute('aria-valuenow', '50')
    expect(await motion.jsonValue()).toEqual([])

    mock.state.job = { ...saved, phase: 'seeding', peers: 1 }
    await page.clock.fastForward(1000)
    await expect(page.getByLabel('磁力链接', { exact: true })).toHaveValue(saved.magnet)
    const played = await motion.jsonValue()
    expect(played.map(item => item.duration)).toEqual(reducedMotion === 'reduce' ? [] : [220, 200])
    await button(page, '复制磁力链接').click()
    expect(mock.state.copied).toBe(saved.magnet)
    const notice = page.locator('.notice')
    await expect(notice).toHaveCSS('animation-name', reducedMotion === 'reduce' ? 'none' : 'notice-in')
    await button(page, '关闭提示').click()
    await expect(notice).toHaveCount(0)

    mock.state.job = { ...mock.state.job, peers: 3, uploaded: 4096 }
    await page.clock.fastForward(1000)
    await expect(page.getByText('连接数 3')).toBeVisible()
    await button(page, '停止做种').click()
    await expect(page.getByText('制作完成')).toBeVisible()
    await button(page, '全部任务').click()
    await button(page, '工具箱').click()
    await button(page, '制作种子').click()
    await expect(page.getByText(saved.hash)).toBeVisible()
    expect(await motion.jsonValue()).toEqual(played)
  })
}
