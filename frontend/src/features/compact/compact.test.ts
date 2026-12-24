import { createElement } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
import { afterEach, expect, it, vi } from 'vitest'
import { TitleBar } from '@/components/layout/TitleBar'
import { setLocale } from '@/i18n'
import { CompactRoot } from './CompactRoot'
import { Meters } from './FloatingWindow'
import { droppedLinks, floating, percentOf, watchFloating, type FloatingSummary } from './compact'
import { MiniMode } from './mini'

const invoke = vi.hoisted(() => vi.fn())
vi.mock('@wailsio/runtime', () => ({ Call: { ByName: invoke }, Window: {}, Events: {} }))
const stats: FloatingSummary = { locale: 'zh-CN', active: 2, seeding: 1, speed: 1024, upload: 512, downloaded: 30, total: 150 }

afterEach(() => {
  setLocale('zh-CN')
  invoke.mockReset()
  vi.unstubAllGlobals()
  vi.useRealTimers()
})

it('renders only the floating UI for the secondary URL; main keeps the app and original title bar', () => {
  const render = (search: string) => {
    vi.stubGlobal('window', { location: { search } })
    return renderToStaticMarkup(createElement(CompactRoot, { children: createElement(TitleBar, { collapsed: false, onToggle() {} }) }))
  }
  const main = render('')
  expect(main).toContain('aria-label="打开悬浮窗"')
  expect(main).toContain('aria-label="迷你模式"')
  expect(main).not.toContain('class="floating-window"')
  const panel = render('?window=floating')
  expect(panel).toContain('aria-label="悬浮窗置顶"')
  expect(panel).toContain('aria-label="关闭悬浮窗"')
  expect(panel).not.toContain('aria-label="迷你模式"')
  const mini = renderToStaticMarkup(createElement(MiniMode.Provider, {
    value: { mini: true, toggle() {} }, children: createElement(TitleBar, { collapsed: true, onToggle() {} }),
  }))
  expect(mini).toContain('aria-label="筛选任务"')
  expect(mini).toContain('aria-label="返回完整界面"')
  expect(mini).toContain('aria-label="新建任务"')
})

it('localizes mini controls and floating labels through the shared Vite transform', () => {
  setLocale('en-US')
  const bar = renderToStaticMarkup(createElement(MiniMode.Provider, {
    value: { mini: true, toggle() {} }, children: createElement(TitleBar, { collapsed: false, onToggle() {} }),
  }))
  expect(bar).toContain('aria-label="Filter tasks"')
  expect(bar).toContain('aria-label="Return to full view"')
  expect(bar).toContain('aria-label="Open floating window"')
  vi.stubGlobal('window', { location: { search: '?window=floating' } })
  const panel = renderToStaticMarkup(createElement(CompactRoot, { children: null }))
  expect(panel).toContain('aria-label="Keep floating window on top"')
  expect(panel).toContain('aria-label="Show main window"')
  expect(panel).toContain('aria-label="Close floating window"')
  expect(renderToStaticMarkup(createElement(Meters, { summary: stats }))).toContain('aria-label="Active downloads progress"')
  expect(bar + panel).not.toMatch(/\p{Script=Han}/u)
})

it('renders a byte-weighted meter, not a guessed percentage for unknown or idle downloads', () => {
  const meter = (values: Partial<FloatingSummary> = {}) => renderToStaticMarkup(createElement(Meters, { summary: { ...stats, ...values } }))
  expect(meter()).toContain('aria-valuenow="20"')
  expect(meter()).toContain('aria-valuetext="20% · 30 B / 150 B"')
  expect(meter()).toContain('1 KB/s')
  expect(meter()).toContain('512 B/s')
  expect(meter({ total: -1 })).not.toContain('aria-valuenow')
  expect(meter({ total: -1 })).toContain('30 B / 未知大小')
  expect(meter({ active: 0 })).not.toContain('progressbar')
  expect(percentOf({ ...stats, downloaded: 500 })).toBe(100)
  expect(percentOf({ ...stats, total: 0 })).toBe(0)
})

it('accepts only complete URL lists and sends them to the confirmation bridge, never to Create', async () => {
  const drop = (values: Record<string, string>) => droppedLinks({ types: Object.keys(values), getData: key => values[key] ?? '' })
  const link = 'https://example.org/file?token=a%20b&x=2'
  const text = drop({ 'text/uri-list': `# title\r\n${link}\r\n`, 'text/plain': 'display name' })
  expect(text).toBe(link)
  expect(drop({ 'text/plain': `${link}\nftp://example.org/a` })).toBe(`${link}\nftp://example.org/a`)
  expect(drop({ 'text/plain': link, Files: 'a' })).toBe('')
  expect(drop({ 'text/html': `<a href="${link}">name</a>` })).toBe('')
  expect(drop({ 'text/uri-list': 'file:///tmp/a', 'text/plain': link })).toBe('')
  for (const invalid of ['javascript:alert(1)', 'https://user:secret@example.org/a', `torrent://${'1'.repeat(40)}`,
    '1'.repeat(40), `${link}\ninvalid`, (link + '\n').repeat(101), link + 'x'.repeat(262144)]) {
    expect(drop({ 'text/plain': invalid })).toBe('')
  }
  await floating.prefill(text)
  expect(invoke.mock.calls).toEqual([['main.TaskService.PrefillFloatingLinks', link]])
})

it('polls independently from the main window, skips discarded mounts, retries failures, and stops cleanly', async () => {
  vi.useFakeTimers()
  const update = vi.fn()
  invoke.mockResolvedValueOnce(stats).mockRejectedValueOnce(new Error()).mockResolvedValueOnce({ ...stats, downloaded: 60 })
  watchFloating(update)() // discarded StrictMode effect
  const stop = watchFloating(update)
  await vi.advanceTimersByTimeAsync(2000)
  expect(update.mock.calls).toEqual([[stats], [null], [{ ...stats, downloaded: 60 }]])
  stop()
  await vi.advanceTimersByTimeAsync(5000)
  expect(invoke.mock.calls).toEqual(Array(3).fill(['main.TaskService.FloatingStats']))
})

it('cannot overlap a slow poll or deliver it to a closed panel', async () => {
  vi.useFakeTimers()
  let finish!: (value: FloatingSummary) => void
  invoke.mockReturnValue(new Promise<FloatingSummary>(resolve => { finish = resolve }))
  const update = vi.fn()
  const stop = watchFloating(update)
  await vi.advanceTimersByTimeAsync(4000)
  expect(invoke).toHaveBeenCalledTimes(1)
  stop()
  finish(stats)
  await vi.advanceTimersByTimeAsync(4000)
  expect(update).not.toHaveBeenCalled()
  expect(invoke).toHaveBeenCalledTimes(1)
})
