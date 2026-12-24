/// <reference types="node" />
import { readFileSync } from 'node:fs'
import { expect, test, type Page } from '@playwright/test'
import { base, choose, openApp } from './fixture'

const button = (page: Page, name: string) => page.getByRole('button', { name, exact: true })
const pairURL = 'http://127.0.0.1:32101/#ABCDEFGHIJKLMNOPQRSTUVWXYZ'
const network = { id: 'nic-1', name: 'LAN', address: '192.168.4.5' }

test('手机互联默认关闭，逐项授权并在本机审批每个请求', async ({ page }) => {
  const { calls } = await openApp(page)
  let active = false, scanned = false, approved = false, hasText = false
  let pending: { id: string; kind: string; value?: number; text?: string } | undefined
  const now = Date.now()
  await page.exposeFunction('mockPhone', (name: string, ...args: unknown[]) => {
    calls.push([name, ...args])
    switch (name) {
      case 'DeviceLinkNetworks': return [network]
      case 'DeviceLinkStart': active = true; return
      case 'DeviceLinkStatus': return active ? {
        active, address: '127.0.0.1:32101', expiresAt: now + 300_000, approved, pending, hasText,
        permissions: { tasks: false, clipboard: approved, config: approved, handoff: false },
        ...(scanned ? { peer: '192.168.4.3', code: approved ? '' : 'ABC123' } : { pairURL }),
      } : { active: false }
      case 'DeviceLinkApprove': approved = true; return
      case 'DeviceLinkDecide': pending = undefined; return
      case 'DeviceLinkSend': hasText = true; return
      case 'DeviceLinkStop': active = false; return
      default: throw new Error('unexpected bridge method')
    }
  })
  await page.evaluate(() => {
    type Invoke = (name: string, ...args: unknown[]) => Promise<unknown>
    const host = window as typeof window & { invoke: Invoke; mockPhone: Invoke }
    const invoke = host.invoke
    host.invoke = (name, ...args) => name.startsWith('DeviceLink') ? host.mockPhone(name, ...args) : invoke(name, ...args)
    Object.defineProperty(navigator, 'clipboard', { value: { readText: () => host.mockPhone('readText') } })
  })
  await button(page, '工具箱').click()
  await button(page, '手机互联').click()
  await expect(page.getByText('手机互联未开启')).toBeVisible()
  const start = button(page, '开启手机互联（5 分钟）')
  await expect(start).toBeDisabled()
  await choose(page.getByLabel('私网网卡'), 'LAN · 192.168.4.5')
  expect(calls.some(([op]) => op === 'DeviceLinkStart')).toBe(false)
  await start.click()
  const qr = page.getByRole('img', { name: '手机配对二维码' })
  await expect(qr).toBeVisible()
  expect(await page.content()).not.toContain(pairURL)
  scanned = true
  await expect(page.getByText('ABC123')).toBeVisible()
  await expect(qr).toHaveCount(0)
  const approve = button(page, '代码一致，确认配对')
  await expect(approve).toBeDisabled()
  await button(page, '双向文本剪贴板').click()
  await button(page, '配置同步（仅并发与全局限速）').click()
  await approve.click()
  await expect(page.getByText('手机已配对')).toBeVisible()
  expect(calls).toContainEqual(['DeviceLinkApprove', 'ABC123', { tasks: false, control: false, clipboard: true, config: true, handoff: false }])
  await page.getByLabel('发送到手机').fill('manual text')
  await button(page, '发送文本').click()
  await expect(button(page, '等待手机接收')).toBeDisabled()
  expect(calls).toContainEqual(['DeviceLinkSend', 'manual text'])
  pending = { id: 'a', kind: 'clipboard', text: '<b>text</b>' }
  await expect(page.getByText('<b>text</b>')).toBeVisible()
  expect(calls.some(([op]) => op === 'DeviceLinkDecide')).toBe(false)
  await button(page, '拒绝').click()
  await expect(page.getByText('<b>text</b>')).toHaveCount(0)
  pending = { id: 'b', kind: 'speedLimit', value: 4096 }
  await expect(page.getByText('4096 B/s')).toBeVisible()
  await button(page, '确认并执行').click()
  await button(page, '关闭手机互联').click()
  await expect(start).toBeDisabled()
  expect(calls.filter(([op]) => op === 'DeviceLinkDecide')).toEqual([['DeviceLinkDecide', 'a', false], ['DeviceLinkDecide', 'b', true]])
  expect(calls.some(([op]) => op === 'readText')).toBe(false)
})

test('手机可只读配对，控制权限依赖查看，新建与暂停仍需本机逐条审批', async ({ page }) => {
  const downloading = { ...base, status: 'downloading' as const }
  const { calls, emit } = await openApp(page, [downloading])
  let approved = false
  let pending: Record<string, unknown> | undefined
  const grants = { tasks: true, control: true, handoff: true, clipboard: false, config: false }
  const expiresAt = Date.now() + 300_000
  await page.exposeFunction('phone', (method: string, ...args: unknown[]) => {
    calls.push([method, ...args])
    if (method === 'DeviceLinkStatus') return {
      active: true, address: '127.0.0.1:32101', expiresAt, approved, pending,
      code: approved ? '' : 'ABC123', permissions: approved ? grants : {},
    }
    if (method === 'DeviceLinkApprove') approved = true
    if (method === 'DeviceLinkDecide') pending = undefined
  })
  await page.evaluate(() => {
    type Invoke = (name: string, ...args: unknown[]) => Promise<unknown>
    const host = window as typeof window & { invoke: Invoke; phone: Invoke }
    const invoke = host.invoke
    host.invoke = (name, ...args) => name.startsWith('DeviceLink') ? host.phone(name, ...args) : invoke(name, ...args)
  })
  await button(page, '工具箱').click()
  await button(page, '手机互联').click()
  const view = button(page, '查看任务进度（不含文件名和链接）')
  const control = button(page, '请求暂停或恢复下载')
  const create = button(page, '请求新建下载任务（保持暂停）')
  const approve = button(page, '代码一致，确认配对')
  await expect(control).toBeDisabled()
  await create.click()
  await expect(approve).toBeEnabled()
  await expect(view).toHaveAttribute('aria-pressed', 'false')
  await create.click()
  await view.click()
  await expect(approve).toBeEnabled()
  await expect(control).toHaveAttribute('aria-pressed', 'false')
  await control.click()
  await view.click()
  await expect(control).toBeDisabled()
  await expect(control).toHaveAttribute('aria-pressed', 'false')
  await expect(approve).toBeDisabled()
  await view.click()
  await control.click()
  await create.click()
  await approve.click()
  await expect(page.getByText('手机已配对')).toBeVisible()
  expect(calls).toContainEqual(['DeviceLinkApprove', 'ABC123', grants])
  pending = { id: 'pause', kind: 'pause', taskId: base.id, taskNumber: 7, expiresAt: Date.now() + 60_000 }
  const review = page.getByRole('region', { name: '等待本机确认' })
  await expect(review.getByText('手机任务 #07')).toBeVisible()
  await expect(review.getByText(base.name)).toBeVisible()
  await expect(review.getByText(/秒后过期/)).toBeVisible()
  await expect(button(page, '确认并执行')).toBeEnabled()
  await emit({ sequence: 2, globalSpeedLimit: 0, tasks: [{ ...base, revision: 2 }], removed: [] })
  await expect(button(page, '确认并执行')).toBeDisabled()
  await button(page, '拒绝').click()
  await expect(review).toBeHidden()
  pending = { id: 'create', kind: 'handoff', url: 'https://example.test/archive.zip', expiresAt: Date.now() + 60_000 }
  await expect(review.getByText('https://example.test/archive.zip')).toBeVisible()
  await button(page, '确认新建（保持暂停）').click()
  await expect(review).toBeHidden()
  expect(calls.filter(([op]) => op === 'DeviceLinkDecide')).toEqual([['DeviceLinkDecide', 'pause', false], ['DeviceLinkDecide', 'create', true]])
})

test('内嵌手机页清除配对片段，等待授权，只发送显式操作和临时任务票据', async ({ page }) => {
  const html = readFileSync(new URL('../../internal/devicelink/phone.html', import.meta.url), 'utf8')
  const origin = 'http://127.0.0.1:32101'
  let approved = false, result = '', lists = 0, paused = false
  const operations: unknown[] = []
  await page.setViewportSize({ width: 375, height: 740 })
  await page.route(`${origin}/**`, async route => {
    const req = route.request()
    const path = new URL(req.url()).pathname
    if (path === '/') return route.fulfill({ contentType: 'text/html; charset=utf-8', body: html })
    if (path === '/favicon.ico') return route.fulfill({ status: 404 })
    if (req.method() !== 'POST' || req.headers().origin !== origin) return route.fulfill({ status: 403 })
    const auth = req.headers().authorization
    if (path === '/pair' && auth === 'Bearer ABCDEFGHIJKLMNOPQRSTUVWXYZ') {
      return route.fulfill({ json: { key: 'session-key', code: 'ABC123', seconds: 120 } })
    }
    if (auth !== 'Bearer session-key') return route.fulfill({ status: 403 })
    if (path === '/state') return route.fulfill({ json: { approved, result, permissions: { tasks: true, control: true, config: true, handoff: true } } })
    if (path === '/tasks') {
      lists++
      return route.fulfill({ json: [{ number: 3, downloaded: 35, total: 100, ...(paused
        ? { id: 'resume-ticket', status: 'paused', speed: 0 }
        : { id: 'ticket', status: 'downloading', speed: 2048 }) }] })
    }
    if (path === '/request') {
      operations.push(req.postDataJSON())
      result = 'pending'
      return route.fulfill({ status: 202, json: { pending: true } })
    }
    return route.fulfill({ status: 403 })
  })
  await page.goto(pairURL)
  await expect(page.getByText('ABC123')).toBeVisible()
  expect(new URL(page.url()).hash).toBe('')
  expect(lists).toBe(0)
  approved = true
  await expect(page.getByText(/35%/)).toBeVisible()
  await expect(page.getByText('#03')).toBeVisible()
  await expect(page.getByText(/2 KiB\/s/)).toBeVisible()
  await expect(button(page, '发送到电脑')).toBeHidden()
  await button(page, '暂停').click()
  await expect(page.getByText(/等待电脑确认/)).toBeVisible()
  await expect(button(page, '同步全局限速')).toBeDisabled()
  paused = true
  result = 'done'
  await expect(page.getByText(/已在电脑确认并执行/)).toBeVisible()
  await expect(button(page, '恢复')).toBeEnabled()
  await expect(page.getByText('#03')).toBeVisible()
  await page.locator('#speedLimit').fill('4')
  await button(page, '同步全局限速').click()
  await expect(page.getByText(/等待电脑确认/)).toBeVisible()
  result = 'done'
  await expect(page.getByText(/已在电脑确认并执行/)).toBeVisible()
  await page.locator('#url').fill('https://example.test/file.zip?private=1')
  await button(page, '请求新建下载').click()
  await expect(page.getByText('请检查公开 HTTPS 文件链接。')).toBeVisible()
  await page.locator('#url').fill('https://example.test/file.zip')
  await button(page, '请求新建下载').click()
  await expect(page.getByText(/等待电脑确认/)).toBeVisible()
  await expect(button(page, '恢复')).toBeDisabled()
  result = 'done'
  await expect(page.getByText(/已新建下载任务并保持暂停/)).toBeVisible()
  expect(operations).toEqual([
    { kind: 'pause', ticket: 'ticket' }, { kind: 'speedLimit', value: 4096 },
    { kind: 'handoff', url: 'https://example.test/file.zip' },
  ])
})

test('只读手机自动更新匿名进度，不显示控制和新建入口', async ({ page }) => {
  const html = readFileSync(new URL('../../internal/devicelink/phone.html', import.meta.url), 'utf8')
  let lists = 0
  const calls: string[] = []
  await page.setViewportSize({ width: 320, height: 680 })
  await page.route('http://127.0.0.1:32101/**', route => {
    const path = new URL(route.request().url()).pathname
    if (path === '/') return route.fulfill({ contentType: 'text/html; charset=utf-8', body: html })
    if (path === '/pair') return route.fulfill({ json: { key: 'local-only', code: 'ABC123', seconds: 120 } })
    if (path === '/state') return route.fulfill({ json: { approved: true, result: '', permissions: { tasks: true, control: false } } })
    if (path === '/tasks') {
      lists++
      return route.fulfill({ json: [
        { number: 1, status: 'downloading', downloaded: lists === 1 ? 25 : 50, total: 100, speed: 1024 },
        { number: 2, status: 'paused', downloaded: 5000, total: -1, speed: 0 },
      ] })
    }
    if (path !== '/favicon.ico') calls.push(path)
    return route.fulfill({ status: 404 })
  })
  await page.goto(pairURL)
  await expect(page.getByText('仅可查看，未授权暂停或恢复。')).toBeVisible()
  await expect(page.getByText('25%')).toBeVisible()
  await expect(page.getByText(/未知大小/)).toBeVisible()
  await expect(button(page, '请求新建下载')).toBeHidden()
  await expect(button(page, '暂停')).toBeHidden()
  await expect(button(page, '恢复')).toBeHidden()
  await expect(page.getByText('50%')).toBeVisible({ timeout: 9000 })
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true)
  expect(calls).toEqual([])
})
