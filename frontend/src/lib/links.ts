import { parseDownloadURL } from './utils'

export const maxLinks = 100
export const maxTextBytes = 256 * 1024

type Protocol = 'http' | 'media' | 'bt' | 'ftp' | 'ftps' | 'sftp' | 'links'
export interface Source {
  kind: Protocol
  label: string
  key: string
  https?: boolean
  local?: boolean
}

const hashPattern = /^(?:[a-f\d]{40}|[a-z2-7]{32})$/i
const cidPattern = /^(?:Qm[1-9A-HJ-NP-Za-km-z]{44}|[bB][a-zA-Z2-7]{20,120})$/
const textEncoder = new TextEncoder()

// 仅用于新建任务。更新已有任务、解析插件的返回值与文件镜像继续限定 HTTP(S)。
export function parseSource(raw: string): Source | null {
  if (!raw || /[\s\\\x00-\x1f\x7f]/.test(raw) || textEncoder.encode(raw).length > 65536) return null
  try {
    if (/^thunder:\/\//i.test(raw)) {
      const bytes = Uint8Array.from(atob(raw.slice(10)), char => char.charCodeAt(0))
      const inner = new TextDecoder('utf-8', { fatal: true }).decode(bytes)
      if (!inner.startsWith('AA') || !inner.endsWith('ZZ')) return null
      raw = inner.slice(2, -2)
      if (!/^(?:https?|ftps?|sftp|torrent|ipfs):\/\/|^magnet:\?/i.test(raw) || /[\s\\\x00-\x1f\x7f]/.test(raw)) return null
    }
    if (hashPattern.test(raw)) return { kind: 'bt', label: 'BT', key: `bt:${raw.toLowerCase()}` }
    if (/^ed2k:\/\/\|file\|[^|]+\|\d+\|[\da-f]{32}\|/i.test(raw) && raw.endsWith('|/')) {
      for (const part of raw.split('|').slice(5)) {
        if (part === '/') break
        if (!/^s=/i.test(part)) continue
        const url = part.slice(2)
        if (!parseDownloadURL(url.includes('://') ? url : decodeURIComponent(url))) return null
      }
      return { kind: 'links', label: 'ED2K', key: raw }
    }
    const url = new URL(raw)
    url.hash = ''
    if (url.protocol === 'magnet:') {
      if (!/^magnet:\?/i.test(raw)) return null
      const hash = url.searchParams.getAll('xt').find(xt => /^urn:btih:/i.test(xt) && hashPattern.test(xt.slice(9)))
      return hash ? { kind: 'bt', label: '磁力', key: `bt:${hash.slice(9).toLowerCase()}` } : null
    }
    const authority = /^\w+:\/\/([^/?#]+)/.exec(raw)?.[1]
    if (!authority || authority.includes('@') || authority.endsWith(':') || !url.hostname || url.port === '0') return null
    const path = decodeURIComponent(url.pathname)
    if (/[\\\x00-\x1f\x7f]/.test(path)) return null
    const key = url.href
    switch (url.protocol) {
      case 'http:': case 'https:':
        if (!parseDownloadURL(raw)) return null
        if (/\.meta4$/i.test(path)) return { kind: 'links', label: 'Metalink', key }
        if (/\.(?:mpd|m3u8)$/i.test(path)) return { kind: 'media', label: /\.mpd$/i.test(path) ? 'DASH' : 'HLS', key }
        return { kind: 'http', label: url.protocol === 'https:' ? 'HTTPS' : 'HTTP', key, https: url.protocol === 'https:' }
      case 'ftp:': case 'ftps:': case 'sftp:': {
        if (url.search || !path || path.endsWith('/') || /%(?![a-f\d]{2})/i.test(raw)) return null
        const kind = url.protocol.slice(0, -1) as 'ftp' | 'ftps' | 'sftp'
        return { kind, label: kind.toUpperCase(), key }
      }
      case 'torrent:':
        return /^[a-f\d]{40}$/i.test(authority) && !path && !url.search
          ? { kind: 'bt', label: '种子', key: `bt:${authority.toLowerCase()}`, local: true } : null
      case 'ipfs:':
        if (!cidPattern.test(authority) || url.search || /(?:^|\/)\.{1,2}(?:\/|$)/.test(decodeURIComponent(raw.split('#')[0]!))) return null
        return { kind: 'http', label: 'IPFS', key: `https://ipfs.io/ipfs/${authority}${url.pathname}`, https: true }
      case 's3:': case 'webdavs:':
        if (!path || path.endsWith('/')) return null
        return { kind: 'links', label: url.protocol === 's3:' ? 'S3' : 'WebDAV', key }
    }
  } catch {
    // 不回显网址中的凭据、签名参数或无效编码。
  }
  return null
}

export function parseLinks(text: string) {
  const urls: string[] = []
  const sources: Source[] = []
  const seen = new Set<string>()
  const invalid: number[] = []
  let duplicates = 0
  let overflowLine = 0
  for (const [index, line] of text.split(/\r\n?|\n/).entries()) {
    const value = line.trim()
    if (!value) continue
    const source = parseSource(value)
    if (!source) {
      invalid.push(index + 1)
      continue
    }
    // 只用标准化地址或 BT 标识去重。提交仍保留原地址、签名参数和 Tracker。
    if (seen.has(source.key)) {
      duplicates++
      continue
    }
    seen.add(source.key)
    sources.push(source)
    urls.push(value)
    if (urls.length === maxLinks + 1) overflowLine = index + 1
  }
  return { text, urls, sources, duplicates, invalid, overflowLine }
}

export function linkError({ urls, sources, invalid, overflowLine }: ReturnType<typeof parseLinks>) {
  if (invalid.length) {
    const lines = invalid.slice(0, 6).map(line => `第 ${line} 行`).join('、')
    return `${lines}${invalid.length > 6 ? `等 ${invalid.length} 行` : ''}无效。每行请填写一个 HTTP(S)、FTP(S)、SFTP、磁力等下载地址，不要在地址中包含账号或密码。`
  }
  if (overflowLine) return `第 ${overflowLine} 行超出上限。一次最多添加 ${maxLinks} 个不同链接。`
  if (urls.length > 1 && sources.some(source => source.kind === 'links' || source.local || source.kind === 'sftp')) {
    return '请单独添加需解析确认的资源、种子文件或需登录的 SFTP 地址。'
  }
  return urls.length ? '' : '请填写 HTTP(S)、FTP(S)、SFTP、磁力等下载地址。'
}

export function parseMirrors(text: string, original: string) {
  const links = parseLinks(text)
  if (links.invalid.length || links.sources.some((source, i) => source.kind !== 'http' || !parseDownloadURL(links.urls[i]!))) {
    throw new Error('镜像必须是 HTTP 或 HTTPS 文件地址，每行一个。')
  }
  const key = parseSource(original)?.key
  const mirrors = links.urls.filter((_, i) => links.sources[i]?.key !== key)
  if (mirrors.length > 32) throw new Error('每个文件最多支持 32 个镜像。')
  return mirrors
}

export async function readLinksFile(file: File) {
  if (!/\.txt$/i.test(file.name) || file.size > maxTextBytes) {
    throw new Error('请选择不超过 256 KiB 的 TXT 文件。')
  }
  const buffer = await file.arrayBuffer()
  let text: string
  try {
    text = new TextDecoder('utf-8', { fatal: true }).decode(buffer)
    if (text.includes('\0')) throw new Error()
  } catch {
    throw new Error('请使用 UTF-8 编码的 TXT 文件。')
  }
  if (!text.trim()) throw new Error('文件中没有下载地址。')
  return text.replace(/\r\n?/g, '\n')
}
