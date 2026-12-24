import { expect, test, type Page } from '@playwright/test'
import { base, choose, openApp } from './fixture'
import type { Resolution } from '../src/services/resolve'

const button = (page: Page, name: string) => page.getByRole('button', { name, exact: true })
const url = (page: Page) => page.getByLabel('下载地址', { exact: true })
const hash = 'af'.repeat(20)
const torrent = `torrent://${hash}`

// 保留 fixture 的真实调用记录与服务校验，只为每个页面提供其专属解析结果。
async function mockResolution(page: Page, result: Resolution, selected = '') {
  await page.evaluate(({ result, selected }) => {
    const bridge = window as typeof window & { invoke: (method: string, ...args: unknown[]) => Promise<unknown> }
    bridge.invoke = new Proxy(bridge.invoke, {
      async apply(invoke, receiver, args) {
        const original = await Reflect.apply(invoke, receiver, args)
        if (args[0] === 'PickTorrent') return selected
        if (args[0] === 'Resolve') return result
        return original
      },
    })
  }, { result, selected })
}

test('桌面预填不自动解析或创建；文件大小、镜像、HTTP/3 与定时优先级', async ({ page }) => {
  const { calls } = await openApp(page)
  await mockResolution(page, { kind: 'http', name: '手册.pdf', size: 4096 })
  await page.evaluate(detail => window.dispatchEvent(new CustomEvent('desktop:input', { detail })), base.url)
  await expect(url(page)).toHaveValue(base.url)
  expect(calls.some(([key]) => ['Resolve', 'Create', 'CreateBatch'].includes(key))).toBe(false)
  await button(page, '解析链接').click()
  await expect(page.getByRole('region', { name: '解析结果' })).toContainText('4 KB')
  await expect(page.getByLabel('文件名')).toHaveAttribute('placeholder', '手册.pdf')
  await page.getByRole('radio', { name: '定时下载' }).check()
  await choose(page.getByLabel('任务优先级'), '高')
  await button(page, '定时下载').click()
  await expect(page.getByRole('alert')).toContainText('未来')
  const time = '2099-03-06T12:15'
  await page.getByRole('combobox', { name: '下载时间（本地时间）' }).fill(time)
  const startAt = await page.evaluate(time => new Date(time).getTime(), time)
  await page.getByRole('button', { name: /高级选项/ }).click()
  await page.getByLabel('使用 HTTP/3').check()
  const mirror = 'https://mirror.example.org/notes.pdf'
  await page.getByLabel(/备用镜像/).fill(`http://mirror.example.org/a`)
  await button(page, '定时下载').click()
  await expect(page.getByRole('alert')).toContainText('HTTPS 镜像')
  await page.getByLabel(/备用镜像/).fill(`${mirror}\n${mirror}`)
  await button(page, '定时下载').click()
  await expect(page.getByRole('dialog')).toHaveCount(0)
  expect(calls.filter(([key]) => key === 'Create')).toEqual([['Create', expect.objectContaining({
    url: base.url, name: '手册.pdf', startAt, priority: 1, mirrors: [mirror], http3: true,
  })]])
})

test('SFTP 先保存密码，失败不创建；任务中只有用户名、指纹和等待策略', async ({ page }) => {
  const errors: Record<string, string> = { SetPassword: '凭据保存失败' }
  const { calls } = await openApp(page, [], errors)
  await button(page, '新建任务').click()
  await url(page).fill('ftps://files.example.org/one')
  await page.getByLabel('用户名').fill('old')
  await page.getByLabel('密码（可选）').fill('mock-only')
  const raw = 'sftp://files.example.org/report.txt'
  await url(page).fill(raw)
  await expect(page.getByLabel('密码（可选）')).toHaveValue('')
  await expect(page.getByLabel('用户名')).toHaveValue('')
  await page.getByLabel('用户名').fill('guest')
  await page.getByLabel('密码（可选）').fill('test-only')
  const hostKey = `SHA256:${'A'.repeat(43)}`
  await page.getByLabel('主机指纹（可选）').fill(hostKey)
  await page.getByRole('radio', { name: '加入等待' }).check()
  await button(page, '加入等待').click()
  await expect(page.getByRole('alert')).toContainText('凭据保存失败')
  expect(calls.some(([name]) => name.startsWith('Create'))).toBe(false)
  delete errors.SetPassword
  await button(page, '加入等待').click()
  await expect(page.getByRole('dialog')).toHaveCount(0)
  expect(calls.slice(-2)).toEqual([['SetPassword', raw, 'guest', 'test-only'], ['Create', {
    url: raw, name: '', directory: base.directory, expectedSHA256: '', expectedSHA512: '', policy: 'smart',
    username: 'guest', hostKey, startPaused: true,
  }]])
})

test('导入本地种子后检查选择树、文件优先级、做种目标和上传上限', async ({ page }) => {
  await page.setViewportSize({ width: 900, height: 600 })
  const { calls } = await openApp(page)
  await mockResolution(page, {
    kind: 'bt', name: '示例', size: 4096,
    torrent: { hash, name: '示例', peers: [], trackers: [], pieces: 1, completedPieces: 0, seeds: 0, leeches: 0, files: [
      { index: 0, path: '文档/a.txt', downloaded: 0, size: 1024, priority: 2 },
      { index: 1, path: '文档/b.txt', downloaded: 0, size: 3072, priority: 2 },
    ] },
  }, torrent)
  await button(page, '新建任务').click()
  await button(page, '导入种子').click()
  await expect(url(page)).toHaveValue(torrent)
  await page.getByRole('checkbox', { name: '选择目录 文档' }).uncheck()
  await button(page, '立即下载').click()
  await expect(page.getByRole('alert')).toContainText('至少选择')
  await page.getByRole('checkbox', { name: '下载 文档/b.txt' }).check()
  await expect(page.getByRole('combobox', { name: '文件优先级 文档/a.txt' })).toBeDisabled()
  await choose(page.getByLabel('文件优先级 文档/b.txt'), '高')
  await page.getByLabel('下载完成后做种').check()
  await page.getByLabel('目标分享率').fill('1.5')
  await page.getByLabel('上传限速', { exact: true }).fill('0.5')
  await button(page, '立即下载').click()
  await expect(page.getByRole('dialog')).toHaveCount(0)
  expect(calls.filter(([name]) => ['Resolve', 'PickTorrent', 'Create'].includes(name))).toEqual([
    ['PickTorrent'], ['Resolve', torrent], ['Create', expect.objectContaining({
      url: torrent, selectedFiles: [1], filePriorities: { 1: 3 }, seed: true, seedRatio: 1.5, uploadLimit: 524288,
    })],
  ])
})

test('Metalink 必须先核对所有镜像，保留各文件的摘要并整批提交', async ({ page }) => {
  const { calls } = await openApp(page)
  const mirror = 'https://mirror.example.org/data'
  const inputs = ['a', 'b'].map(id => ({
    url: `https://files.example.org/${id}`, name: `${id}.bin`, directory: '', expectedSHA256: id.repeat(64),
    expectedSHA512: '', policy: 'smart' as const, mirrors: [`${mirror}/${id}`],
  }))
  await mockResolution(page, { kind: 'links', name: '', size: -1, inputs })
  await button(page, '新建任务').click()
  await url(page).fill('https://example.org/list.meta4')
  await expect(button(page, '立即下载')).toBeDisabled()
  await button(page, '解析链接').click()
  await expect(page.getByRole('region', { name: '解析结果' })).toContainText(`${mirror}/b`)
  await expect(button(page, '立即下载（2）')).toBeDisabled()
  await page.getByLabel(/已核对并确认/).check()
  await url(page).fill('https://example.org/second.meta4')
  await expect(button(page, '立即下载')).toBeDisabled()
  await button(page, '解析链接').click()
  await expect(page.getByLabel(/已核对并确认/)).not.toBeChecked()
  expect(calls.some(([name]) => name.startsWith('Create'))).toBe(false)
  await page.getByLabel(/已核对并确认/).check()
  await button(page, '立即下载（2）').click()
  await expect(page.getByRole('dialog')).toHaveCount(0)
  expect(calls.filter(([name]) => name.startsWith('Create'))).toEqual([['CreateBatch', inputs.map(input => ({ ...input, directory: base.directory }))]])
})

test('音视频使用原清单和所选格式，插件使用所选直链和原地址', async ({ page }) => {
  const { calls } = await openApp(page)
  const manifest = 'https://example.org/video.m3u8'
  await mockResolution(page, { kind: 'media', name: '课程.mp4', size: -1, formats: [
    { id: 'low', quality: '720p', extension: 'mp4' },
    { id: 'high', quality: '1080p', extension: 'ts', audio: '中文', subtitle: '英文' },
  ] })
  await button(page, '新建任务').click()
  await url(page).fill(manifest)
  await button(page, '解析链接').click()
  await choose(page.getByLabel('清晰度与格式'), /^1080p · TS/)
  await expect(page.getByLabel('文件名')).toHaveAttribute('placeholder', '课程.ts')
  await button(page, '立即下载').click()
  await expect(page.getByRole('dialog')).toHaveCount(0)
  expect(calls.at(-1)).toEqual(['Create', expect.objectContaining({
    url: manifest, name: '课程.ts', mediaFormat: 'high', mediaAudio: '中文', mediaSubtitle: '英文',
  })])
  const original = 'https://example.org/watch'
  const asset = 'https://cdn.example.org/music.mp3'
  await mockResolution(page, { kind: 'plugin', pluginId: 'demo', name: '音乐', size: -1, formats: [
    { id: '0', url: `${asset}?v=l`, quality: '普通', extension: 'mp3' },
    { id: '1', url: asset, quality: '高品质', extension: 'mp3', size: 2048 },
  ] })
  await button(page, '新建任务').click()
  await url(page).fill(original)
  await button(page, '解析链接').click()
  await choose(page.getByLabel('插件资源'), /^高品质 · MP3/)
  await expect(page.getByRole('region', { name: '解析结果' })).toContainText('cdn.example.org')
  await button(page, '立即下载').click()
  await expect(page.getByRole('dialog')).toHaveCount(0)
  expect(calls.at(-1)).toEqual(['Create', expect.objectContaining({ url: asset, pluginId: 'demo', sourceUrl: original, name: '音乐.mp3' })])
})
