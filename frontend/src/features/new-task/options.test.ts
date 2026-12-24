import { describe, expect, it } from 'vitest'
import { formatOptions, resolvedFiles, resourceName } from './ResourcePreview'
import { defaultSharing, emptyLogin, loginOptions, sharingOptions } from './SourceOptions'
import { startOptions } from './StartOptions'
import { torrentSelection } from './TorrentFiles'

const raw = 'https://origin.example.org/stream.m3u8'
const media = { kind: 'media', name: '练习.mp4', size: -1 }
const format = { id: '1', quality: '720p', extension: 'ts', audio: '中文', subtitle: '英文' }

describe('新建协议选项', () => {
  it('清单与插件使用不同方式提交，采用所选资源的实际扩展名', () => {
    expect(resourceName(media, format, raw)).toBe('练习.ts')
    expect(resourceName(media, { ...format, extension: 'mp4' }, raw)).toBe('练习.mp4')
    expect(formatOptions(media, format, raw)).toEqual({ mediaFormat: '1', mediaAudio: '中文', mediaSubtitle: '英文' })
    const plugin = { ...media, pluginId: 'demo', kind: 'plugin' }
    const url = 'https://cdn.example.org/asset.mp4'
    expect(formatOptions(plugin, { ...format, url }, raw)).toEqual({ sourceUrl: raw, pluginId: 'demo', url })
    expect(() => formatOptions(plugin, { ...format, url: 'ftp://user@host/f' }, raw)).toThrow('HTTP(S)')
  })
  it('批量解析先确认，保留各自摘要和镜像，绝不继承目录、账号、分享和调度选项', () => {
    const item = {
      url: 'https://host/file', mirrors: ['https://cdn/file'], name: 'file', expectedSHA256: 'f'.repeat(64), expectedSHA512: '',
      directory: '/ignored', username: 'ignored', priority: 1, seed: true, policy: 'strict' as const,
    }
    expect(() => resolvedFiles([item], false)).toThrow('确认')
    expect(resolvedFiles([item], true)).toEqual([{
      url: item.url, name: 'file', mirrors: item.mirrors, expectedSHA256: item.expectedSHA256, expectedSHA512: '',
    }])
    expect(resolvedFiles([{ ...item, sameOriginOnly: true }], true)[0]?.sameOriginOnly).toBe(true)
    expect(() => resolvedFiles([{ ...item, url: 'ftp://host/x' }], true)).toThrow('第 1 个')
  })
  it('账号与指纹只用于文件传输，登录选项不含密码', () => {
    const hostKey = `SHA256:${'A'.repeat(43)}`
    const draft = { username: ' guest ', password: 'test-only', hostKey }
    expect(loginOptions('sftp', draft)).toEqual({ username: 'guest', hostKey })
    expect(loginOptions('ftps', draft)).toEqual({ username: 'guest' })
    expect(loginOptions('ftp', emptyLogin)).toEqual({})
    expect(() => loginOptions('sftp', emptyLogin)).toThrow('用户名')
    expect(() => loginOptions('sftp', { ...draft, hostKey: 'unknown' })).toThrow('指纹')
  })
  it('保留原始种子索引，跳过未选文件，拒绝空选择和无效分享率', () => {
    const files = [7, 2, 4].map(index => ({ index, path: String(index), downloaded: 0, size: 1, priority: 2 }))
    expect(torrentSelection(files, { 7: 3, 2: 0 })).toEqual({ selectedFiles: [7, 4], filePriorities: { 7: 3 } })
    expect(() => torrentSelection(files, { 7: 0, 2: 0, 4: 0 })).toThrow('至少选择')
    expect(() => sharingOptions({ ...defaultSharing, seed: true, ratio: '-0.5' })).toThrow('分享率')
    expect(sharingOptions({ seed: true, ratio: '1.5', upload: { amount: '4', unit: 'KiB/s' } })).toEqual({ seed: true, seedRatio: 1.5, uploadLimit: 4096 })
  })
  it('默认选项不影响原有创建；定时和等待互斥，拒绝过期时间', () => {
    const time = '2099-03-06T12:00'
    expect(startOptions({ mode: 'now', time, priority: 0 })).toEqual({})
    expect(startOptions({ mode: 'paused', time, priority: -1 })).toEqual({ startPaused: true, priority: -1 })
    expect(startOptions({ mode: 'scheduled', time, priority: 1 })).toEqual({ startAt: new Date(time).getTime(), priority: 1 })
    for (const invalid of ['', '2000-04-05T12:00', '2099-02-29T12:00', '2099-03-06T24:00', '2099-03-06T12:00Z']) {
      expect(() => startOptions({ mode: 'scheduled', time: invalid, priority: 0 })).toThrow('未来')
    }
  })
})
