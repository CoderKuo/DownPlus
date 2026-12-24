import { create } from 'zustand'
import type { Filter, TaskAction } from '@/lib/tasks'

export type Page = 'tasks' | 'settings' | 'plugins' | 'subscriptions' | 'cloud' | 'toolbox'
export type Confirmation = Extract<TaskAction, 'UpdateURL' | 'SetPolicy' | 'TryResume' | 'Restart' | 'Remove'
  | 'Cancel' | 'Trash' | 'Rename' | 'RemoveWithFile' | 'OpenFile' | 'Schedule' | 'SetPriority' | 'FinishSeeding'>
export type BatchAction = Extract<TaskAction, 'Pause' | 'Resume' | 'Retry' | 'Cancel' | 'SetPriority' | 'Trash' | 'Restore' | 'Remove' | 'RemoveWithFile'>
export type Modal = { kind: 'Create'; initial?: string } | { kind: 'SetGlobalSpeedLimit' }
  | { kind: Confirmation | 'SetSpeedLimit'; id: string }
  | { kind: 'Import' } | { kind: 'Export'; ids: string[] } | { kind: 'BatchRename'; ids: string[] }
  | { kind: 'Batch'; action: Extract<BatchAction, Confirmation>; ids: string[]; skipped: number }

interface ViewState {
  page: Page
  toolRequest?: { index: number }
  shareRequest: string[] | null
  allRevision?: number
  query: string
  filter: Filter
  detail: string | null
  menu: { id: string; x: number; y: number; expanded?: boolean } | null
  selected: ReadonlySet<string>
  anchor: string | null
  batchBusy: boolean
  modal: Modal | null
  notice: { message: string; error: boolean } | null
  busy: Record<string, boolean>
}

export const useView = create<ViewState>(() => ({
  page: 'tasks', shareRequest: null, query: '', filter: 'all', detail: null, menu: null, modal: null, notice: null, busy: {},
  selected: new Set<string>(), anchor: null, batchBusy: false,
}))
export const setView = useView.setState
export const clearSelection = () => setView({ selected: new Set(), anchor: null })

// 搜索、分类、页面发生切换时，禁止对不可见的旧选区执行批量操作。
useView.subscribe((state, prev) => {
  if (state.query !== prev.query || state.filter !== prev.filter || state.page !== prev.page) {
    if (state.selected.size || state.anchor) clearSelection()
  }
})
export const notify = (message: string, error = false) => setView({ notice: { message, error } })
export const newTask = () => setView({ menu: null, modal: { kind: 'Create' } })
export const allTasks = () => setView({ allRevision: (useView.getState().allRevision ?? 0) + 1, page: 'tasks', query: '', filter: 'all', detail: null, menu: null })
