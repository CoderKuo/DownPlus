import { expect, test, type Page } from '@playwright/test'
import type { FleetNode, RelayRequest, RelaySource, RemoteTask } from '../src/features/fleet/bridge'
import { choose, openApp } from './fixture'

type Handler = (...args: unknown[]) => unknown
const primary: FleetNode = { id: 'node-home', name: 'Home NAS', kind: 'nas', origin: 'https://nas.example.org:8443', hasToken: true }
const backup: FleetNode = { id: 'node-office', name: 'Office PC', kind: 'computer', origin: 'http://127.0.0.1:17890', hasToken: true }
const homeTask: RemoteTask = { id: 'same-id', name: 'home-archive.zip', status: 'downloading', downloaded: 512, total: 2048, speed: 128 }
const officeTask: RemoteTask = { id: 'same-id', name: 'office-notes.txt', status: 'paused', downloaded: 24, total: 48, speed: 0 }

async function openFleet(page: Page, handlers: Record<string, Handler>) {
  const { calls } = await openApp(page)
  await page.exposeFunction('fleetMock', (method: string, ...args: unknown[]) => {
    calls.push([method, ...args])
    const handler = handlers[method]
    if (!handler) throw new Error('unexpected fleet method')
    return handler(...args)
  })
  await page.evaluate(() => {
    type Invoke = (method: string, ...args: unknown[]) => Promise<unknown>
    const bridge = window as typeof window & { invoke: Invoke; fleetMock: Invoke }
    const original = bridge.invoke
    bridge.invoke = (method, ...args) => method.startsWith('Fleet')
      ? bridge.fleetMock(method, ...args)
      : original(method, ...args)
  })
  await page.getByRole('button', { name: '工具箱', exact: true }).click()
  await page.getByRole('button', { name: '多设备任务', exact: true }).click()
  await expect(page.getByRole('heading', { name: '连接第一台设备' }).or(page.getByRole('heading', { name: '设备节点' }))).toBeVisible()
  return calls
}

test('仅显示选中节点的快照，并将操作绑定到节点 ID', async ({ page }) => {
  let selectedTasks: Record<string, RemoteTask[]> = { [primary.id]: [homeTask], [backup.id]: [officeTask] }
  const calls = await openFleet(page, {
    FleetNodes: () => [primary, backup],
    FleetTasks: id => selectedTasks[String(id)] ?? [],
    FleetAction: (id, task, action) => {
      expect([id, task, action]).toEqual([primary.id, homeTask.id, 'pause'])
      selectedTasks = { ...selectedTasks, [primary.id]: [{ ...homeTask, status: 'paused' }] }
    },
  })

  await expect(page.getByText(homeTask.name, { exact: true })).toBeVisible()
  await expect(page.getByText(officeTask.name, { exact: true })).toHaveCount(0)
  await page.getByRole('button', { name: 'Home NAS', exact: true }).click()
  await page.getByRole('button', { name: '暂停', exact: true }).click()
  await expect(page.getByRole('status')).toContainText('暂停请求已提交')
  expect(calls.filter(([method]) => method === 'FleetAction')).toEqual([['FleetAction', primary.id, homeTask.id, 'pause']])

  await page.getByRole('button', { name: 'Office PC', exact: true }).click()
  await expect(page.getByText(officeTask.name, { exact: true })).toBeVisible()
  await expect(page.getByText(homeTask.name, { exact: true })).toHaveCount(0)
  expect(calls.filter(([method]) => method === 'FleetTasks').map(([, id]) => id)).toContain(backup.id)
})

test('手动添加时只将令牌用于会话调用，不在表单中保留它', async ({ page }) => {
  const secret = 'abcdef0123456789abcdef0123456789abcdef0123456789abcdef0123456789'
  const added: FleetNode = { ...primary, id: 'node-new', name: 'New NAS' }
  const calls = await openFleet(page, {
    FleetNodes: () => [],
    FleetAdd: (name, kind, origin, token) => {
      expect([name, kind, origin, token]).toEqual(['New NAS', 'nas', primary.origin, secret])
      return added
    },
    FleetTasks: () => [],
  })

  await page.getByRole('button', { name: '添加节点', exact: true }).click()
  const dialog = page.getByRole('dialog')
  await dialog.getByLabel('节点名称').fill('New NAS')
  await choose(dialog.getByLabel('设备类型'), 'NAS')
  await dialog.getByLabel('服务地址').fill(primary.origin)
  await dialog.getByLabel('管理令牌（可选）').fill(secret)
  await dialog.getByRole('button', { name: '保存节点', exact: true }).click()
  await expect(dialog).toHaveCount(0)
  await expect(page.getByRole('heading', { name: 'New NAS', exact: true })).toBeVisible()
  await expect(page.getByRole('button', { name: 'New NAS', exact: true })).toBeVisible()
  await expect(page.getByText(secret, { exact: true })).toHaveCount(0)
  expect(calls.filter(([method]) => method === 'FleetAdd')).toHaveLength(1)
  expect(calls.filter(([method]) => method === 'FleetToken')).toEqual([])
})

test('连接错误显示可理解状态，不回显响应中的令牌', async ({ page }) => {
  const secret = 'abcdef0123456789abcdef0123456789abcdef0123456789abcdef0123456789'
  await openFleet(page, {
    FleetNodes: () => [primary],
    FleetTasks: () => { throw new Error('fleet.auth') },
  })
  await expect(page.getByRole('alert')).toContainText('管理令牌无效')
  await expect(page.getByText(secret, { exact: true })).toHaveCount(0)
  await expect(page.getByText('fleet.auth', { exact: true })).toHaveCount(0)
})

const locked: FleetNode = { ...primary, id: 'locked', name: 'Locked PC', hasToken: false }

test('统一搜索仅访问已连接节点，部分错误不影响查看文件和定位同 ID 任务', async ({ page }) => {
  const downloaded = { ...officeTask, status: 'completed', downloaded: officeTask.total }
  const calls = await openFleet(page, {
    FleetNodes: () => [primary, locked, backup],
    FleetTasks: id => id === primary.id ? [homeTask] : [downloaded],
    FleetSearch: (_ids, _query, kind) => kind === 'files' ? [
      { nodeId: primary.id, count: 0, matches: [], error: 'fleet.forbidden' },
      { nodeId: backup.id, count: 1, matches: [downloaded] },
    ] : [{ nodeId: primary.id, count: 1, matches: [homeTask] }],
  })
  await page.getByRole('button', { name: '统一搜索', exact: true }).click()
  await choose(page.getByRole('combobox', { name: '搜索范围' }), primary.name)
  await page.getByLabel('搜索关键词').fill(' archive ')
  expect(calls.filter(([method]) => method === 'FleetSearch')).toHaveLength(0)
  await page.getByRole('button', { name: '搜索', exact: true }).click()
  await expect(page.getByRole('button', { name: /home-archive.zip/ })).toBeVisible()
  await choose(page.getByRole('combobox', { name: '搜索范围' }), '全部已授权节点')
  await page.getByRole('button', { name: '已下载文件', exact: true }).click()
  await expect(page.getByText(homeTask.name, { exact: true })).toHaveCount(0)
  await page.getByLabel('搜索关键词').fill('.txt')
  await page.getByLabel('搜索关键词').press('Enter')
  await expect(page.getByRole('alert')).toContainText('节点拒绝访问')
  await expect(page.getByRole('status')).toContainText('找到 1 条结果')
  expect(calls.filter(([method]) => method === 'FleetSearch')).toEqual([
    ['FleetSearch', [primary.id], 'archive', 'tasks'],
    ['FleetSearch', [primary.id, backup.id], '.txt', 'files'],
  ])
  await page.getByRole('button', { name: /office-notes.txt/ }).click()
  await expect(page.getByRole('heading', { name: backup.name, exact: true })).toBeVisible()
  await expect(page.getByRole('article').filter({ hasText: downloaded.name })).toBeFocused()
  expect(calls.filter(([method]) => method === 'FleetAction')).toHaveLength(0)
})

test('任务接力只交给确认的节点，取消后重新选择任务或粘贴链接', async ({ page }) => {
  const local: RelaySource = { id: 'local-task', version: 'source-v1', name: 'local.zip', host: 'files.example.org', status: 'paused' }
  let reviews = 0
  const calls = await openFleet(page, {
    FleetNodes: () => [primary, locked, backup], FleetTasks: () => [],
    FleetRelaySources: () => [local],
    FleetRelayPreview: (nodeId, input) => ({
      id: `review-${++reviews}`, nodeId, name: reviews < 3 ? local.name : 'new.pdf', host: local.host,
      paused: (input as { paused: boolean }).paused,
    }),
    FleetRelayResolve: () => null,
  })
  const resolutions = () => calls.filter(([method]) => method === 'FleetRelayResolve')
  await page.getByRole('button', { name: '任务接力', exact: true }).click()
  const check = page.getByRole('button', { name: '检查接力信息' })
  await expect(check).toBeDisabled()
  await page.getByRole('radio', { name: /local.zip/ }).check()
  await expect(check).toBeDisabled()
  await choose(page.getByRole('combobox', { name: '目标节点' }), backup.name)
  await check.click()
  const dialog = page.getByRole('dialog', { name: '确认任务接力' })
  await expect(dialog).toContainText(backup.origin)
  await expect(dialog).toContainText(local.name)
  await expect(dialog).toContainText('立即开始下载')
  expect(resolutions()).toEqual([])
  await dialog.getByRole('button', { name: '取消' }).click()
  await expect(dialog).toHaveCount(0)
  expect(resolutions()).toEqual([['FleetRelayResolve', backup.id, 'review-1', false]])
  await check.click()
  await dialog.getByRole('button', { name: '确认交给此节点' }).click()
  await expect(page.getByRole('status')).toContainText('目标节点已接受下载任务')
  await page.getByRole('button', { name: '继续接力' }).click()
  await page.getByRole('button', { name: '粘贴链接' }).click()
  const url = 'https://files.example.org/new.pdf'
  await page.getByLabel('下载链接', { exact: true }).fill(url)
  await choose(page.getByRole('combobox', { name: '目标节点' }), primary.name)
  await page.getByRole('checkbox', { name: '保持暂停' }).check()
  await check.click()
  await expect(dialog).toContainText(primary.origin)
  await expect(dialog).toContainText('保持暂停')
  await dialog.getByRole('button', { name: '确认交给此节点' }).click()
  await expect(page.getByRole('status')).toContainText('目标节点已创建暂停任务')
  const task: RelayRequest = { taskId: local.id, version: local.version, paused: false }
  expect(calls.filter(([method]) => method === 'FleetRelayPreview')).toEqual([
    ['FleetRelayPreview', backup.id, task], ['FleetRelayPreview', backup.id, task],
    ['FleetRelayPreview', primary.id, { url, paused: true }],
  ])
  expect(resolutions()).toEqual([
    ['FleetRelayResolve', backup.id, 'review-1', false], ['FleetRelayResolve', backup.id, 'review-2', true],
    ['FleetRelayResolve', primary.id, 'review-3', true],
  ])
  expect(calls.filter(([method]) => ['FleetCreate', 'FleetAction', 'Pause', 'Remove'].includes(method))).toEqual([])
})

test('未授权节点不触发搜索、接力或本机任务读取', async ({ page }) => {
  const calls = await openFleet(page, { FleetNodes: () => [locked] })
  for (const name of ['统一搜索', '任务接力']) {
    await page.getByRole('button', { name, exact: true }).click()
    await expect(page.getByText('请先选择节点并连接。')).toBeVisible()
  }
  expect(calls.filter(([method]) => method.startsWith('Fleet') && method !== 'FleetNodes')).toEqual([])
})
