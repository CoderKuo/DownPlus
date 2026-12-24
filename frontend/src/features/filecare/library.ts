export type LibraryMode = 'move' | 'recover' | 'verify'
export type FileRef = { id: string; revision: number }
export type LibraryFile = FileRef & {
  name: string; path: string; size: number; state: string; sha256?: string; sha512?: string
}
export type LibraryResult = { id: string; code: string; matches?: string[]; sha256?: string; sha512?: string }
export type FileSearch = { items: LibraryResult[]; checked: number; skipped: number; limited: boolean }
export const selectionLimit = 100

export function candidates(files: LibraryFile[], mode: LibraryMode, query: string) {
  const term = query.trim().toLowerCase()
  return files.filter(file => (mode === 'verify' || file.state === (mode === 'move' ? 'ready' : 'missing')) &&
    file.path.toLowerCase().includes(term))
}

export function fileRefs(files: LibraryFile[]) {
  return files.map(({ id, revision }) => ({ id, revision }))
}

// Only submit names from the current discovery result. Cases where two tasks
// select the same physical path need to be resolved by the user first.
export function recoverySelection(selected: LibraryFile[], search: FileSearch | undefined, choices: Record<string, string>) {
  const picks = selected.flatMap(({ id, revision }) => {
    const relative = choices[id]
    const row = search?.items.find(row => row.id === id)
    return relative && row?.code === 'found' && row.matches?.includes(relative) ? [{ id, revision, relative }] : []
  })
  const conflict = new Set(picks.map(pick => pick.relative.toLowerCase())).size !== picks.length
  return { picks, conflict }
}

export function destination(directory: string, relative: string) {
  const separator = directory.includes('\\') ? '\\' : '/'
  return `${directory.endsWith(separator) ? directory : directory + separator}${relative}`
}
