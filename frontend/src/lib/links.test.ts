import { describe, expect, it } from 'vitest'
import { linkError, maxTextBytes, parseLinks, parseMirrors, parseSource, readLinksFile } from './links'
import { validateURL } from './utils'

describe('新建多协议下载', () => {
  const hash = 'af'.repeat(20)
  const cid = `Qm${'A'.repeat(44)}`
  const thunder = (raw: string) => `thunder://${btoa(`AA${raw}ZZ`)}`

  it('FTP(S)、SFTP、迅雷与 IPFS 仅用于新建，不放宽已有任务地址', () => {
    const file = 'https://example.org/archive.bin'
    const raw = ['ftp://host/a', 'ftps://host:21/a', 'sftp://host:22/a%20b', thunder(file), `ipfs://${cid}/a`]
    expect(parseLinks(raw.join('\n')).sources.map(source => source.kind)).toEqual(['ftp', 'ftps', 'sftp', 'http', 'http'])
    for (const value of raw) expect(validateURL(value)).not.toBe('')
    expect(parseLinks(`${thunder(file)}\n${file}`).duplicates).toBe(1)
    for (const invalid of ['ftp://host/', 'sftp://host/f?q=1', 'sftp://host:0/path', 'ftp://name@host/a', 'ftps://:password@host/a',
      `ipfs://${cid}/%2e%2e/file`, 'ipfs://bad/file', thunder('ftp://name:password@host/a'), 'thunder://invalid']) {
      expect(parseSource(invalid)).toBeNull()
    }
  })
  it('识别哈希、磁力与本地种子，按标识去重', () => {
    const magnet = `magnet:?xt=urn:btih:${hash}&dn=Example`
    const torrent = `torrent://${hash}`
    const links = parseLinks([magnet, hash.toUpperCase(), torrent, 'A'.repeat(32)].join('\n'))
    expect(links.urls).toEqual([magnet, 'A'.repeat(32)])
    expect(links.duplicates).toBe(2)
    expect(parseSource(torrent)).toMatchObject({ kind: 'bt', local: true })
    expect(parseSource('magnet:?xt=urn:btih:not-a-hash')).toBeNull()
    expect(parseSource(`torrent://${hash}/file`)).toBeNull()
    expect(parseSource('8'.repeat(32))).toBeNull()
  })
  it('Metalink、云对象与 ED2K 需单独确认，HLS/DASH 不作为普通 HTTPS 文件', () => {
    for (const raw of ['https://example.org/list.META4?test', 's3://my-bucket/file', 'webdavs://host/f', `ed2k://|file|a.bin|5|${'f'.repeat(32)}|s=https://host/a|/`]) {
      expect(parseSource(raw)?.kind).toBe('links')
      expect(linkError(parseLinks(`${raw}\nhttps://another.host/file`))).toContain('单独')
    }
    expect(parseSource('https://host/live.m3u8?key=1')?.kind).toBe('media')
    expect(parseSource('https://host/video.mpd')?.kind).toBe('media')
  })
  it('镜像去重，不能包含凭据、媒体、其他协议或超过 32 项', () => {
    const raw = 'https://example.org/file'
    const mirror = 'https://mirror.example.org/file'
    expect(parseMirrors(`${raw}\n${mirror}\n${mirror}`, raw)).toEqual([mirror])
    for (const invalid of ['https://user@host/f', 'ftp://host/f', 'https://host/v.mpd', 'https://host/v.meta4', thunder(raw)]) {
      expect(() => parseMirrors(invalid, raw)).toThrow('HTTP')
    }
    expect(() => parseMirrors(Array.from({ length: 33 }, (_, i) => `https://mirror${i}.host/f`).join('\n'), raw)).toThrow('32')
  })
})

describe('新建下载地址', () => {
  it('按行解析，忽略空行、首尾空格和片段，去重时保留顺序和原始 URL', () => {
    const first = 'HTTPS://Example.org:443/file?sign=a%2Fb&v=1#p'
    const second = 'https://example.org/file?sign=a%2Fb&v=2'
    const links = parseLinks(`\r\n ${first}  \n\t\r\nhttps://example.org/file?sign=a%2Fb&v=1\r${second}\r${second}`)
    expect(links.urls).toEqual([first, second])
    expect(links.duplicates).toBe(2)
    expect(linkError(links)).toBe('')
    expect(linkError(parseLinks(' \r\n  '))).toContain('HTTP')
  })
  it('错误标明实际行号，不泄露用户凭据，不把同一行的两个地址拆成任务', () => {
    const links = parseLinks('https://ok/\n\ngopher://bad\nhttp://user:pass@host/file\nhttp://a http://b\nhttps:///broken\nhttps://@example.org\nhttp://x/%zz')
    expect(links.invalid).toEqual([3, 4, 5, 6, 7, 8])
    expect(linkError(links)).toContain('第 3 行')
    expect(linkError(links)).toContain('第 7 行')
    expect(linkError(links)).not.toContain('pass')
  })
  it('100 个不同地址限制在去重后检查，超量不截掉多余行', () => {
    const text = Array.from({ length: 100 }, (_, i) => `http://example.org/${i}`).join('\n') + '\nhttp://example.org/0\n'
    expect(linkError(parseLinks(text))).toBe('')
    const overflow = parseLinks(`${text}\nhttps://extra.example/`)
    expect(overflow.urls).toHaveLength(101)
    expect(linkError(overflow)).toContain('第 103 行')
    expect(linkError(overflow)).toContain('100')
  })
  it('TXT 支持 UTF-8 BOM，拒绝过大、空白、错误编码或非文本文件', async () => {
    const file = (value: BlobPart, name = '链接.TXT') => new File([value], name)
    await expect(readLinksFile(file('\ufeffhttps://example.org/\r\n'))).resolves.toBe('https://example.org/\n')
    await expect(readLinksFile(file(' '))).rejects.toThrow('没有')
    await expect(readLinksFile(file('http://a', 'a.csv'))).rejects.toThrow('TXT')
    await expect(readLinksFile(file('x'.repeat(maxTextBytes + 1)))).rejects.toThrow('256 KiB')
    await expect(readLinksFile(file(new Uint8Array([0xff])))).rejects.toThrow('UTF-8')
    await expect(readLinksFile(file('https://example.org/\0'))).rejects.toThrow('UTF-8')
  })
})
