import { memo, useEffect, useState, type DragEvent, type MouseEvent, type RefObject } from 'react'
import { ArrowUp, Ellipsis, File, FileArchive, FileAudio, FileCode, FileImage, FileText, Film, GripVertical, MonitorDown } from 'lucide-react'
import { IconButton } from '@/components/ui/button'
import { actionsFor, categoryOf, groupFor, priorityName, progressOf, reasons, remaining, routeNames, statusNames } from '@/lib/tasks'
import { moveTarget, type Column } from '@/lib/tasks-list'
import { errorText, formatBytes, sourceHost } from '@/lib/utils'
import { desktop } from '@/services/desktop'
import { useTaskStore } from '@/stores/tasks'
import { notify, setView, useView } from '@/stores/view'
import type { Task } from '@/types/task'
import { act, actions, taskActionLabel } from './actions'
import { selectRow } from './SelectionBar'
import { TaskBadges, TaskMarks } from '../personal/TaskMarks'
import { TaskThumbnail } from '@/features/preview/TaskThumbnail'

const fileIcons = { video: Film, archive: FileArchive, audio: FileAudio, document: FileText, image: FileImage, other: File }
function fileIcon(name: string) {
  if (/\.(exe|iso|msi|dmg|apk)$/i.test(name)) return MonitorDown
  if (/\.(json|js|html|css)$/i.test(name)) return FileCode
  return fileIcons[categoryOf(name)]
}

export function FileIcon({ name }: { name: string }) {
  const Icon = fileIcon(name)
  return <span className="file-icon"><Icon size={20} /></span>
}

export function TaskProgress({ task }: { task: Task }) {
  const percent = progressOf(task)
  const size = formatBytes(task.downloaded) + ' / ' + formatBytes(task.total)
  return <div className="task-progress min-w-0">
    <div className="progress-text flex items-center justify-between gap-2 text-xs">
      <span className="truncate" title={size}>{size}</span>
      <b>{percent === null ? '—' : `${percent}%`}</b>
    </div>
    <div className="track" role="progressbar" aria-label="下载进度" aria-valuenow={percent ?? undefined} aria-valuetext={size}>
      {percent !== null ? <div style={{ width: `${percent}%` }} /> : task.status === 'downloading' && <div className="indeterminate" />}
    </div>
  </div>
}

export function RetryCountdown({ retry }: { retry: NonNullable<Task['retry']> }) {
  const [now, setNow] = useState(() => Date.now())
  useEffect(() => {
    const tick = window.setInterval(() => setNow(Date.now()), 1000)
    return () => window.clearInterval(tick)
  }, [])
  const seconds = Math.ceil((retry.at - now) / 1000)
  const wait = seconds <= 0 ? '即将重试' : seconds < 60 ? `${seconds} 秒后` : `${Math.ceil(seconds / 60)} 分钟内`
  return <span className="tabular-nums" title={`第 ${retry.attempt} 次重试，最多 ${retry.limit} 次`}>{wait} · {retry.attempt}/{retry.limit}</span>
}
const when = new Intl.DateTimeFormat('zh-CN', { dateStyle: 'short', timeStyle: 'short' })

interface RowProps {
  id: string
  ids: string[]
  onEdit: (id: string) => void
  columns?: Column[]
  drag?: RefObject<string | null>
  card?: boolean
  previewSelected?: boolean
}

async function move(id: string, target: string, after: boolean) {
  const { tasks, queue } = useTaskStore.getState()
  if ((tasks[id]?.priority ?? 0) !== (tasks[target]?.priority ?? 0)) {
    notify('只能在相同优先级的任务之间调整队列。', true)
    return
  }
  const before = moveTarget(tasks, queue, id, target, after)
  if (before === null) return
  try { await desktop.MoveBefore(id, before) } catch (error) { notify(errorText(error), true) }
}

export const TaskRow = memo(function TaskRow({ id, ids, columns, drag, onEdit, card, previewSelected }: RowProps) {
  function lowerHalf(event: DragEvent) {
    const rect = event.currentTarget.getBoundingClientRect()
    return card ? event.clientX >= rect.left + rect.width / 2 : event.clientY >= rect.top + rect.height / 2
  }
  const task = useTaskStore(state => state.tasks[id])
  const active = useView(state => state.detail === id || state.menu?.id === id)
  const selected = useView(state => previewSelected ?? state.selected.has(id))
  const busy = useView(state => state.batchBusy || state.busy[id])
  const [drop, setDrop] = useState<'before' | 'after' | null>(null)
  if (!task) return null
  const choices = actionsFor(task)
  const quick = choices.slice(0, 1)
  if (choices.includes('UpdateURL') && !quick.includes('UpdateURL')) quick.push('UpdateURL')
  else if (!quick.includes('OpenFolder') && choices.includes('OpenFolder')) quick.push('OpenFolder')
  const route = task.route && routeNames[task.route]
  const source = task.status === 'connecting' && route ? `正在连接 · ${route}` : task.bt ? 'BitTorrent' : sourceHost(task.url)
  const secondary = task.error || reasons[task.issue] || (task.status === 'scheduled' && task.startAt ? when.format(task.startAt) : source)
  const queued = task.status === 'queued' ? drag : undefined
  const fullMenu = task.status !== 'completed' || !!task.trashed
  function showDetails(event: MouseEvent) {
    if (event.ctrlKey || event.metaKey || event.shiftKey) selectRow(id, ids, event.shiftKey)
    else setView({ detail: id })
  }
  function showMenu(event: MouseEvent) {
    event.preventDefault()
    event.stopPropagation()
    const rect = event.currentTarget.getBoundingClientRect()
    const pointer = event.type === 'contextmenu' && (event.clientX || event.clientY)
    setView({ menu: { id, x: pointer ? event.clientX : rect.right, y: pointer ? event.clientY : rect.bottom + 4,
      expanded: event.type === 'contextmenu' || fullMenu } })
  }
  const file = <div key="name" className="personal-file">
    <button type="button" className="task-file flex min-w-0 items-center gap-3 text-left" aria-label={`查看详情：${task.name}`}>
      {!card && <FileIcon name={task.name} />}
      <span className="min-w-0 flex-1">
        <b className="block truncate font-medium" title={task.name}>{task.name}</b>
        <span className="task-sub block truncate" title={secondary}>
          {!!task.priority && <span className="priority-hint">{priorityName(task.priority)}优先级 · </span>}{secondary}
        </span>
      </span>
      <TaskBadges id={id} />
    </button>
    {!task.trashed && <TaskMarks id={id} name={task.name} onEdit={onEdit} disabled={!!busy} />}
  </div>
  const status = <span key="status" className="task-status" title={secondary}>{statusNames[task.status]}</span>
  const upload = `${formatBytes(task.uploadSpeed ?? 0)}/s`
  const speed = task.status === 'downloading' ? `${formatBytes(task.speed)}/s` : '—'
  return <div className={card ? 'task-card' : 'task-grid task-row'} data-active={active} data-selected={selected} data-group={groupFor(task.status)}
    onClick={showDetails} onContextMenu={showMenu} data-drop={drop}
    onDragOver={event => {
      if (!queued?.current || queued.current === id || !event.dataTransfer.types.includes('application/x-downplus-task')) return
      event.preventDefault()
      event.dataTransfer.dropEffect = 'move'
      setDrop(lowerHalf(event) ? 'after' : 'before')
    }}
    onDragLeave={event => {
      if (!event.currentTarget.contains(event.relatedTarget as Node | null)) setDrop(null)
    }}
    onDrop={event => {
      if (!queued?.current || !event.dataTransfer.types.includes('application/x-downplus-task')) return
      event.preventDefault()
      event.stopPropagation()
      setDrop(null)
      void move(queued.current, id, lowerHalf(event))
      queued.current = null
    }}>
    <div className="selection-cell" onClick={event => event.stopPropagation()}>
      <input type="checkbox" aria-label={`选择：${task.name}`} checked={selected} disabled={busy}
        onChange={event => selectRow(id, ids, (event.nativeEvent as MouseEvent['nativeEvent']).shiftKey)} />
      {queued && <button type="button" className="queue-grip" aria-label={`调整队列：${task.name}`} disabled={busy}
        title="拖动或按上下键调整同优先级顺序" draggable={!busy}
        onDragStart={event => {
          queued.current = id
          event.dataTransfer.effectAllowed = 'move'
          event.dataTransfer.setData('application/x-downplus-task', id)
        }} onDragEnd={() => { queued.current = null }}
        onKeyDown={event => {
          if (event.key !== 'ArrowUp' && event.key !== 'ArrowDown') return
          event.preventDefault()
          const after = event.key === 'ArrowDown'
          const adjacent = ids[ids.indexOf(id) + (after ? 1 : -1)]
          if (adjacent) void move(id, adjacent, after)
        }}><GripVertical size={15} /></button>}
    </div>
    {card && <div className="card-cover" data-category={categoryOf(task.name)} aria-hidden>
      <TaskThumbnail task={task} className="card-thumbnail" fallback={<>
        <FileIcon name={task.name} />
        <small>{task.name.match(/\.([a-z0-9]{1,7})$/i)?.[1]?.toUpperCase()}</small>
      </>} />
    </div>}
    {columns ? columns.map(column => {
      switch (column) {
        case 'name': return file
        case 'status': return status
        case 'progress': return <TaskProgress key={column} task={task} />
        case 'size': return <span key={column}>{formatBytes(task.total)}</span>
        case 'speed': return <span key={column}>{speed}</span>
        case 'upload': return <span key={column}>{upload}</span>
        case 'eta': return <span key={column}>{remaining(task)}</span>
        case 'priority': return <span key={column}>{priorityName(task.priority)}</span>
        case 'created': return <span key={column}>{when.format(task.createdAt)}</span>
      }
    }) : <>
      {file}
      <TaskProgress task={task} />
      {status}
      {(!card || task.status === 'downloading' || task.status === 'seeding' || task.status === 'retry_wait') && <div className="task-speed min-w-0">
        <span className="flex items-center truncate">{task.status === 'retry_wait' && task.retry
          ? <RetryCountdown retry={task.retry} />
          : task.status === 'seeding' ? <><ArrowUp size={13} />{upload}</> : speed}</span>
        {task.status === 'downloading' && task.total >= 0 && task.speed > 0 && <span className="task-sub block truncate">剩余 {remaining(task)}</span>}
      </div>}
    </>}
    <div className="row-actions flex items-center justify-end" onClick={event => event.stopPropagation()}>
      {quick.map(action => {
        const { Icon } = actions[action]
        return <IconButton key={action} size="xs" label={taskActionLabel(task, action)} disabled={busy} onClick={() => void act(id, action)}>
          <Icon size={16} />
        </IconButton>
      })}
      <IconButton label="更多操作" size="xs" onClick={showMenu} aria-haspopup="menu"><Ellipsis size={18} /></IconButton>
    </div>
  </div>
})
