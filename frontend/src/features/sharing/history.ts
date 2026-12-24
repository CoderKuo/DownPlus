export type ShareHistoryEntry = {
  id: string
  title: string
  createdAt: number
  count: number
  direction: 'sent' | 'received'
  code?: string
}

const key = 'downplus.sharing.history.v1'
const maxEntries = 50
const maxCodeLength = 65_536

function parseEntry(value: unknown): ShareHistoryEntry | null {
  if (!value || typeof value !== 'object' || Array.isArray(value)) return null
  const entry = value as Record<string, unknown>
  if (Object.keys(entry).some(key => !['id', 'title', 'createdAt', 'count', 'direction', 'code'].includes(key))
    || typeof entry.id !== 'string' || entry.id.length === 0 || entry.id.length > 80
    || typeof entry.title !== 'string' || entry.title.length > 160
    || typeof entry.createdAt !== 'number' || !Number.isSafeInteger(entry.createdAt) || entry.createdAt < 0
    || typeof entry.count !== 'number' || !Number.isInteger(entry.count) || entry.count <= 0 || entry.count > 100
    || (entry.direction !== 'sent' && entry.direction !== 'received')
    || (entry.code !== undefined && (typeof entry.code !== 'string' || entry.code.length > maxCodeLength))
    || (entry.direction === 'sent' && typeof entry.code !== 'string')) return null
  return {
    id: entry.id, title: entry.title, createdAt: entry.createdAt, count: entry.count,
    direction: entry.direction, ...(typeof entry.code === 'string' ? { code: entry.code } : {}),
  }
}

function save(entries: ShareHistoryEntry[]) {
  try {
    localStorage.setItem(key, JSON.stringify(entries.slice(0, maxEntries)))
    return true
  } catch {
    return false
  }
}

export function readShareHistory(): ShareHistoryEntry[] {
  try {
    const parsed: unknown = JSON.parse(localStorage.getItem(key) ?? '[]')
    return Array.isArray(parsed) ? parsed.flatMap(value => {
      const entry = parseEntry(value)
      return entry ? [entry] : []
    }).slice(0, maxEntries) : []
  } catch {
    return []
  }
}

export function rememberShare(entry: ShareHistoryEntry): boolean {
  const normalized = parseEntry(entry)
  if (!normalized) return false
  const entries = readShareHistory().filter(value => value.id !== normalized.id)
  return save([normalized, ...entries])
}

export function removeShare(id: string): boolean {
  return save(readShareHistory().filter(entry => entry.id !== id))
}

export function clearShareHistory(): boolean {
  try {
    localStorage.removeItem(key)
    return true
  } catch {
    return false
  }
}

