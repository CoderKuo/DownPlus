import { readFileSync } from 'node:fs'
import { createElement } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
import { afterEach, expect, it, vi } from 'vitest'
import { setLocale } from '@/i18n'
import { localize } from '@/i18n/transform'
import { fleet, problemCode, type FleetNode } from './bridge'
import { FleetSearch } from './Search'
import { Relay } from './Relay'
import { Problem } from './Problem'

const invoke = vi.hoisted(() => vi.fn())
vi.mock('@wailsio/runtime', () => ({ Call: { ByName: invoke } }))
const node: FleetNode = { id: 'node-1', name: 'Desk', origin: 'https://home.example.org', hasToken: true, kind: 'nas' }
afterEach(() => { invoke.mockReset(); setLocale('zh-CN') })

it('does not open a picker or search when there are no authorized sessions', () => {
  const empty = { nodes: [], open() {} }
  for (const panel of [createElement(FleetSearch, empty), createElement(Relay, empty)]) {
    const markup = renderToStaticMarkup(panel)
    expect(markup).toContain('请先选择节点并连接。')
    expect(markup).not.toContain('form')
  }
  expect(invoke).not.toHaveBeenCalled()
})

it('renders localized search and relay controls without resolving links or creating tasks', () => {
  setLocale('en-US')
  const props = { nodes: [node], open() {} }
  const search = renderToStaticMarkup(createElement(FleetSearch, props))
  expect(search).toContain('Downloaded files')
  expect(search).toContain('All authorized nodes')
  const relay = renderToStaticMarkup(createElement(Relay, props))
  expect(relay).toContain('Local task')
  expect(relay).toContain('Choose an authorized node')
  expect(relay).not.toContain(node.origin)
  const manual = renderToStaticMarkup(createElement(Relay, { ...props, initialNode: node.id }))
  expect(manual).toContain(node.origin)
  expect(manual).toContain('Download URL')
  expect(manual).toContain('Review handoff')
  expect(invoke).not.toHaveBeenCalled()
})

it('requests named sessions and confirms with an opaque review ID, not a local task or token', () => {
  const ids = [node.id, 'node-2']
  const request = { taskId: 'local', version: 'source-v1', paused: true }
  void fleet.search(ids, 'archive', 'files')
  void fleet.preview(node.id, request)
  void fleet.resolve(node.id, 'review', false)
  expect(invoke.mock.calls).toEqual([
    ['main.TaskService.FleetSearch', ids, 'archive', 'files'],
    ['main.TaskService.FleetRelayPreview', node.id, request],
    ['main.TaskService.FleetRelayResolve', node.id, 'review', false],
  ])
})

it('does not display a raw transport error', () => {
  const error = new Error('fleet.source: https://user:secret@example.org/download')
  const markup = renderToStaticMarkup(createElement(Problem, { code: problemCode(error) }))
  expect(markup).toContain('操作失败')
  expect(markup).not.toContain('secret')
  expect(problemCode(new Error('fleet.review'))).toBe('fleet.review')
})

it('catalogs all displayed labels and confirmation text', () => {
  const missing = new Set<string>()
  for (const file of ['Fleet', 'Search', 'RemoteTasks', 'Relay', 'Problem']) {
    localize(readFileSync(new URL(`./${file}.tsx`, import.meta.url), 'utf8'), `features/fleet/${file}.tsx`, missing)
  }
  expect([...missing]).toEqual([])
})
