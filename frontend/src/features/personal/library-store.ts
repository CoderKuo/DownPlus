import { useMemo } from 'react'
import { create } from 'zustand'
import { useTaskStore } from '@/stores/tasks'
import { useMiniMode } from '@/features/compact/mini'
import { matcher } from './smart'
import { selectView, useCalendarDay, useSmart } from './smart-store'
import { setView, useView } from '@/stores/view'
import { emptyMark, isMarked, matchesMark, normalizeMark, readLibrary, withCatalog, withMark,
  type Catalog, type Library, type Mark } from './library'
import { readPreference, writePreference } from './preferences'

const key = 'downplus.organizer.v1'
export const useOrganizer = create(() => ({ library: readLibrary(readPreference(key)), filter: emptyMark }))

function persist(library: Library) {
  writePreference(key, { tags: library.tags, categories: library.categories, marks: Object.fromEntries(library.marks) })
}

// A changed filter discards the previous selection. Editing a single row need
// only deselect that row, and only if the edit causes it to disappear.
function update(library: Library, filter: Mark) {
  const previous = useOrganizer.getState()
  const changed = previous.filter.favorite !== filter.favorite || previous.filter.category !== filter.category ||
    previous.filter.tags.length !== filter.tags.length || previous.filter.tags.some(id => !filter.tags.includes(id))
  const view = useView.getState()
  if (changed) {
    setView({ selected: new Set(), anchor: null, detail: null, menu: null })
  } else if (isMarked(filter)) {
    const visible = (id: string) => matchesMark(library.marks.get(id), filter)
    const selected = new Set([...view.selected].filter(visible))
    const anchor = view.anchor && visible(view.anchor) ? view.anchor : null
    const detail = view.detail && visible(view.detail) ? view.detail : null
    if (selected.size !== view.selected.size || anchor !== view.anchor || detail !== view.detail) setView({ selected, anchor, detail })
  }
  useOrganizer.setState({ library, filter: changed ? filter : previous.filter })
  if (library !== previous.library) persist(library)
}

export function setPersonalFilter(filter: Mark) {
  // The sidebar's All tasks button uses the shared empty mark directly.
  if (filter === emptyMark) selectView('', '')
  update(useOrganizer.getState().library, filter)
}

export function toggleFavorite(id: string) {
  const { library, filter } = useOrganizer.getState()
  const mark = library.marks.get(id) ?? emptyMark
  update(withMark(library, id, { ...mark, favorite: !mark.favorite }), filter)
}

export function saveOrganizer(catalog: Catalog, value: Mark, taskId?: string) {
  const { library, filter } = useOrganizer.getState()
  const next = withCatalog(library, catalog)
  const normalize = normalizeMark(next)
  if (taskId) update(withMark(next, taskId, normalize(value)), normalize(filter))
  else update(next, normalize(value))
}

// Only rebuild the list selector for personal edits when a filter is active.
export function usePersonalFilter() {
  const filter = useOrganizer(state => state.filter)
  const { mini } = useMiniMode()
  const { folders, current, period: selected } = useSmart()
  const period = mini ? '' : selected
  const folder = mini ? undefined : folders.find(item => item.id === current)
  const day = useCalendarDay(!!(period || folder?.period))
  const marks = useOrganizer(state => isMarked(state.filter) || folder ? state.library.marks : null)
  const include = useMemo(() => {
    const test = folder || period ? matcher(folder, period, new Date(day)) : undefined
    if (!test && !marks) return undefined
    return (id: string) => {
      const mark = marks?.get(id)
      if (marks && !matchesMark(mark, filter)) return false
      if (!test) return true
      // The list selector invokes this only when listRevision (or a dynamic sort) changes.
      const task = useTaskStore.getState().tasks[id]
      return !!task && test(task, mark)
    }
  }, [marks, filter, folder, period, day])
  return { filter, include, viewKey: `${folder?.id ?? ''}:${period}` }
}

export function useFavoriteCount() {
  const marks = useOrganizer(state => state.library.marks)
  const revision = useTaskStore(state => state.listRevision)
  return useMemo(() => {
    const { tasks } = useTaskStore.getState()
    let count = 0
    for (const [id, mark] of marks) if (mark.favorite && tasks[id] && !tasks[id]!.trashed) count++
    return count
  }, [marks, revision])
}

// Mounted by the sidebar, also while the workspace is showing another page.
export function connectOrganizer() {
  const reset = useView.subscribe((state, prev) => {
    if (state.allRevision !== prev.allRevision || (state.filter === 'trash' && prev.filter !== 'trash')) {
      if (isMarked(useOrganizer.getState().filter)) setPersonalFilter(emptyMark)
      selectView('', '')
    }
  })
  function prune({ sequence, tasks }: ReturnType<typeof useTaskStore.getState>) {
    if (sequence < 0) return
    const { library } = useOrganizer.getState()
    let marks: Map<string, Mark> | undefined
    for (const id of library.marks.keys()) {
      if (Object.hasOwn(tasks, id)) continue // Keep marks in the recycle bin until permanent deletion.
      marks ??= new Map(library.marks)
      marks.delete(id)
    }
    if (marks) {
      const next = { ...library, marks }
      useOrganizer.setState({ library: next })
      persist(next)
    }
  }
  prune(useTaskStore.getState())
  const stop = useTaskStore.subscribe((state, prev) => { if (state.ids !== prev.ids) prune(state) })
  return () => { stop(); reset() }
}
