import { expect, test, type Page } from '@playwright/test'
import { encodeInvitation } from '../src/features/lan/invitation'
import { choose, openApp } from './fixture'

const button = (page: Page, name: string) => page.getByRole('button', { name, exact: true })
const nic = { id: 'lan-1', name: 'Office', address: '192.168.4.5' }
const candidate = { address: '192.168.4.2:31888', fingerprint: 'a7'.repeat(32) }
const ticket = { ...candidate, token: '3f'.repeat(32) }
const local = { address: '192.168.4.5:40002', fingerprint: '9f'.repeat(32), token: '36'.repeat(32) }
const denied = { sendFiles: false, receiveFiles: false, sync: false, readLibrary: false, taskHandoff: false, text: false }
const peer = { name: '<b>下载统计</b>', fingerprint: candidate.fingerprint, pairedAt: 1700000000000, grants: denied }

async function setup(page: Page) {
  const { calls } = await openApp(page)
  const mock = {
    state: 'idle', devices: [] as (typeof peer)[], failStart: false,
    candidates: Promise.resolve([candidate]),
  }
  await page.exposeFunction('mockLAN', (method: string, ...args: unknown[]) => {
    calls.push([method, ...args])
    switch (method) {
      case 'LANNetworks': return [nic]
      case 'LANDevices': return mock.devices
      case 'LANStatus':
        if (!['pending', 'approved', 'listening'].includes(mock.state)) return { state: mock.state }
        return { state: mock.state, networkID: nic.id, expiresAt: Date.now() + 120_000, id: 'attempt', address: local.address,
          ...(mock.state === 'listening' ? {} : { name: peer.name, fingerprint: peer.fingerprint, sas: '012345' }) }
      case 'LANStart':
        if (mock.failStart) throw new Error(`bridge-private-error ${local.token}`)
        mock.state = 'listening'; return local
      case 'LANDiscover': return mock.candidates
      case 'LANStopDiscovery': case 'LANAnnounce': case 'LANExchangeStop': case 'writeText': return
      case 'LANPair': mock.state = 'pending'; return
      case 'LANApprove':
        if (args[1] !== '012345') { mock.state = 'rejected'; throw new Error(`bridge-private-error ${local.token}`) }
        mock.state = 'approved'; return
      case 'LANReject': mock.state = 'rejected'; return
      case 'LANSetGrants': mock.devices = [{ ...peer, grants: args[1] as typeof denied }]; return
      case 'LANRevoke': mock.devices = []; return
      case 'LANStop': mock.state = 'idle'; return
      default: throw new Error('unexpected LAN method')
    }
  })
  await page.evaluate(() => {
    type Invoke = (method: string, ...args: unknown[]) => Promise<unknown>
    const host = window as typeof window & { invoke: Invoke; mockLAN: Invoke }
    const invoke = host.invoke
    host.invoke = (method, ...args) => method.startsWith('LAN') ? host.mockLAN(method, ...args) : invoke(method, ...args)
    Object.defineProperty(navigator, 'clipboard', { value: {
      writeText: (value: string) => host.mockLAN('writeText', value), readText: () => host.mockLAN('readText'),
    } })
  })
  await button(page, '工具箱').click()
  expect(calls.some(([op]) => op.startsWith('LAN'))).toBe(false)
  await button(page, '电脑互传').click()
  const network = page.getByRole('combobox', { name: '私网网卡' })
  await expect(network).toBeEnabled()
  await expect(button(page, '创建一次性邀请')).toBeDisabled()
  await expect(button(page, '发现附近电脑')).toBeDisabled()
  await expect(button(page, '收发工作区')).toBeDisabled()
  await choose(network, 'Office · 192.168.4.5')
  expect(calls.filter(([op]) => op.startsWith('LAN') && !['LANNetworks', 'LANStatus', 'LANDevices'].includes(op))).toEqual([])
  return { mock, calls }
}

test('电脑互传：手动邀请与逐端确认，配对不授权，显式保存和二次撤销', async ({ page }) => {
  const { mock, calls } = await setup(page)
  await button(page, '创建一次性邀请').click()
  await expect(page.getByRole('timer')).toHaveText(/0[12]:\d{2}/)
  expect(calls).toContainEqual(['LANStart', nic.id])
  expect(calls.some(([op]) => op === 'LANAnnounce' || op === 'writeText')).toBe(false)
  const qr = page.getByRole('img', { name: '一次性邀请二维码' })
  await expect(qr).toHaveCount(0)
  await button(page, '显示二维码').click()
  await expect(qr).toBeVisible()
  await button(page, '复制邀请').click()
  await expect(page.getByText(/邀请已复制/)).toBeVisible()
  expect(calls).toContainEqual(['writeText', encodeInvitation(local)])
  expect(await page.content()).not.toContain(local.token)
  expect(await page.content()).not.toContain(encodeInvitation(local))
  await button(page, '播报一次').click()
  await expect(page.getByText(/已播报/)).toBeVisible()
  expect(calls).toContainEqual(['LANAnnounce'])
  mock.state = 'pending'
  await expect(page.getByText('012345')).toBeVisible()
  await expect(qr).toHaveCount(0)
  await expect(button(page, '复制邀请')).toHaveCount(0)
  const code = page.getByLabel('对方电脑上的六位核对码')
  const approve = button(page, '批准配对')
  await expect(code).toHaveValue('')
  await code.fill('01234')
  await expect(approve).toBeDisabled()
  await code.fill('012345')
  expect(calls.some(([op]) => op === 'LANApprove')).toBe(false)
  await approve.press('Enter')
  await expect(page.getByText(/已批准，等待对方确认/)).toBeVisible()
  expect(calls).toContainEqual(['LANApprove', 'attempt', '012345'])
  await expect(button(page, '收发工作区')).toBeDisabled()
  mock.devices = [peer]; mock.state = 'paired'
  await expect(page.getByText(peer.name, { exact: true })).toBeVisible()
  await expect(page.getByText(peer.fingerprint, { exact: true })).toBeVisible()
  await expect(button(page, '收发工作区')).toBeEnabled()
  const permissions = page.getByRole('group', { name: '授予对方的权限' })
  await expect(permissions.getByRole('button', { pressed: false })).toHaveCount(6)
  await expect(button(page, '保存授权')).toBeDisabled()
  await button(page, '向本机发送文件').press('Space')
  await button(page, '互传文本').click()
  expect(calls.some(([op]) => op === 'LANSetGrants' || op === 'readText' || op.startsWith('LANExchange'))).toBe(false)
  await button(page, '保存授权').click()
  await expect(permissions.getByRole('button', { pressed: true })).toHaveCount(2)
  await expect.poll(() => calls.filter(([op]) => op === 'LANSetGrants')).toEqual([
    ['LANSetGrants', peer.fingerprint, { ...denied, sendFiles: true, text: true }],
  ])
  await button(page, '撤销配对').click()
  await expect(page.getByRole('dialog')).toContainText(peer.fingerprint)
  await button(page, '取消').click()
  expect(calls.some(([op]) => op === 'LANRevoke')).toBe(false)
  await button(page, '撤销配对').click()
  await button(page, '确认撤销').click()
  await expect(page.getByText('暂无已配对电脑。')).toBeVisible()
  await expect(button(page, '收发工作区')).toBeDisabled()
  expect(calls).toContainEqual(['LANRevoke', peer.fingerprint])
  await button(page, '停止收发').click()
  await expect(page.getByText('收发已停止。')).toBeVisible()
  expect(calls).toContainEqual(['LANExchangeStop'])
})

test('发现仅列候选，可主动停止；精确匹配邀请后仍需请求且可拒绝', async ({ page }) => {
  const { mock, calls } = await setup(page)
  let finish!: (value: (typeof candidate)[]) => void
  mock.candidates = new Promise(resolve => { finish = resolve })
  await button(page, '发现附近电脑').click()
  await expect(button(page, '创建一次性邀请')).toBeDisabled()
  await button(page, '停止发现').click()
  await expect(button(page, '发现附近电脑')).toBeEnabled()
  expect(calls).toContainEqual(['LANStopDiscovery'])
  finish([candidate])
  mock.candidates = Promise.resolve([candidate])
  await button(page, '发现附近电脑').click()
  const result = page.getByRole('button', { name: /192\.168\.4\.2:31888/ })
  await result.click()
  await expect(result).toHaveAttribute('aria-pressed', 'true')
  expect(calls).toContainEqual(['LANDiscover', nic.id])
  const join = button(page, '请求配对')
  const paste = page.getByLabel('粘贴一次性邀请')
  await expect(join).toBeDisabled()
  for (const text of ['invalid', encodeInvitation({ ...ticket, address: '192.168.4.2:31889' }),
    encodeInvitation({ ...ticket, fingerprint: local.fingerprint })]) {
    await paste.fill(text)
    await expect(page.getByText(/邀请无效/)).toBeVisible()
    await expect(join).toBeDisabled()
  }
  await paste.evaluate((node, value) => {
    const data = new DataTransfer()
    data.setData('text/plain', value)
    node.dispatchEvent(new ClipboardEvent('paste', { bubbles: true, cancelable: true, clipboardData: data }))
  }, encodeInvitation(ticket))
  await expect(join).toBeEnabled()
  await expect(paste).toHaveValue('')
  expect(calls.some(([op]) => op === 'LANPair' || op === 'readText')).toBe(false)
  expect(await page.content()).not.toContain(encodeInvitation(ticket))
  await join.click()
  await button(page, '拒绝配对').click()
  await expect(page.getByText(/配对被拒绝/)).toBeVisible()
  expect(calls).toContainEqual(['LANPair', nic.id, ticket])
  expect(calls).toContainEqual(['LANReject', 'attempt'])
  await paste.fill(encodeInvitation(ticket))
  await join.click()
  await page.getByLabel('对方电脑上的六位核对码').fill('112233')
  await button(page, '批准配对').click()
  await expect(page.getByText(/配对被拒绝/)).toBeVisible()
  expect(calls).toContainEqual(['LANApprove', 'attempt', '112233'])
  expect(await page.content()).not.toContain('bridge-private-error')
  expect(calls.some(([op]) => op === 'LANSetGrants')).toBe(false)
})

test('异常脱敏、过期重试与手动停止，英文窄窗不溢出', async ({ page }) => {
  await page.setViewportSize({ width: 860, height: 630 })
  const { mock, calls } = await setup(page)
  mock.failStart = true
  const start = button(page, '创建一次性邀请')
  await start.click()
  await expect(page.getByText(/无法确认操作结果/)).toBeVisible()
  expect(await page.content()).not.toContain('bridge-private-error')
  expect(await page.content()).not.toContain(local.token)
  mock.failStart = false
  await button(page, '刷新网卡').click()
  await start.click()
  await expect(button(page, '复制邀请')).toBeVisible()
  mock.state = 'expired'
  await expect(page.getByText(/邀请已过期，请重新创建/)).toBeVisible()
  await expect(button(page, '复制邀请')).toHaveCount(0)
  await start.click()
  await button(page, '停止配对').click()
  await expect(start).toBeEnabled()
  expect(calls).toContainEqual(['LANStop'])
  await page.evaluate(() => window.dispatchEvent(new CustomEvent('downplus:locale', { detail: 'en-US' })))
  await expect(button(page, 'Create one-time invitation')).toBeVisible()
  const region = page.getByRole('region', { name: 'PC transfer', exact: true })
  await expect(region).not.toContainText(/\p{Script=Han}/u)
  expect(await region.evaluate(el => el.scrollWidth <= el.clientWidth + 1)).toBe(true)
})
