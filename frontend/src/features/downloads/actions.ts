import { Ban, CalendarClock, CirclePause, Copy, FileMinus2, FileX2, FolderOpen, Gauge, Link2, ListOrdered,
  MapPin, Pencil, Play, RefreshCw, RotateCw, ShieldCheck, SlidersHorizontal, SquareArrowOutUpRight,
  Trash2, TriangleAlert, Undo2, X, type LucideIcon } from 'lucide-react'
import { menuActionsFor, type TaskAction } from '@/lib/tasks'
import { errorText } from '@/lib/utils'
import type { Task } from '@/types/task'
import { desktop } from '@/services/desktop'
import { useTaskStore } from '@/stores/tasks'
import { notify, setView, useView, type BatchAction } from '@/stores/view'

export const actions = {
  Pause: { label: '暂停下载', Icon: CirclePause },
  FinishSeeding: { label: '结束做种', Icon: Ban },
  Resume: { label: '继续下载', Icon: Play },
  Retry: { label: '重试下载', Icon: RotateCw },
  UpdateURL: { label: '更新地址续传', Icon: Link2 },
  Recheck: { label: '重新校验', Icon: ShieldCheck },
  Relocate: { label: '重新定位临时文件', Icon: MapPin },
  SetPolicy: { label: '修改续传模式', Icon: SlidersHorizontal },
  TryResume: { label: '尝试继续', Icon: TriangleAlert },
  Restart: { label: '重新下载', Icon: RefreshCw },
  Keep: { label: '保留任务', Icon: X },
  OpenFolder: { label: '打开所在目录', Icon: FolderOpen },
  OpenFile: { label: '打开文件', Icon: SquareArrowOutUpRight },
  CopyURL: { label: '复制下载链接', Icon: Copy },
  Rename: { label: '重命名', Icon: Pencil },
  SetPriority: { label: '设置下载优先级', Icon: ListOrdered },
  SetSpeedLimit: { label: '设置限速', Icon: Gauge },
  Schedule: { label: '定时下载', Icon: CalendarClock },
  Cancel: { label: '取消下载', Icon: Ban },
  Trash: { label: '移入回收站', Icon: Trash2 },
  Restore: { label: '还原任务', Icon: Undo2 },
  Remove: { label: '移除记录', Icon: FileMinus2 },
  RemoveWithFile: { label: '删除任务及文件', Icon: FileX2 },
} satisfies Record<TaskAction, { label: string; Icon: LucideIcon }>

export function taskActionLabel(task: Task, action: TaskAction) {
  if (action === 'Pause' && task.status === 'seeding') return '暂停做种'
  if (action === 'Resume' && task.status === 'scheduled') return '立即开始'
  if (action === 'Resume' && task.seed && task.total > 0 && task.downloaded === task.total) return '继续做种'
  return actions[action].label
}

function available(id: string, action: TaskAction) {
  const task = useTaskStore.getState().tasks[id]
  return task && !useView.getState().busy[id] && menuActionsFor(task).includes(action) ? task : null
}

export async function act(id: string, action: TaskAction) {
  setView({ menu: null })
  const task = available(id, action)
  if (!task || useView.getState().batchBusy) return
  switch (action) {
    case 'Keep':
      setView({ detail: null })
      notify('任务和已有进度已保留，可稍后处理。')
      return
    case 'CopyURL':
      try {
        await navigator.clipboard.writeText(task.url)
        notify('已复制下载链接。')
      } catch {
        notify('无法写入剪贴板，请在详情中手动复制。', true)
      }
      return
    case 'FinishSeeding':
    case 'UpdateURL': case 'SetPolicy': case 'Restart': case 'Remove': case 'TryResume':
    case 'Cancel': case 'Rename': case 'SetPriority': case 'SetSpeedLimit': case 'Schedule':
    case 'Trash': case 'RemoveWithFile': case 'OpenFile':
      setView({ modal: { kind: action, id } })
      return
  }
  setView(state => ({ busy: { ...state.busy, [id]: true } }))
  try {
    await desktop[action](id)
    if (action === 'Restore' && useView.getState().detail === id) setView({ detail: null })
  } catch (error) {
    notify(errorText(error), true)
  } finally {
    setView(state => {
      const busy = { ...state.busy }
      delete busy[id]
      return { busy }
    })
  }
}

function batchTask(id: string, action: BatchAction) {
  const task = available(id, action)
  // 仅在回收站提供批量永久移除。确认过程中如果已被还原，不能再删除它。
  return (action === 'Remove' || action === 'RemoveWithFile') && !task?.trashed ? null : task
}

export function batchAction(action: BatchAction, selection: string[]) {
  if (useView.getState().batchBusy) return
  const ids = selection.filter(id => batchTask(id, action))
  const skipped = selection.length - ids.length
  if (!ids.length) {
    notify(action === 'Trash' ? '请先暂停选中的活动任务，再移入回收站。' : '没有可执行此操作的任务。', true)
    return
  }
  if (action === 'Pause' || action === 'Resume' || action === 'Retry' || action === 'Restore') {
    void runBatch(action, ids, skipped)
  } else setView({ menu: null, modal: { kind: 'Batch', action, ids, skipped } })
}

// 限制在途调用，不一次性创建数万个 Promise。执行时复查状态，失败项保留选择。
export async function runBatch(action: BatchAction, ids: string[], skipped: number, priority: -1 | 0 | 1 = 0) {
  if (useView.getState().batchBusy) return
  setView({ batchBusy: true })
  const succeeded = new Set<string>()
  let cursor = 0
  let failed = 0
  let problem = ''
  async function worker() {
    while (cursor < ids.length) {
      const id = ids[cursor++]!
      const task = batchTask(id, action)
      if (!task) {
        skipped++
        continue
      }
      try {
        if (action === 'SetPriority') await desktop.SetPriority(id, priority)
        else await desktop[action](id)
        succeeded.add(id)
      } catch (error) {
        failed++
        problem ||= `${task.name}：${errorText(error)}`
      }
    }
  }
  try {
    await Promise.all(Array.from({ length: Math.min(4, ids.length) }, worker))
    setView(state => {
      const selected = new Set(state.selected)
      for (const id of succeeded) selected.delete(id)
      const close = action === 'Trash' || action === 'Restore' || action === 'Remove' || action === 'RemoveWithFile'
      return { selected, anchor: null, detail: close && state.detail && succeeded.has(state.detail) ? null : state.detail }
    })
    notify(`${actions[action].label}：成功 ${succeeded.size} 项` + (skipped ? `，跳过 ${skipped} 项` : '') +
      (failed ? `，失败 ${failed} 项。${problem}` : ''), failed > 0)
  } finally {
    setView({ batchBusy: false })
  }
}
