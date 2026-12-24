import { createElement } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
import { describe, expect, it, vi } from 'vitest'
import type { Task } from '@/types/task'
import { base } from '../../../tests/fixture'
import { DetailTabs, TaskInsights } from './TaskInsights'

vi.mock('@/services/desktop', () => ({ desktop: { Details: vi.fn() } }))

const torrent: Task = {
  ...base, status: 'seeding', url: 'magnet:?xt=urn:btih:' + 'f'.repeat(40), uploadSpeed: 2048,
  bt: {
    name: '音乐合集', hash: 'f'.repeat(40), trackers: ['https://example.org/announce'], peers: ['127.0.0.1:6881'],
    files: Array.from({ length: 10001 }, (_, index) => ({ index, path: `album/${index}.flac`, size: 512, downloaded: 512, priority: 2 })),
    pieces: 400, completedPieces: 300, seeds: 1, leeches: 1,
  },
}

function tabs(task: Task) {
  return renderToStaticMarkup(createElement(DetailTabs, { task, current: 'basic', change: () => {} }))
}

describe('详情分页', () => {
  it('HTTP、BT 与文件传输协议仅展示有数据来源的页签', () => {
    expect(tabs(base)).toContain('分片')
    expect(tabs(base)).not.toContain('Tracker')
    expect(tabs(torrent)).toContain('Tracker')
    expect(tabs({ ...base, url: 'sftp://example.org/data.zip' })).not.toContain('分片')
  })
  it('只渲染当页 BT 文件和服务端提供的分片、连接、Tracker 数据', () => {
    const files = renderToStaticMarkup(createElement(TaskInsights, { task: torrent, tab: 'files' }))
    expect(files).toContain('album/0.flac')
    expect(files).not.toContain('album/30.flac')
    expect(files.match(/<li>/g)).toHaveLength(30)
    expect(renderToStaticMarkup(createElement(TaskInsights, { task: torrent, tab: 'pieces' }))).toContain('300 / 400')
    expect(renderToStaticMarkup(createElement(TaskInsights, { task: torrent, tab: 'connections' }))).toContain('127.0.0.1:6881')
    expect(renderToStaticMarkup(createElement(TaskInsights, { task: torrent, tab: 'trackers' }))).toContain('https://example.org/announce')
  })
})
