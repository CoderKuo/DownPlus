import { FileCheck2, Layers, PackageCheck } from 'lucide-react'
import { Select } from '@/components/ui/select'
import { maxLinks, parseMirrors, parseSource } from '@/lib/links'
import { formatBytes, parseDownloadURL, sourceHost, suggestedName, validateHashes } from '@/lib/utils'
import type { Resolution, ResourceFormat } from '@/services/resolve'
import type { Input } from '@/types/task'

export function resourceName(result: Resolution, format: ResourceFormat | undefined, raw: string) {
  const title = result.name || suggestedName(format?.url || raw)
  if (result.kind !== 'media' && result.kind !== 'plugin') return title
  const ext = format?.extension?.replace(/^\./, '')
  if (!ext || !/^[\da-z]{1,12}$/i.test(ext)) return title
  if (title.toLowerCase().endsWith(`.${ext.toLowerCase()}`)) return title
  const base = title.replace(/\.(?:m3u8|mpd|ts|mp4|mkv|webm|mov|mp3|m4a|flac|aac|ogg|wav)$/i, '')
  return `${base || 'download'}.${ext}`
}

export function formatOptions(result: Resolution, format: ResourceFormat | undefined, raw: string): Partial<Input> {
  if (result.kind === 'media') {
    if (!format?.id) throw new Error('请选择清晰度与格式。')
    return { mediaFormat: format.id, ...(format.audio && { mediaAudio: format.audio }), ...(format.subtitle && { mediaSubtitle: format.subtitle }) }
  }
  if (result.kind === 'plugin') {
    if (!result.pluginId || !format?.url || !parseDownloadURL(format.url) || !parseDownloadURL(raw)) {
      throw new Error('插件未返回可下载的 HTTP(S) 资源。')
    }
    return { url: format.url, sourceUrl: raw, pluginId: result.pluginId }
  }
  return {}
}

// 只接收解析服务返回的资源字段，保存目录、队列和并发设置由用户决定。
export function resolvedFiles(inputs: Input[] | undefined, confirmed: boolean) {
  if (!inputs?.length || inputs.length > maxLinks) throw new Error(`解析结果应包含 1 至 ${maxLinks} 个文件。`)
  if (!confirmed) throw new Error('请核对并确认解析出的地址和镜像。')
  return inputs.map(({ url, name, expectedSHA256, expectedSHA512, mirrors, sameOriginOnly }, index) => {
    if (!parseDownloadURL(url) || parseSource(url)?.kind !== 'http' || validateHashes(expectedSHA256, expectedSHA512)) {
      throw new Error(`第 ${index + 1} 个解析结果不是有效的文件地址或校验值无效。`)
    }
    const list = parseMirrors((mirrors || []).join('\n'), url)
    return {
      url, name: name || '', expectedSHA256: expectedSHA256 || '', expectedSHA512: expectedSHA512 || '',
      ...(list.length && { mirrors: list }), ...(sameOriginOnly === true && { sameOriginOnly: true }),
    }
  })
}

function formatLabel(format: ResourceFormat) {
  return [format.quality || format.id, format.extension?.toUpperCase(), format.audio && `音轨：${format.audio}`,
    format.subtitle && `字幕：${format.subtitle}`, format.size && format.size > 0 ? formatBytes(format.size) : ''].filter(Boolean).join(' · ')
}

interface Props {
  result: Resolution
  formatIndex: number
  onFormat: (index: number) => void
  confirmed: boolean
  onConfirm: (checked: boolean) => void
}

export function ResourcePreview({ result, formatIndex, onFormat, confirmed, onConfirm }: Props) {
  const { kind, name, size, pluginId, inputs, formats } = result
  const selected = formats?.[formatIndex]
  const Icon = kind === 'links' ? Layers : kind === 'plugin' ? PackageCheck : FileCheck2
  return <section className="resolved-resource" aria-label="解析结果">
    <div role="status" className="flex items-center gap-2">
      <Icon size={16} className="text-brand" />
      <strong className="min-w-0 flex-1 truncate font-medium" title={name}>{name || '已解析资源'}</strong>
      <span className="text-muted tabular-nums">{kind === 'links' ? `${inputs?.length ?? 0} 个文件` : formatBytes(selected?.size ?? size ?? -1)}</span>
    </div>
    {(kind === 'plugin' || kind === 'media') && <>
      <div className="field mt-3">
        <label htmlFor="resource-format">{kind === 'plugin' ? '插件资源' : '清晰度与格式'}</label>
        <Select id="resource-format" value={formatIndex} onValueChange={onFormat}
          options={(formats ?? []).map((format, index) => ({ value: index, label: formatLabel(format) }))} />
      </div>
      {kind === 'plugin' && <p className="mt-2 text-muted">插件：{pluginId} · 来源：{sourceHost(selected?.url || '') || '无效地址'}</p>}
    </>}
    {kind === 'links' && <>
      <ol className="resolved-links">
        {inputs?.map((input, index) => <li key={index}>
          <b>{input.name || suggestedName(input.url) || `文件 ${index + 1}`}</b>
          <p>主地址：{input.url}</p>
          {input.mirrors?.map((url, i) => <p key={i}>镜像 {i + 1}：{url}</p>)}
        </li>)}
      </ol>
      <label className="choice-line"><input type="checkbox" checked={confirmed} onChange={event => onConfirm(event.target.checked)} />
        已核对并确认以上地址和镜像
      </label>
    </>}
  </section>
}
