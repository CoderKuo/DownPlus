/// <reference types="node" />
import { readFileSync } from 'node:fs'
import { expect, test, type Page } from '@playwright/test'
import { choose, openApp } from './fixture'

const button = (page: Page, name: string) => page.getByRole('button', { name, exact: true })
const pairURL = 'http://127.0.0.1:32100/#ABCDEFGHIJKLMNOPQRSTUVWXYZ'
const network = { id: 'test-nic', name: 'LAN', address: '192.168.1.4' }
const file = { id: 'send-id', label: '原始文件.txt', size: 24 }
const directory = { id: 'receive-id', label: 'D:\\inbox', size: 0 }

async function openHandoff(page: Page, options: { offline?: boolean; failed?: boolean } = {}) {
  const { calls } = await openApp(page)
  let active = false, paired = false
  function status() {
    if (!active) return { active: false }
    return { active, address: '127.0.0.1:32100', expiresAt: Date.now() + 600_000,
      file: file.label, directory: directory.label, size: file.size,
      ...(paired ? { peer: '127.0.0.2', sent: true, received: '手机图片.jpg' } : { pairURL }) }
  }
  await page.exposeFunction('mockHandoff', (name: string, ...args: unknown[]) => {
    calls.push([name, ...args])
    switch (name) {
      case 'HandoffNetworks': return options.offline ? [] : [network]
      case 'HandoffStatus': return status()
      case 'HandoffPick': return args[0] ? directory : file
      case 'HandoffStart': {
        if (options.failed) throw new Error('private-diagnostic')
        active = true
        return status()
      }
      case 'HandoffStop': active = false; return
      default: throw new Error('unexpected method')
    }
  })
  await page.evaluate(() => {
    type Invoke = (name: string, ...args: unknown[]) => Promise<unknown>
    const runtime = window as typeof window & { invoke: Invoke; mockHandoff: Invoke }
    const invoke = runtime.invoke
    runtime.invoke = (name, ...args) => name.startsWith('Handoff') ? runtime.mockHandoff(name, ...args) : invoke(name, ...args)
  })
  await button(page, '工具箱').click()
  await button(page, '手机快传').click()
  await expect(page.getByRole('heading', { name: '手机快传' })).toBeVisible()
  await expect(page.getByText('未开启快传')).toBeVisible()
  return {
    calls: (name: string) => calls.filter(([op]) => name === op).map(([, ...args]) => args),
    pair: () => { paired = true },
  }
}

test('快传默认关闭，手动授权后只传选择 ID，配对后移除二维码并可随时停止', async ({ page }) => {
  const mock = await openHandoff(page)
  const start = button(page, '开启快传（10 分钟）')
  const qr = page.getByRole('img', { name: '手机配对二维码' })
  await expect(page.getByText(/同一可信局域网.*未加密/)).toBeVisible()
  await expect(start).toBeDisabled()
  await expect(qr).toHaveCount(0)
  await button(page, '选择共享文件').click()
  await button(page, '选择接收目录').click()
  await expect(start).toBeDisabled()
  await choose(page.getByLabel('私网网卡'), `${network.name} · ${network.address}`)
  expect(mock.calls('HandoffStart')).toEqual([])
  await start.click()
  await expect(qr).toBeVisible()
  await expect(qr.locator('path')).toHaveAttribute('d', /^M/)
  expect(await page.content()).not.toContain(pairURL)
  expect(mock.calls('HandoffStart')).toEqual([[network.id, file.id, directory.id]])
  await button(page, '分享中心').click()
  await expect(button(page, '创建分享口令')).toBeVisible()
  await expect(qr).toHaveCount(0)
  await button(page, '手机快传').click()
  await expect(qr).toBeVisible()
  expect(mock.calls('HandoffStart')).toHaveLength(1)
  expect(mock.calls('HandoffStop')).toHaveLength(0)
  mock.pair()
  await expect(page.getByText('手机已连接')).toBeVisible()
  await expect(qr).toHaveCount(0)
  await expect(page.getByText('已保存：手机图片.jpg')).toBeVisible()
  await button(page, '停止快传').click()
  await expect(page.getByText('快传已停止')).toBeVisible()
  expect(mock.calls('HandoffStop')).toEqual([[]])
  await expect(start).toBeDisabled()
  await expect(page.getByLabel('私网网卡')).toHaveText('选择与手机同网段的网卡')
})

test('没有私网时不监听，刷新后可以仅授权接收，失败信息不包含底层诊断', async ({ page }) => {
  const options = { offline: true, failed: true }
  const mock = await openHandoff(page, options)
  await expect(page.getByText(/未找到可用的私网/)).toBeVisible()
  await expect(page.getByLabel('私网网卡')).toBeDisabled()
  options.offline = false
  await button(page, '刷新网卡').click()
  await choose(page.getByLabel('私网网卡'), `${network.name} · ${network.address}`)
  await button(page, '选择共享文件').click()
  await button(page, '取消共享文件').click()
  await button(page, '选择接收目录').click()
  await button(page, '开启快传（10 分钟）').click()
  await expect(page.getByRole('alert')).toContainText('无法开启快传')
  await expect(page.locator('body')).not.toContainText('private-diagnostic')
  expect(mock.calls('HandoffStart')).toEqual([[network.id, '', directory.id]])
})

test('手机页：配对后清除片段，浏览器直接下载并上传单个文件', async ({ page }) => {
  // No real LAN requests: serve the embedded page and all transfer replies via routes.
  const html = readFileSync(new URL('../../internal/handoff/phone.html', import.meta.url), 'utf8')
  const requests: string[] = []
  await page.route('http://192.168.123.123:32100/', route => route.fulfill({ contentType: 'text/html; charset=utf-8', body: html }))
  await page.route('**/pair', route => {
    requests.push(route.request().headers().authorization ?? '')
    return route.fulfill({ json: { key: 'phone-key', seconds: 60, name: 'file.txt', size: 3, receive: true, max: 10 } })
  })
  await page.route('**/download', route => {
    requests.push(route.request().postData() ?? '')
    return route.fulfill({ body: 'abc', contentType: 'application/octet-stream', headers: { 'Content-Disposition': 'attachment; filename="file.txt"' } })
  })
  await page.route('**/upload', route => {
    const headers = route.request().headers()
    requests.push(headers.authorization ?? '', decodeURIComponent(headers['x-handoff-name'] ?? ''), route.request().postData() ?? '')
    return route.fulfill({ status: 201 })
  })
  await page.goto('http://192.168.123.123:32100/#one-use')
  await expect(page.getByRole('heading', { name: '手机快传' })).toBeVisible()
  await expect(page.getByText(/已连接/)).toBeVisible()
  expect(new URL(page.url()).hash).toBe('')
  const downloading = page.waitForEvent('download')
  await button(page, '下载文件').click()
  expect((await downloading).suggestedFilename()).toBe('file.txt')
  const upload = button(page, '发送到电脑')
  await page.locator('#file').setInputFiles({ name: 'large.txt', mimeType: 'text/plain', buffer: Buffer.alloc(11) })
  await expect(upload).toBeDisabled()
  await page.locator('#file').setInputFiles({ name: '手机.txt', mimeType: 'text/plain', buffer: Buffer.from('xyz') })
  await upload.click()
  await expect(page.getByText('电脑已保存文件。')).toBeVisible()
  await expect(upload).toBeDisabled()
  expect(requests).toEqual(['Bearer one-use', 'key=phone-key', 'Bearer phone-key', '手机.txt', 'xyz'])
})

test('手机中断上传后可重试，到期清除界面和表单授权', async ({ page }) => {
  const html = readFileSync(new URL('../../internal/handoff/phone.html', import.meta.url), 'utf8')
  await page.clock.install()
  await page.route('http://127.0.0.1:32100/', route => route.fulfill({ contentType: 'text/html; charset=utf-8', body: html }))
  await page.route('**/pair', route => route.fulfill({ json: { key: 'phone-key', seconds: 60, name: 'file.txt', size: 3, receive: true, max: 10 } }))
  let release!: () => void
  const hold = new Promise<void>(done => { release = done })
  await page.route('**/upload', async route => { await hold; await route.abort().catch(() => {}) })
  await page.goto('http://127.0.0.1:32100/#one-use')
  await page.locator('#file').setInputFiles({ name: 'test.txt', mimeType: 'text/plain', buffer: Buffer.from('xyz') })
  const submit = button(page, '发送到电脑')
  await submit.click()
  await button(page, '取消发送').click()
  release()
  await expect(page.locator('#result')).toContainText('已取消发送')
  await expect(submit).toBeEnabled()
  await page.clock.fastForward(61000)
  await expect(submit).toBeHidden()
  await expect(page.locator('#key')).toHaveValue('')
  await expect(page.locator('#file')).toHaveValue('')
})
