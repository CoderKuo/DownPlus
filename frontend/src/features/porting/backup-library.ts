import { duplicateName, emptyMark, maxLabels, readLibrary, type Kind, type Library, type Mark } from '@/features/personal/library'

// Notes can contain personal data and access keys. Keep them in local storage
// only, even before crossing the Wails boundary.
export function backupLibrary({ tags, categories, marks }: Library) {
  const safe = new Map<string, Mark>()
  for (const [id, mark] of marks) {
    const { favorite, category, tags } = mark
    if (favorite || category || tags.length) safe.set(id, { favorite, category, tags })
  }
  return { tags, categories, marks: Object.fromEntries(safe) }
}

export function serializeLibrary({ tags, categories, marks }: Library) {
  return { tags, categories, marks: Object.fromEntries(marks) }
}

// Preserve existing colors, category assignments and favorites. A matching ID
// with a different label can come from another profile, so remap by name.
export function mergeLibrary(current: Library, value: unknown) {
  const incoming = readLibrary(value)
  const result: Library = { tags: [...current.tags], categories: [...current.categories], marks: new Map(current.marks) }
  let skipped = 0
  function append(kind: Kind) {
    const mapping = new Map<string, string>()
    const labels = result[kind]
    for (const item of incoming[kind]) {
      let label = labels.find(candidate => duplicateName([candidate], item.name))
      if (!label) {
        if (labels.length >= maxLabels) { skipped++; continue }
        label = labels.some(existing => existing.id === item.id) ? { ...item, id: Array.from(crypto.getRandomValues(new Uint32Array(3))).join('-') } : item
        labels.push(label)
      }
      mapping.set(item.id, label.id)
    }
    return mapping
  }
  const tags = append('tags')
  const categories = append('categories')
  for (const [id, mark] of incoming.marks) {
    const local = result.marks.get(id) ?? emptyMark
    const combined: Mark = {
      ...local,
      favorite: local.favorite || mark.favorite,
      category: local.category || categories.get(mark.category) || '',
      tags: [...new Set([...local.tags, ...mark.tags.flatMap(key => tags.get(key) ?? [])])],
    }
    if (combined.favorite || combined.category || combined.tags.length) result.marks.set(id, combined)
  }
  return { result, skipped }
}
