import { expect, test, type Page } from '@playwright/test'
import type { Device, Entry, Item, Snapshot } from '../src/features/lan/exchange-model'
import { base, choose, openApp } from './fixture'

const nic = { id: 'eth-1', name: 'Office', address: '192.168.2.4' }
const fingerprint = 'a7'.repeat(32)
const remote = '192.168.2.8:40211'
const grants = { sendFiles: true, receiveFiles: true, sync: true, readLibrary: true, taskHandoff: true, text: true }
const entry = (id: string, path: string, directory = false): Entry => ({ id, path, directory, size: directory ? 0 : 10, sha256: '' })
function offer(kind: Item['kind'], fields: Partial<Item> = {}): Item {
  return { id: `in-${kind}`, kind, state: 'pending', fingerprint, incoming: true, total: 10, done: 0,
    label: 'sample', expiresAt: Date.now() + 450_000, updatedAt: Date.now(), entries: [entry('a', 'sample')], ...fields }
}

async function setup(page: Page, items: Item[] = [], permissions: Partial<Device['grants']> = {}) {
  const { calls } = await openApp(page, [base, { ...base, id: 't2', name: 'active', status: 'downloading' }])
  const device: Device = { fingerprint, name: 'Laptop', pairedAt: Date.now(), grants: { ...grants, ...permissions } }
  const data: Snapshot = { active: false, address: '192.168.2.4:31112', peer: '', fingerprint, networkID: nic.id,
    items, history: [], library: '', quotaMiB: 4096, expiresAt: Date.now() + 1_800_000 }
  const mock = { failure: '', identical: false, preparing: undefined as Promise<void> | undefined }
  await page.exposeFunction('exchangeBridge', (name: string, ...args: unknown[]) => {
    calls.push([name, ...args])
    if (name === mock.failure) throw new Error('do-not-display C:\\private\\failed')
    const item = data.items.find(i => i.id === args[0])
    switch (name) {
      case 'LANNetworks': return [nic]
      case 'LANDevices': return [device]
      case 'LANStatus': return { state: 'idle' }
      case 'LANExchangeStatus': return data
      case 'LANExchangeStart': data.active = true; data.peer = String(args[2]); return
      case 'LANExchangeStop': data.active = false; data.peer = ''; data.library = ''; return
      case 'LANDecideText': case 'LANImportTask': data.items = data.items.filter(i => i !== item); return
      case 'LANSendFiles': return mock.preparing
      case 'LANSendText': case 'LANSendSync': case 'LANSendTask': return
      case 'LANPreview': return { folder: 'C:\\private\\received', conflicts: item?.kind === 'sync' ? ['a'] : [],
        names: { a: 'new.pdf' }, unchanged: mock.identical ? ['a', 'b'] : ['b'] }
      case 'LANAccept':
        if (item) {
          item.state = item.kind === 'task' ? 'review' : 'running'
          if (item.state === 'review') item.label = 'verified.pdf'
        }
        return
      case 'LANAction':
        if (item && (args[1] === 'cancel' || args[1] === 'reject')) {
          data.history.push({ ...item, state: args[1] === 'cancel' ? 'cancelled' : 'rejected' })
          data.items = data.items.filter(i => i !== item)
        } else if (item) item.state = args[1] === 'pause' ? 'paused' : 'running'
        return
      case 'LANShareLibrary': data.library = args[0] ? 'C:\\private\\archive' : ''; return
      case 'LANBrowseLibrary': return { root: 'archive', more: args[0] === 0,
        entries: args[0] === 0 ? [entry('folder', 'dir', true)] : [entry('doc', 'dir/document.pdf')] }
      case 'LANPull': data.items = [offer('library', { label: 'document.pdf' })]; return
      default: throw new Error('unexpected LAN call')
    }
  })
  await page.evaluate(() => {
    type Invoke = (name: string, ...args: unknown[]) => Promise<unknown>
    const host = window as typeof window & { invoke: Invoke; exchangeBridge: Invoke }
    const invoke = host.invoke
    host.invoke = (name, ...args) => name.startsWith('LAN') ? host.exchangeBridge(name, ...args) : invoke(name, ...args)
    Object.defineProperty(navigator, 'clipboard', { value: {
      readText: () => host.exchangeBridge('readText'), writeText: () => host.exchangeBridge('writeText'),
    } })
  })
  for (const name of ['工具箱', '电脑互传', '收发工作区']) await page.getByRole('button', { name, exact: true }).click()
  const view = page.locator('.lx')
  const button = (name: string) => view.getByRole('button', { name, exact: true })
  await expect(button('开启接收')).toBeDisabled()
  await choose(view.getByLabel('本机网卡'), 'Office · 192.168.2.4')
  await expect(button('开启接收')).toBeDisabled()
  await choose(view.getByLabel('对方设备'), /^Laptop · /)
  const connect = async () => {
    await view.getByLabel('对方收发地址').fill(remote)
    await button('连接设备').click()
    await expect(view.getByText('已双向连接')).toBeVisible()
  }
  return { calls, view, button, data, mock, connect }
}

test('手动接收、双向文本和断线：不读剪贴板，只有明确确认才复制', async ({ page }) => {
  const { view, calls, button, data } = await setup(page)
  expect(calls.filter(([op]) => op.startsWith('LANExchange'))).toEqual([['LANExchangeStatus']])
  await view.getByLabel('本次接收额度').fill('65537')
  await expect(button('开启接收')).toBeDisabled()
  await view.getByLabel('本次接收额度').fill('4096')
  await view.getByLabel('对方收发地址').fill('https://example.org')
  await expect(button('连接设备')).toBeDisabled()
  await button('开启接收').click()
  await expect(view.getByText(data.address)).toBeVisible()
  expect(calls).toContainEqual(['LANExchangeStart', nic.id, fingerprint, '', 4096])
  data.peer = remote
  await button('文本').click()
  const text = view.getByLabel('待发送文本')
  await text.fill('中'.repeat(1366))
  await expect(button('发送文本')).toBeDisabled()
  await text.fill('手动输入')
  await button('发送文本').click()
  await expect(text).toHaveValue('')
  expect(calls).toContainEqual(['LANSendText', '手动输入'])
  data.items = [offer('text', { text: '<b>设置</b>' })]
  await expect(view.getByText('<b>设置</b>')).toBeVisible()
  expect(calls.some(([op]) => op === 'LANDecideText')).toBe(false)
  await button('复制到本机').click()
  await expect(view.getByText('<b>设置</b>')).toHaveCount(0)
  expect(calls).toContainEqual(['LANDecideText', 'in-text', true])
  expect(calls.some(([op]) => op === 'readText' || op === 'writeText')).toBe(false)
  await text.fill('unsent')
  data.peer = ''
  await expect(view.getByText(/对方已断开/)).toBeVisible()
  await expect(text).toHaveCount(0)
  await button('停止收发').click()
  await expect(button('开启接收')).toBeDisabled()
})

test('同步差异：默认全不选、修改冲突名、单独同意回传、暂停恢复和历史', async ({ page }) => {
  const { view, calls, button, connect } = await setup(page, [offer('sync', {
    bidirectional: true, entries: [entry('a', 'docs/a.pdf'), entry('b', 'docs/b.pdf')],
  })])
  await connect()
  expect(calls).toContainEqual(['LANExchangeStart', nic.id, fingerprint, remote, 4096])
  await button('目录同步').click()
  await button('选择目录发送预览').click()
  await view.getByLabel(/双向同步，邀请/).check()
  await button('选择目录发送预览').click()
  await button('选择保存目录并预览').click()
  expect(calls.filter(([op]) => op === 'LANSendSync')).toEqual([['LANSendSync', false], ['LANSendSync', true]])
  await expect(button('接收所选项')).toBeDisabled()
  await expect(view.getByLabel('docs/b.pdf')).toBeDisabled()
  await view.getByRole('checkbox', { name: 'docs/a.pdf' }).check()
  const rename = view.getByLabel('另存为：docs/a.pdf')
  await expect(rename).toHaveValue('new.pdf')
  await rename.fill('../a.pdf')
  await expect(button('接收所选项')).toBeDisabled()
  await rename.fill('fresh.pdf')
  const reply = view.getByLabel(/同时向对方发送本机/)
  await expect(reply).not.toBeChecked()
  await reply.check()
  expect(calls.some(([op]) => op === 'LANAccept')).toBe(false)
  await button('接收所选项').click()
  await button('暂停传输').click()
  await expect(button('恢复接收')).toBeVisible()
  await expect(button('选择保存目录并预览')).toHaveCount(0)
  await button('恢复接收').click()
  await button('取消传输').click()
  await button('收发历史').click()
  await expect(view.getByText(/仅保留最近 24 小时内的 16 条记录/)).toBeVisible()
  await expect(view.getByText('已取消')).toBeVisible()
  expect(calls).toContainEqual(['LANAccept', 'in-sync', [{ id: 'a', name: 'fresh.pdf' }], true])
  expect(calls.filter(([op]) => op === 'LANAction').map(c => c[2])).toEqual(['pause', 'resume', 'cancel'])
  expect(await view.innerHTML()).not.toContain('private')
})

test('接力先选已暂停任务，接收后再次核对任务名，允许离线确认导入', async ({ page }) => {
  const { view, calls, button, connect } = await setup(page, [offer('task')])
  await connect()
  await button('任务接力').click()
  await expect(button('发送接力包')).toBeDisabled()
  await choose(view.getByLabel('选择已暂停任务'), /^notes\.pdf · /)
  await button('发送接力包').click()
  await button('选择保存目录并预览').click()
  await view.getByRole('checkbox', { name: 'sample' }).check()
  await expect(view.getByLabel(/另存为/)).toHaveCount(0)
  await button('接收所选项').click()
  await expect(view.getByText('verified.pdf')).toBeVisible()
  expect(calls).toContainEqual(['LANSendTask', base.id])
  expect(calls).toContainEqual(['LANAccept', 'in-task', [{ id: 'a', name: '' }], false])
  expect(calls.some(([op]) => op === 'LANImportTask')).toBe(false)
  await button('停止收发').click()
  await expect(button('开启接收')).toBeVisible()
  await button('确认导入并保持暂停').click()
  await expect(view.getByText('verified.pdf')).toHaveCount(0)
  expect(calls).toContainEqual(['LANImportTask', 'in-task'])
})

test('权限方向、只读库翻页与拉取、错误脱敏、切换语言', async ({ page }) => {
  const { view, calls, button, connect, mock } = await setup(page, [], {
    receiveFiles: false, sendFiles: false, readLibrary: false, taskHandoff: false, text: false, sync: false,
  })
  await connect()
  for (const name of ['文件', '文本', '目录同步', '任务接力']) await expect(button(name)).toBeDisabled()
  await button('只读库').click()
  await expect(button('选择共享目录')).toBeDisabled()
  mock.failure = 'LANBrowseLibrary'
  await button('浏览对方只读库').click()
  await expect(view.getByRole('alert')).toBeVisible()
  expect(await view.innerHTML()).not.toContain('do-not-display')
  mock.failure = ''
  await button('浏览对方只读库').click()
  await expect(view.getByText('dir', { exact: true })).toBeVisible()
  await expect(button('拉取：dir')).toHaveCount(0)
  await button('下一页').click()
  await button('拉取：dir/document.pdf').click()
  await expect(button('选择保存目录并预览')).toBeVisible()
  expect(calls).toContainEqual(['LANPull', 'doc'])
  expect(calls.some(([op]) => op === 'LANAccept')).toBe(false)
  await button('拒绝').click()
  await page.evaluate(() => window.dispatchEvent(new CustomEvent('downplus:locale', { detail: 'en-US' })))
  await expect(button('Browse remote library')).toBeVisible()
  await expect(view).not.toContainText(/\p{Script=Han}/u)
})

test('文件与目录分别显式发送、临时共享及无变化同步', async ({ page }) => {
  const { calls, button, connect, view, mock } = await setup(page, [offer('sync')])
  await connect()
  await button('选择文件发送').click()
  await button('选择目录发送').click()
  await button('只读库').click()
  await button('选择共享目录').click()
  await expect(view.getByText(/只读共享：archive/)).toBeVisible()
  expect(await view.innerHTML()).not.toContain('private')
  await button('停止共享').click()
  mock.identical = true
  await button('选择保存目录并预览').click()
  await expect(view.getByLabel(/同时向对方发送本机/)).toHaveCount(0)
  await button('确认无变化').click()
  await expect(button('暂停传输')).toBeVisible()
  expect(calls.filter(([op]) => op === 'LANSendFiles')).toEqual([['LANSendFiles', false], ['LANSendFiles', true]])
  expect(calls.filter(([op]) => op === 'LANShareLibrary')).toEqual([['LANShareLibrary', true], ['LANShareLibrary', false]])
  expect(calls).toContainEqual(['LANAccept', 'in-sync', [], false])
})

test('长操作期间可停止收发，迟到的完成消息不能恢复上一会话', async ({ page }) => {
  await page.setViewportSize({ width: 860, height: 630 })
  const { button, calls, connect, mock, view } = await setup(page)
  await connect()
  let finish!: () => void
  mock.preparing = new Promise<void>(resolve => { finish = resolve })
  await button('选择文件发送').click()
  try {
    await expect(view.getByText(/正在处理本次操作/)).toBeVisible()
    await expect(button('选择目录发送')).toBeDisabled()
    await button('停止收发').press('Enter')
    await expect(button('开启接收')).toBeVisible()
  } finally { finish() }
  await page.evaluate(() => window.dispatchEvent(new CustomEvent('downplus:locale', { detail: 'en-US' })))
  await expect(button('Start receiving')).toBeVisible()
  expect(calls.filter(([op]) => op === 'LANExchangeStop')).toHaveLength(1)
  expect(await view.evaluate(el => el.scrollWidth <= el.clientWidth + 1)).toBe(true)
})
