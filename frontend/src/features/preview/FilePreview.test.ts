import { readFileSync } from 'node:fs'
import { createElement } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
import { afterEach, expect, it, vi } from 'vitest'
import { Call } from '@wailsio/runtime'
import { setLocale } from '@/i18n'
import { localize } from '@/i18n/transform'
import type { Task } from '@/types/task'
import { base } from '../../../tests/fixture'
import { FilePreview } from './FilePreview'
import { TaskThumbnail } from './TaskThumbnail'
import { readerKind, readPreview } from './reader'

vi.mock('@wailsio/runtime', () => ({ Call: { ByName: vi.fn() } }))
afterEach(() => { setLocale('zh-CN'); vi.clearAllMocks() })

const task = (name: string, overrides: Partial<Task> = {}): Task => ({
  ...base, status: 'completed', total: 100, downloaded: 100, name, ...overrides,
})
const render = (item: Task) => renderToStaticMarkup(createElement(FilePreview, { task: item }))

it('only offers an explicit preview for completed supported files', () => {
  for (const [name, label] of Object.entries({
    'art.PNG': '预览图片', 'photo.jpeg': '预览图片', 'music.MP3': '预览音频', 'report.Pdf': '预览 PDF',
    'notes.md': '预览文本', 'list.zip': '查看压缩包目录', 'package.tar.gz': '查看压缩包目录',
  })) {
    const html = render(task(name))
    expect(html).toContain(label)
    expect(html).not.toMatch(/<audio|<img|<canvas|src=|example\.org|Downloads/)
  }
  for (const name of ['art.svg', 'audio.m3u8', 'movie.mp4', 'app.zip.exe', '../notes.txt', 'video.html']) {
    expect(render(task(name))).toBe('')
  }
  for (const patch of [
    { status: 'downloading' }, { downloaded: 99 }, { trashed: true }, { issue: 'digest' }, { total: 0, downloaded: 0 },
    { url: 'magnet:?xt=urn:btih:0000000000000000000000000000000000000000' },
  ] satisfies Partial<Task>[]) expect(readerKind(task('file.pdf', patch))).toBeNull()
  expect(render(task('large.txt', { total: 5 << 20, downloaded: 5 << 20 }))).not.toContain('<button')
  expect(Call.ByName).not.toHaveBeenCalled()
})

it('keeps thumbnail fallback in ordinary rows and before any bridge response', () => {
  for (const name of ['sample.mp3', 'image.gif', 'notes.pdf']) {
    expect(renderToStaticMarkup(createElement(TaskThumbnail, { task: task(name), fallback: 'file' }))).toBe('file')
  }
  expect(Call.ByName).not.toHaveBeenCalled()
})

it('only accepts typed media bytes and sends no local path or URL to the bridge', async () => {
  const call = vi.mocked(Call.ByName)
  call.mockResolvedValueOnce({ kind: 'image', mime: 'image/png', data: 'AQID' })
  expect(await readPreview(task('image.png'), true)).toEqual({ kind: 'image', mime: 'image/png', bytes: new Uint8Array([1, 2, 3]) })
  expect(call).toHaveBeenCalledWith('main.TaskService.ReadTaskPreview', base.id, true)
  for (const value of [
    { kind: 'image', mime: 'image/svg+xml', data: 'AQID' }, { kind: 'image', mime: 'image/png', data: 'https://external.invalid' },
    { kind: 'image', mime: 'image/png', data: 'file:///test' }, { kind: 'pdf', mime: 'application/pdf', data: 'AQID' },
  ]) {
    call.mockResolvedValueOnce(value)
    await expect(readPreview(task('picture.jpg'))).rejects.toThrow()
  }
  call.mockResolvedValueOnce({ kind: 'archive', count: 500, entries: Array(257).fill({ name: 'a', size: 1, dir: false }) })
  await expect(readPreview(task('file.zip'))).rejects.toThrow()
  call.mockResolvedValueOnce({ kind: 'text', text: '<svg onload="test()">' })
  await expect(readPreview(task('note.txt'))).resolves.toMatchObject({ kind: 'text', text: '<svg onload="test()">' })
})

it('localizes controls, limits, labels and errors for the file and PDF reader', () => {
  const missing = new Set<string>()
  for (const file of ['FilePreview.tsx', 'PDFPreview.tsx', 'TaskThumbnail.tsx']) {
    const path = `features/preview/${file}`
    localize(readFileSync(`src/${path}`, 'utf8'), path, missing)
  }
  expect([...missing]).toEqual([])
  setLocale('en-US')
  expect(render(task('archive.zip'))).toContain('View archive contents')
  expect(render(task('book.pdf'))).toContain('Preview PDF')
  expect(render(task('note.txt'))).not.toMatch(/\p{Script=Han}/u)
})
