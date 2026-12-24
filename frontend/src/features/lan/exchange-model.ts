export type Device = {
  fingerprint: string; name: string; pairedAt: number
  grants: { sendFiles: boolean; receiveFiles: boolean; sync: boolean; readLibrary: boolean; taskHandoff: boolean; text: boolean }
}
export type Entry = { id: string; path: string; directory: boolean; size: number; sha256: string }
export type Item = {
  id: string; kind: 'files' | 'sync' | 'task' | 'text' | 'library'; incoming: boolean; fingerprint: string
  state: 'pending' | 'running' | 'paused' | 'done' | 'failed' | 'expired' | 'cancelled' | 'rejected' | 'review'
  label: string; total: number; done: number; updatedAt: number; expiresAt: number
  text?: string; entries?: Entry[]; folder?: string; bidirectional?: boolean
}
export type Snapshot = {
  active: boolean; networkID: string; fingerprint: string; address: string; peer: string; expiresAt: number
  quotaMiB: number; library: string; items: Item[]; history: Item[]
}
export type Preview = { folder: string; conflicts: string[]; unchanged: string[]; names: Record<string, string> }
export type Run = (operation: () => Promise<unknown>) => Promise<void>

export function allowed(grants: Device['grants'], kind: Item['kind'], incoming: boolean) {
  switch (kind) {
    case 'files': return incoming ? grants.sendFiles : grants.receiveFiles
    case 'sync': return grants.sync
    case 'task': return grants.taskHandoff
    case 'text': return grants.text
    case 'library': return incoming || grants.readLibrary
  }
}

export function basename(value: string) {
  return value.replace(/[\\/]+$/, '').split(/[\\/]/).pop() || '—'
}

export function relativePath(value: string) {
  return /^(?:[a-z]:|[\\/])|\\|(?:^|\/)\.\.(?:\/|$)/i.test(value) ? basename(value) : value
}

const fold = (value: string) => value.normalize('NFKC').toUpperCase()
export const byteSize = (text: string) => new TextEncoder().encode(text).length

function validName(value: string) {
  const name = fold(value)
  return !!name && byteSize(value) <= 255 && name === name.trim() && !name.endsWith('.') &&
    !/[<>:"/\\|?*\p{Cc}\p{Cf}]/u.test(name) && !/^(?:CON|PRN|AUX|NUL|COM\d|LPT\d|CLOCK\$|CON(?:IN|OUT)\$) *(?:\.|$)/.test(name) &&
    !/(?:\.DOWNPLUS|^DESKTOP\.INI|^AUTORUN\.INF)$/.test(name)
}

// Derive the payload from the current manifest, not stale IDs or display paths.
export function plan(item: Item, preview: Preview, selected: Map<string, string>, reply: boolean) {
  const conflicts = new Set(preview.conflicts)
  const identical = new Set(preview.unchanged)
  const invalid = new Set<string>()
  const targets = new Map<string, string>()
  const choices: { id: string; name: string }[] = []
  let bytes = 0
  const rows = (item.entries ?? []).map(entry => {
    const { id, path } = entry
    const rename = item.kind !== 'task' && !entry.directory
    const unchanged = identical.has(id)
    const conflict = !unchanged && conflicts.has(id)
    const blocked = unchanged || (conflict && !rename)
    const checked = !blocked && selected.has(id)
    const suggestion = rename && conflict && Object.hasOwn(preview.names ?? {}, id) ? preview.names[id] : ''
    const name = rename ? (selected.get(id) ?? (suggestion && validName(suggestion) ? suggestion : '')) : ''
    if (checked) {
      const target = fold(name ? path.slice(0, path.lastIndexOf('/') + 1) + name : path)
      const other = targets.get(target)
      if (other) invalid.add(other)
      if (other || (name && !validName(name)) || (conflict && target === fold(path))) invalid.add(id)
      targets.set(target, id)
      choices.push({ id, name })
      bytes += entry.size
    }
    return { entry, rename, unchanged, conflict, blocked, checked, name }
  })
  const noChange = item.kind === 'sync' && rows.every(row => row.unchanged)
  return { rows, choices, invalid, bytes, noChange, reply: item.kind === 'sync' && !!item.bidirectional && reply,
    ready: invalid.size === 0 && (choices.length > 0 || noChange) }
}
