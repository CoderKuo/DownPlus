import { useCallback, useLayoutEffect, useRef, useState } from 'react'
import { AudioLines, CircleAlert, File, FileArchive, FileText, Folder, Image, LoaderCircle, NotebookText, WrapText, X, ZoomIn, ZoomOut } from 'lucide-react'
import { IconButton } from '@/components/ui/button'
import { formatBytes } from '@/lib/utils'
import type { Task } from '@/types/task'
import { PDFPreview } from './PDFPreview'
import { readerKey, readerKind, readerLimits, readPreview, type Preview, type ReaderKind } from './reader'
import './preview.css'
import './reader.css'

const icons = { image: Image, audio: AudioLines, pdf: NotebookText, text: FileText, archive: FileArchive }

export function FilePreview({ task }: { task: Task }) {
  const kind = readerKind(task)
  if (!kind) return null
  return <Reader key={readerKey(task)} task={task} kind={kind} label={
    kind === 'image' ? '预览图片' : kind === 'audio' ? '预览音频' : kind === 'text' ? '预览文本'
      : kind === 'pdf' ? '预览 PDF' : '查看压缩包目录'} />
}

function Reader({ task, kind, label }: { task: Task; kind: ReaderKind; label: string }) {
  const [state, setState] = useState<Preview | 'loading' | 'failed' | null>(null)
  const generation = useRef(0)
  const close = useCallback(() => { generation.current++; setState(null) }, [])
  const fail = useCallback(() => setState('failed'), [])
  const Icon = icons[kind]
  const limit = readerLimits[kind]

  useLayoutEffect(() => {
    window.addEventListener('pagehide', close)
    return () => {
      generation.current++
      window.removeEventListener('pagehide', close)
    }
  }, [close])

  async function open() {
    const request = ++generation.current
    setState('loading')
    try {
      const result = await readPreview(task)
      if (request === generation.current) setState(result)
    } catch {
      if (request === generation.current) fail()
    }
  }

  return <section className="video-preview file-reader" aria-label="本地预览">
    {task.total > limit ? <p className="video-preview-note"><Icon size={15} />{`此类文件仅支持预览 ${formatBytes(limit)} 以内的内容。`}</p>
      : !state || state === 'failed' ? <>
        <button type="button" className="video-preview-launch" onClick={() => void open()}>
          <span aria-hidden="true"><Icon size={14} /></span>
          {state === 'failed' ? '重试预览' : label}
          <small aria-hidden="true">{task.name.split('.').at(-1)?.toUpperCase()}</small>
        </button>
        {state === 'failed' && <p className="video-preview-note" role="alert"><CircleAlert size={14} />文件已更改、不可用或格式不受支持。</p>}
      </> : <>
        <div className="video-preview-heading">
          <Icon size={15} /><strong>{label}</strong>
          <IconButton size="xs" className="ml-auto" label="关闭预览" onClick={close}><X size={15} /></IconButton>
        </div>
        {state === 'loading' ? <p className="video-preview-note" role="status"><LoaderCircle size={14} className="motion-safe:animate-spin" />正在校验本地文件…</p>
          : <Contents preview={state} name={task.name} onFailure={fail} />}
      </>}
  </section>
}

interface ContentsProps { preview: Preview; name: string; onFailure: () => void }

function Contents({ preview, name, onFailure }: ContentsProps) {
  const [wrapped, setWrapped] = useState(true)
  if (preview.kind === 'text') return <>
    <pre className="reader-text" data-wrapped={wrapped} tabIndex={0}>{preview.text}</pre>
    <div className="reader-controls">
      <span>{preview.truncated ? '仅显示前 128 KiB 文本' : 'UTF-8'}</span>
      <IconButton className="ml-auto" size="xs" label="自动换行" aria-pressed={wrapped} onClick={() => setWrapped(!wrapped)}><WrapText size={15} /></IconButton>
    </div>
  </>
  if (preview.kind === 'archive') return <>
    <ul className="reader-index" aria-label="压缩包目录" tabIndex={0}>
      {preview.entries.map((row, i) => <li key={i}>
        {row.dir ? <Folder size={14} /> : <File size={14} />}
        <bdi>{row.name}{row.dir && '/'}</bdi>
        {!row.dir && <span>{formatBytes(row.size)}</span>}
      </li>)}
      {!preview.count && <li>压缩包为空</li>}
    </ul>
    <div className="reader-controls">{preview.count > preview.entries.length
      ? `已列出前 ${preview.entries.length} 项，共 ${preview.count} 项` : `共 ${preview.count} 项`}</div>
  </>
  if (preview.kind === 'pdf') return <PDFPreview bytes={preview.bytes} onFailure={onFailure} />
  return <Media preview={preview} name={name} onFailure={onFailure} />
}

function Media({ preview, name, onFailure }: ContentsProps & { preview: Extract<Preview, { mime: string }> }) {
  const [url, setURL] = useState('')
  const [size, setSize] = useState('')
  const [zoomed, setZoomed] = useState(false)
  const audio = useRef<HTMLAudioElement>(null)
  useLayoutEffect(() => {
    const src = URL.createObjectURL(new Blob([preview.bytes], { type: preview.mime }))
    const player = audio.current
    player?.setAttribute('disableremoteplayback', '')
    setURL(src)
    return () => {
      if (player) {
        player.pause()
        player.removeAttribute('src')
        player.load()
      }
      URL.revokeObjectURL(src)
    }
  }, [preview])

  if (preview.kind === 'audio') return <audio ref={audio} src={url || undefined} aria-label="预览音频" controls preload="metadata"
    controlsList="nodownload noremoteplayback" onContextMenu={e => e.preventDefault()} onError={onFailure} />
  return <>
    <div className="reader-image" data-zoomed={zoomed} tabIndex={0}>
      {url && <img src={url} alt={name} draggable={false} onContextMenu={e => e.preventDefault()} onError={onFailure}
        onLoad={e => setSize(`${e.currentTarget.naturalWidth} × ${e.currentTarget.naturalHeight}`)} />}
    </div>
    <div className="reader-controls">
      <span className="reader-counter">{size}</span>
      <IconButton className="ml-auto" size="xs" label={zoomed ? '适应宽度' : '原始尺寸'} onClick={() => setZoomed(!zoomed)}>
        {zoomed ? <ZoomOut size={15} /> : <ZoomIn size={15} />}
      </IconButton>
    </div>
  </>
}
