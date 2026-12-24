import { Call } from '@wailsio/runtime'
import { protocolOf } from '@/lib/tasks'
import type { Task } from '@/types/task'

const mib = 1 << 20
export const readerLimits = { image: 12 * mib, audio: 16 * mib, pdf: 12 * mib, text: 4 * mib, archive: 32 * mib }
export type ReaderKind = keyof typeof readerLimits
interface Entry { name: string; dir: boolean; size: number }
export type Preview =
  | { kind: 'image' | 'audio' | 'pdf'; mime: string; bytes: Uint8Array<ArrayBuffer> }
  | { kind: 'text'; text: string; truncated: boolean }
  | { kind: 'archive'; entries: Entry[]; count: number }

const mediaTypes = {
  image: ['image/png', 'image/jpeg', 'image/gif'],
  audio: ['audio/wav', 'audio/flac', 'audio/ogg', 'audio/mp4', 'audio/mpeg', 'audio/aac'],
  pdf: ['application/pdf'],
}

export function readerKind(task: Task): ReaderKind | null {
  if (task.status !== 'completed' || task.trashed || task.issue || !task.id || !Number.isSafeInteger(task.total) ||
    task.total <= 0 || task.downloaded !== task.total || protocolOf(task) === 'bt' || /[\\/:]/.test(task.name)) return null
  if (/\.(png|jpe?g|gif)$/i.test(task.name)) return 'image'
  if (/\.(mp3|wav|flac|ogg|opus|aac|m4a)$/i.test(task.name)) return 'audio'
  if (/\.pdf$/i.test(task.name)) return 'pdf'
  if (/\.(txt|md|log|csv|json|xml|ya?ml|ini|srt|vtt)$/i.test(task.name)) return 'text'
  if (/\.(zip|tar|tgz|tar\.gz)$/i.test(task.name)) return 'archive'
  return null
}

export const readerKey = (task: Task) => JSON.stringify([task.id, task.revision, task.directory, task.name, task.total])

function validEntry(row: Entry) {
  return !!row && typeof row.name === 'string' && row.name.length > 0 && row.name.length <= 1024 &&
    typeof row.dir === 'boolean' && Number.isSafeInteger(row.size) && row.size >= 0
}

// The bridge may supply data but never an element source, path, script or URL.
// Reconstruct only the requested type, with the same ceilings as the reader.
export async function readPreview(task: Task, thumbnail = false): Promise<Preview> {
  const kind = readerKind(task)
  const invalid = new Error('Invalid local preview')
  if (!kind || task.total > readerLimits[kind] || thumbnail && kind !== 'image') throw invalid
  const value = await Call.ByName('main.TaskService.ReadTaskPreview', task.id, thumbnail) as {
    kind: string; text?: string; truncated?: boolean; entries?: Entry[]; count?: number; mime?: string; data?: string
  }
  if (value?.kind !== kind) throw invalid
  if (kind === 'text') {
    const { text = '' } = value
    if (typeof text !== 'string' || text.length > 128 * 1024) throw invalid
    return { kind, text, truncated: value.truncated === true }
  }
  if (kind === 'archive') {
    const { entries = [], count = 0 } = value
    if (!Array.isArray(entries) || entries.length > 256 || !Number.isSafeInteger(count) || count < entries.length ||
      count > 10000 || !entries.every(validEntry)) throw invalid
    return { kind, entries, count }
  }
  const { mime, data } = value
  const maxBytes = thumbnail ? 384 * 1024 : readerLimits[kind]
  if (!mime || !mediaTypes[kind].includes(mime) || thumbnail && mime !== 'image/png' ||
    typeof data !== 'string' || !data || data.length > Math.ceil(maxBytes / 3) * 4) throw invalid
  const raw = atob(data)
  if (!raw.length || raw.length > maxBytes) throw invalid
  const bytes = new Uint8Array(raw.length)
  for (let i = 0; i < raw.length; i++) bytes[i] = raw.charCodeAt(i)
  return { kind, mime, bytes }
}
