import { useEffect, useState, type ReactNode } from 'react'
import type { Task } from '@/types/task'
import { readerKey, readerKind, readerLimits, readPreview } from './reader'

interface Props {
  task: Task
  className?: string
  fallback?: ReactNode
}

// Serialize the visible virtual grid's reads. Rows that leave the viewport
// before their turn skip IPC altogether. No persistent artwork or file cache.
let queue = Promise.resolve()

export function TaskThumbnail(props: Props) {
  const { task, fallback = null } = props
  if (readerKind(task) !== 'image' || task.total > readerLimits.image) return fallback
  return <Thumbnail key={readerKey(task)} {...props} />
}

function Thumbnail({ task, className, fallback = null }: Props) {
  const [src, setSrc] = useState('')
  useEffect(() => {
    let active = true
    let url = ''
    queue = queue.then(async () => {
      if (!active) return
      const preview = await readPreview(task, true)
      if (!active || preview.kind !== 'image') return
      url = URL.createObjectURL(new Blob([preview.bytes], { type: preview.mime }))
      setSrc(url)
    }).catch(() => {})
    return () => {
      active = false
      if (url) URL.revokeObjectURL(url)
    }
  }, []) // Mounted for exactly one readerKey.

  return src ? <img alt="" className={className} src={src} decoding="async" draggable={false}
    onContextMenu={event => event.preventDefault()} onError={() => setSrc('')} /> : fallback
}
