export const colors = ['#2563eb', '#008477', '#659127', '#c37806', '#d64d3a', '#c73478', '#8250c7', '#667487'] as const
export type Color = typeof colors[number]
export type Kind = 'tags' | 'categories'
export type Label = { id: string; name: string; color: Color }
export type Catalog = Record<Kind, Label[]>
export type Mark = { favorite: boolean; category: string; tags: string[]; note?: string }
export const maxNote = 2000
export type Library = Catalog & { marks: Map<string, Mark> }
export const emptyMark: Mark = { favorite: false, category: '', tags: [] }
export const maxName = 24
export const maxLabels = 100

export function isMarked(value: Mark) {
  return !!(value.favorite || value.category || value.tags.length || value.note)
}

export function matchesMark(mark: Mark = emptyMark, filter: Mark) {
  return (!filter.favorite || mark.favorite) && (!filter.category || filter.category === mark.category) &&
    filter.tags.every(id => mark.tags.includes(id))
}

export function toggleTag(tags: string[], id: string) {
  return tags.includes(id) ? tags.filter(item => item !== id) : [...tags, id]
}

export function validName(name: string) {
  return !!name.trim() && name.length <= maxName && !/[\u0000-\u001f\u007f]/.test(name)
}

export function duplicateName(labels: Label[], name: string, except?: string) {
  const key = name.trim().normalize('NFKC').toLowerCase()
  return labels.some(item => item.id !== except && item.name.normalize('NFKC').toLowerCase() === key)
}

function readLabels(value: unknown): Label[] {
  const labels: Label[] = []
  if (Array.isArray(value)) for (const item of value) {
    if (labels.length === maxLabels) break
    if (typeof item?.id !== 'string' || !/^[a-z0-9-]{1,48}$/i.test(item.id) || labels.some(label => label.id === item.id) ||
        typeof item.name !== 'string' || !validName(item.name) || duplicateName(labels, item.name) || !colors.includes(item.color)) continue
    labels.push({ id: item.id, name: item.name.trim(), color: item.color })
  }
  return labels
}

// Both deserialization and catalog edits drop dangling references. Only explicit
// label IDs cross this boundary; label text never becomes a selector or style.
export function normalizeMark(catalog: Catalog) {
  const tags = new Set(catalog.tags.map(label => label.id))
  const categories = new Set(catalog.categories.map(label => label.id))
  return (input: unknown): Mark => {
    const value = input as Partial<Mark> | null
    return {
      ...(typeof value?.note === 'string' && value.note.slice(0, maxNote).trim() ? { note: value.note.slice(0, maxNote) } : {}),
      favorite: value?.favorite === true,
      category: value?.category && categories.has(value.category) ? value.category : '',
      tags: Array.isArray(value?.tags) ? [...new Set(value.tags.filter(id => tags.has(id)))] : [],
    }
  }
}

export function readLibrary(input: unknown): Library {
  const data = input as Record<string, unknown> | null
  const catalog = { tags: readLabels(data?.tags), categories: readLabels(data?.categories) }
  const normalize = normalizeMark(catalog)
  const marks = new Map<string, Mark>()
  if (data?.marks && typeof data.marks === 'object' && !Array.isArray(data.marks)) {
    for (const [id, raw] of Object.entries(data.marks)) {
      const mark = normalize(raw)
      if (id && isMarked(mark)) marks.set(id, mark)
    }
  }
  return { ...catalog, marks }
}

export function withMark(library: Library, id: string, mark: Mark) {
  const marks = new Map(library.marks)
  if (isMarked(mark)) marks.set(id, mark)
  else marks.delete(id)
  return { ...library, marks }
}

export function withCatalog(library: Library, catalog: Catalog): Library {
  if (library.tags === catalog.tags && library.categories === catalog.categories) return library
  const normalize = normalizeMark(catalog)
  const marks = new Map<string, Mark>()
  for (const [id, mark] of library.marks) {
    const next = normalize(mark)
    if (isMarked(next)) marks.set(id, next)
  }
  return { ...catalog, marks }
}
