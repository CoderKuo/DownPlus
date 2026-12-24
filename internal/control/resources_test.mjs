import { createRequire } from 'node:module'
import { readFileSync, readdirSync } from 'node:fs'
import { resolve } from 'node:path'
import { strict as assert } from 'node:assert'
const require = createRequire(import.meta.url)
const { chromium, expect } = require('../../frontend/node_modules/@playwright/test')
const [origin, profile] = process.argv.slice(2)
assert.match(origin, /^http:\/\/127\.0\.0\.1:\d+$/)
assert.equal(readdirSync(profile).length, 0)
const token = readFileSync(0, 'utf8')
const root = resolve('../../integrations/browser')
const context = await chromium.launchPersistentContext(profile, {
  executablePath:chromium.executablePath(), headless:true, locale:'zh-CN',
  args:[`--disable-extensions-except=${root}`, `--load-extension=${root}`,
    '--disable-background-networking', '--host-resolver-rules=MAP * ~NOTFOUND, EXCLUDE 127.0.0.1'],
})
context.setDefaultTimeout(6000)
const fixture = origin+'/fixture'
const base = 'http://files.example.org/releases/'
const page = context.pages()[0] ?? await context.newPage()
const calls = [], errors = []
let rejected = 422
let release
const gate = new Promise(resolve => { release = resolve })
try {
  context.on('weberror', e => errors.push(e.error().message))
  await context.route('**/*', async route => {
    const r = route.request()
    if (r.url().startsWith('chrome-extension://')) return route.continue()
    if (r.url() === fixture) return route.fulfill({contentType:'text/html', body:`<!doctype html><meta charset="utf-8">
      <base href="${base}">
      <a href="alpha.zip#private" data-size="0">private label</a><a href="alpha.zip">duplicate</a>
      <a href="rejected.zip" data-file-size="1.5 MiB">ZIP</a>
      <a href="http://mirror.example.org/beta.ZIP" data-size-bytes="104857600">large</a>
      <a href="https://cdn.example.org/file" download="notes.pdf">file</a>
      <a href="guide.PDF" data-filesize="-5">unknown</a>
      <a href="page.html">not a download</a><a href="#same" download>same page</a>
      <a href="image.png?signature=private">signed</a><a href="book.pdf?x=1" download>query</a>
      <a href="http://example.org/token/private/a.zip">token</a><a href="url;session=private/file.zip">session</a>
      <a href="https://user:private@example.org/file.zip">credentials</a>
      <a href="http://localhost/local.zip">local</a><a href="http://127.0.0.1/local.zip">loopback</a>
      <a href="ftp://example.org/file.pdf" download>ftp</a><a href="data:,file" download>data</a>
      <a href="stream.m3u8" download>playlist</a><a href="stream.mpd" download>manifest</a>
      <a hidden href="private.mp4">hidden</a><a style="visibility:hidden" href="private2.mp4">private</a>
      <aside aria-hidden="true"><a href="private3.mp4">hidden</a></aside>
      <a style="opacity:0" href="private4.mp4">private</a><video preload="none" src="${origin}/movie.mp4"></video>
      <iframe srcdoc="<a href='nested.zip'>frame</a>"></iframe>`})
    if (r.url() !== 'http://127.0.0.1:17890/api/browser') {
      errors.push('unexpected network request')
      return route.abort()
    }
    const {url} = r.postDataJSON()
    const headers = r.headers()
    if (r.method() !== 'POST' || headers.cookie || headers.referer || !headers.origin?.startsWith('chrome-extension://') ||
        r.postData() !== JSON.stringify({url})) errors.push('unexpected request headers or body')
    calls.push({url, at:performance.now()})
    if (url === base+'rejected.zip') return rejected ? route.fulfill({status:rejected}) : route.abort()
    if (url === base+'0.zip') { await gate; return route.fulfill({status:422}) }
    const response = await route.fetch({url:origin+'/api/browser', maxRedirects:0})
    return route.fulfill({response})
  })
  await page.goto(fixture)
  const worker = context.serviceWorkers()[0] ?? await context.waitForEvent('serviceworker')
  const manifest = await worker.evaluate(() => chrome.runtime.getManifest())
  assert.deepEqual(manifest.host_permissions, ['http://127.0.0.1/*'])
  assert.deepEqual(manifest.permissions.sort(), ['activeTab','contextMenus','scripting'])
  // Playwright does not drive native Chrome menus. Invoke the actual registered
  // handler on a permitted loopback tab; executeScript, popup and messages are real.
  async function openPicker() {
    await page.bringToFront()
    const opened = context.waitForEvent('page', {predicate:p=>p.url().includes('/resources.html#')})
    await worker.evaluate(async url => {
      const [tab] = await chrome.tabs.query({active:true, url})
      if (!tab || !chrome.contextMenus.onClicked.hasListener(handleMenuClick)) throw Error('no active tab or menu handler')
      await handleMenuClick({menuItemId:'page-resources', frameId:0}, tab)
    }, fixture)
    const popup = await opened
    assert.match(popup.url(), /^chrome-extension:\/\/[a-p]{32}\/resources\.html#[a-f0-9-]{36}$/)
    return popup
  }
  const popup = await openPicker()
  const get = id => popup.locator('#'+id)
  const visible = popup.locator('li:visible')
  await expect(visible.locator('strong')).toHaveText(['alpha.zip','rejected.zip','beta.ZIP','file','guide.PDF'])
  await expect(visible.locator('em')).toHaveText(['0 B','1.5 MiB','100.0 MiB','未知','未知'])
  await expect(visible.nth(3)).toContainText('https://cdn.example.org')
  assert.doesNotMatch(await popup.content(), /private|signature|user:|session=/)
  await expect(get('send')).toBeDisabled()
  await get('all').check()
  await get('size').selectOption('unknown')
  await expect(visible).toHaveCount(2)
  await get('type').selectOption('ZIP')
  await expect(get('empty')).toContainText('没有符合')
  await expect(get('send')).toBeDisabled()
  for (const band of ['large','medium','small']) {
    await get('size').selectOption(band)
    await expect(visible).toHaveCount(1)
    await expect(visible.locator('input')).not.toBeChecked()
  }
  await get('size').selectOption('all')
  await expect(visible).toHaveCount(3)
  await get('all').check()
  await get('token').fill('0'.repeat(64))
  assert.equal(calls.length, 0)
  await get('send').click()
  await expect(get('result')).toContainText('未发送 2 项。请检查专用令牌')
  assert.equal(calls.length, 1)
  await get('token').fill(token)
  await get('send').click()
  await expect(get('result')).toContainText('已提交 2 项，失败 1 项')
  await expect(get('token')).toHaveValue('')
  await expect(visible.first().locator('input')).toBeDisabled()
  await expect(visible.last().locator('input')).toBeDisabled()
  assert.deepEqual(calls.slice(1).map(x => x.url), [base+'alpha.zip',base+'rejected.zip','http://mirror.example.org/beta.ZIP'])
  assert.ok(calls[2].at-calls[1].at >= 120 && calls[3].at-calls[2].at >= 120)
  await get('type').selectOption('')
  await visible.nth(3).locator('input').check()
  rejected = 429
  await get('token').fill(token)
  await get('send').click()
  await expect(get('result')).toContainText('未发送 1 项。服务限流')
  rejected = 0
  await get('token').fill(token)
  await get('send').click()
  await expect(get('result')).toContainText('待核对 1 项，未发送 1 项')
  assert.equal(calls.length, 6)
  assert.deepEqual(await popup.evaluate(()=>[localStorage.length,sessionStorage.length]), [0,0])
  await popup.setViewportSize({width:360,height:620})
  assert.ok(await popup.evaluate(()=>document.documentElement.scrollWidth <= innerWidth))
  await popup.reload()
  await expect(get('empty')).toContainText('失效')
  await popup.close()

  await page.setContent('<p>No links</p>')
  const empty = await openPicker()
  await expect(empty.locator('#empty')).toContainText('没有符合条件')
  await expect(empty.locator('#send')).toBeDisabled()
  await empty.close()
  await page.setContent(Array.from({length:101}, (_,i)=>`<a href="${base}${i}.zip">file</a>`).join(' '))
  const limited = await openPicker()
  await expect(limited.locator('li')).toHaveCount(100)
  await expect(limited.locator('#limit')).toBeVisible()
  await limited.locator('#all').check()
  await limited.locator('#token').fill(token)
  await limited.locator('#send').click()
  await expect(limited.locator('#all')).toBeDisabled()
  await limited.locator('#cancel').click()
  release()
  await expect(limited.locator('#result')).toContainText('未发送 99 项。已停止')
  assert.equal(calls.length, 7)
  assert.deepEqual(errors, [])
  console.log('MV3: active-page links, type/size filters, isolated confirmation, partial submission, rate limit, lost reply and cancellation passed')
} finally { release(); await context.close() }
