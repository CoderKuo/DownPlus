import { createElement } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
import { afterEach, expect, it, vi } from 'vitest'
import { setLocale } from '@/i18n'
import { type FloatingStyle, type FloatingSummary } from './compact'
import { FloatingSettings, preferences, styleEditor } from './FloatingSettings'
import { recordRate, SpeedCurve, type RatePoint } from './SpeedCurve'

const invoke = vi.hoisted(() => vi.fn())
vi.mock('@wailsio/runtime', () => ({ Call: { ByName: invoke } }))
const style: FloatingStyle = { revision: 7, opacity: 100, snap: true, clickThrough: false,
  canOpacity: true, canSnap: true, canClickThrough: true }
const stats: FloatingSummary = { locale: 'zh-CN', active: 1, seeding: 0, speed: 2048, upload: 512, downloaded: 15, total: 99 }

afterEach(() => {
  setLocale('zh-CN')
  invoke.mockReset()
  vi.unstubAllGlobals()
})

it('plots only the last minute of actual samples on a shared scale and breaks the path on a lost poll', () => {
  let history: RatePoint[] = []
  for (let i = 0; i <= 120; i++) history = recordRate(history, stats, i * 1000)
  expect(history).toHaveLength(61)
  expect(history[0]).toEqual({ at: 60000, speed: 2048, upload: 512 })
  history = recordRate(history, { ...stats, speed: 0, upload: 0 }, 122000)
  expect(history[0]?.at).toBe(62000)
  const curve = renderToStaticMarkup(createElement(SpeedCurve, { history }))
  expect(curve).toContain('L294.0,4.0 M304.0,36.0')
  expect(curve).toContain('L294.0,28.0 M304.0,36.0')
  history = recordRate(history, { ...stats, speed: NaN, upload: -15 }, 185000)
  expect(history).toEqual([{ at: 185000, speed: 0, upload: 0 }])
  expect(renderToStaticMarkup(createElement(SpeedCurve, { history }))).not.toMatch(/NaN|Infinity/)
})

it('shows translated recovery guidance and explicitly disables unsupported native options', () => {
  setLocale('en-US')
  const render = (value?: FloatingStyle) => renderToStaticMarkup(createElement(FloatingSettings, { style: value, change() {} }))
  expect(render(style)).toContain('to turn off click-through')
  const unsupported = render({ ...style, canOpacity: false, canSnap: false, canClickThrough: false, snap: false })
  expect(unsupported.match(/disabled=""/g)).toHaveLength(3)
  expect(unsupported).toContain('unavailable on this platform')
  expect(render()).toContain('unavailable on this platform')
  expect(render(style) + unsupported + renderToStaticMarkup(createElement(SpeedCurve, { history: recordRate([], stats, 0) })))
    .not.toMatch(/\p{Script=Han}/u)
})

it('never restores click-through or invalid values from WebView storage', () => {
  const read = vi.fn()
  vi.stubGlobal('localStorage', { getItem: read })
  for (const bad of ['not-json', 'null', '{"opacity":0,"snap":"no"}', '{"opacity":110}', '{"opacity":54.1,"clickThrough":true}']) {
    read.mockReturnValue(bad)
    expect(preferences(style)).toEqual({})
  }
  read.mockReturnValue('{"opacity":75,"snap":false,"clickThrough":true}')
  expect(preferences(style)).toEqual({ opacity: 75, snap: false })
  expect(preferences({ ...style, canOpacity: false, canSnap: false })).toEqual({})
  const editor = styleEditor(vi.fn(), vi.fn())
  invoke.mockResolvedValue({ ...style, revision: 8, opacity: 75, snap: false })
  editor.sync(style)
  editor.sync(style)
  expect(invoke.mock.calls).toEqual([['main.TaskService.SetFloatingStyle', 7, 75, false, false]])
})

it('discards a late native acknowledgement and any queued action after recovery from the main window', async () => {
  const display = vi.fn(), failed = vi.fn()
  const editor = styleEditor(display, failed)
  editor.sync(style)
  invoke.mockResolvedValueOnce({ ...style, revision: 8, opacity: 60 })
  const saving = editor.change({ opacity: 60 })
  void editor.change({ clickThrough: true })
  const recovered = { ...style, revision: 9, opacity: 60 }
  editor.sync(recovered)
  await saving
  expect(display).toHaveBeenLastCalledWith(recovered)
  expect(invoke).toHaveBeenCalledTimes(1)
  expect(failed).not.toHaveBeenCalled()
})

it('serializes changes, coalesces live opacity and protects the main window recovery from stale polls', async () => {
  const display = vi.fn(), failed = vi.fn(), setItem = vi.fn()
  vi.stubGlobal('localStorage', { getItem: () => null, setItem })
  const editor = styleEditor(display, failed)
  let finish!: (value: FloatingStyle) => void
  invoke.mockReturnValueOnce(new Promise<FloatingStyle>(resolve => { finish = resolve }))
    .mockResolvedValueOnce({ ...style, revision: 9, opacity: 70, snap: false })
    .mockResolvedValueOnce({ ...style, revision: 10, opacity: 70, snap: false, clickThrough: true })
  editor.sync(style)
  const running = editor.change({ opacity: 95 })
  void editor.change({ opacity: 80 })
  void editor.change({ opacity: 70 })
  void editor.change({ snap: false })
  expect(invoke).toHaveBeenCalledTimes(1)
  finish({ ...style, revision: 8, opacity: 95 })
  await running
  await editor.change({ clickThrough: true })
  expect(invoke.mock.calls).toEqual([
    ['main.TaskService.SetFloatingStyle', 7, 95, true, false],
    ['main.TaskService.SetFloatingStyle', 8, 70, false, false],
    ['main.TaskService.SetFloatingStyle', 9, 70, false, true],
  ])
  expect(setItem).toHaveBeenLastCalledWith('downplus.floating.v1', '{"opacity":70,"snap":false}')
  const recovered = { ...style, revision: 11, opacity: 70, snap: false }
  editor.sync(recovered)
  editor.sync({ ...style, revision: 10, clickThrough: true })
  expect(display).toHaveBeenLastCalledWith(recovered)
  expect(failed).not.toHaveBeenCalled()
  invoke.mockRejectedValueOnce(new Error('unavailable'))
  await editor.change({ opacity: 60 })
  expect(display).toHaveBeenLastCalledWith(recovered)
  expect(failed).toHaveBeenCalledOnce()
})
