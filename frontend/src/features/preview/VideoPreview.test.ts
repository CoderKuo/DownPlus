import { readFileSync } from 'node:fs'
import { createElement } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
import { afterEach, expect, it, vi } from 'vitest'
import { Call } from '@wailsio/runtime'
import { setLocale } from '@/i18n'
import { localize } from '@/i18n/transform'
import type { Task } from '@/types/task'
import { base } from '../../../tests/fixture'
import { VideoPreview } from './VideoPreview'

vi.mock('@wailsio/runtime', () => ({ Call: { ByName: vi.fn() } }))
afterEach(() => setLocale('zh-CN'))

function preview(overrides: Partial<Task> = {}) {
  return renderToStaticMarkup(createElement(VideoPreview, {
    task: { ...base, name: 'movie.Mp4', url: 'https://example.invalid/movie.mp4', status: 'downloading', ...overrides },
  }))
}

it('only offers explicit playback for HTTP video tasks, without embedding any source', () => {
  for (const name of ['movie.MP4', 'movie.m4v', 'movie.webm', 'movie.ogv']) {
    const html = preview({ name, downloaded: 0 })
    expect(html).toContain('边下边播')
    expect(html).not.toMatch(/<video|src=|example\.invalid|Downloads/)
  }
  expect(preview({ status: 'completed', downloaded: base.total })).toContain('预览视频')
  for (const changes of [
    { name: 'movie.mp4.txt' }, { url: 'ftp://example.invalid/movie.mp4' }, { url: 'http://example.invalid/list.m3u8' },
    { trashed: true }, { status: 'paused' }, { status: 'completed' }, { total: -1 }, { total: 0 }, { issue: 'conflict' },
  ] satisfies Partial<Task>[]) expect(preview(changes)).toBe('')
  expect(Call.ByName).not.toHaveBeenCalled()
})

it('keeps preview actions, buffering and failure messages in the Vite locale catalog', () => {
  const missing = new Set<string>()
  const path = 'features/preview/VideoPreview.tsx'
  localize(readFileSync(`src/${path}`, 'utf8'), path, missing)
  expect([...missing]).toEqual([])
  setLocale('en-US')
  expect(preview()).toContain('Play while downloading')
  expect(preview()).toContain('aria-label="Video preview"')
  expect(preview()).not.toMatch(/\p{Script=Han}/u)
})
