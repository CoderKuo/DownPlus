import { useCallback, useEffect, useRef, useState } from 'react'
import { CirclePlus, LoaderCircle, Pause, Play, RefreshCw, RotateCw } from 'lucide-react'
import { Button, IconButton } from '@/components/ui/button'
import { formatBytes } from '@/lib/utils'
import { fleet, problemCode, type FleetNode, type RemoteAction, type RemoteTask } from './bridge'
import { Problem } from './Problem'

const statusNames: Record<string, string> = {
  queued: '排队中', connecting: '连接中', downloading: '下载中', verifying: '校验中', pausing: '暂停中',
  paused: '已暂停', failed: '下载失败', needs_action: '待处理', retry_wait: '等待重试', completed: '已完成',
  seeding: '做种中', processing: '处理中', scheduled: '定时等待', cancelled: '已取消',
}

function progress(task: RemoteTask) {
  if (task.total < 0) return null
  if (!task.total) return 0
  return Math.min(100, Math.floor(task.downloaded * 1000 / task.total) / 10)
}
function actionFor(task: RemoteTask): RemoteAction | undefined {
  if (task.status === 'paused') return 'resume'
  if (task.status === 'failed' || task.status === 'needs_action') return 'retry'
  if (task.status !== 'completed' && task.status !== 'cancelled') return 'pause'
}
function actionLabel(action: RemoteAction) {
  return action === 'pause' ? '暂停' : action === 'resume' ? '恢复' : '重试'
}

export function RemoteTasks({ node, focus, create }: { node: FleetNode; focus?: string; create: () => void }) {
  const [tasks, setTasks] = useState<RemoteTask[]>()
  const [error, setError] = useState('')
  const [pending, setPending] = useState<Record<string, boolean>>({})
  const [refreshing, setRefreshing] = useState(false)
  const selected = useRef<HTMLElement>(null)
  const revealed = useRef(false)
  useEffect(() => {
    if (!selected.current || revealed.current) return
    revealed.current = true
    selected.current.scrollIntoView({ block: 'nearest' })
    selected.current.focus({ preventScroll: true })
  }, [tasks])
  const [notice, setNotice] = useState('')
  const sequence = useRef(0)
  const refreshingRef = useRef(false)
  const errorRef = useRef(error)
  const cancelRequest = useRef<(() => void) | undefined>(undefined)
  refreshingRef.current = refreshing
  errorRef.current = error
  const load = useCallback(async () => {
    const current = ++sequence.current
    refreshingRef.current = true
    setRefreshing(true); setError('')
    const request = fleet.tasks(node.id)
    cancelRequest.current = request.cancel ? () => { void request.cancel?.() } : undefined
    try {
      const next = await request
      if (current === sequence.current) setTasks(next)
    } catch (e) {
      if (current === sequence.current) { setTasks(undefined); setError(problemCode(e)) }
    } finally {
      if (current === sequence.current) { refreshingRef.current = false; setRefreshing(false) }
    }
  }, [node.id])
  useEffect(() => {
    void load()
    const timer = window.setInterval(() => {
      if (!document.hidden && !refreshingRef.current && !errorRef.current) void load()
    }, 5000)
    return () => { window.clearInterval(timer); ++sequence.current; cancelRequest.current?.(); cancelRequest.current = undefined }
  }, [load])
  async function action(task: RemoteTask, operation: RemoteAction) {
    if (pending[task.id]) return
    setPending(old => ({ ...old, [task.id]: true })); setError(''); setNotice('')
    try { await fleet.action(node.id, task.id, operation); setNotice(`${actionLabel(operation)}请求已提交`); await load() }
    catch (e) { setError(problemCode(e)) }
    finally { setPending(old => ({ ...old, [task.id]: false })) }
  }
  if (error && !tasks) return <div className="fleet-remote-error"><Problem code={error} /><Button size="sm" variant="outline" onClick={() => void load()}>重试</Button></div>
  return <div className="fleet-remote">
    <header className="fleet-task-head">
      <div><h4>节点任务</h4><p>{tasks ? `共 ${tasks.length} 个任务` : '正在获取任务…'}</p></div>
      <div className="flex gap-1"><IconButton label="刷新任务" disabled={refreshing} onClick={() => void load()}><RefreshCw size={15} className={refreshing ? 'animate-spin' : ''} /></IconButton>
        <Button size="sm" variant="outline" onClick={create}><CirclePlus size={15} />提交任务</Button></div>
    </header>
    {notice && <div className="fleet-notice" role="status">{notice}</div>}
    {focus && tasks && !tasks.some(t => t.id === focus) && <div className="fleet-problem" role="alert">搜索结果中的任务已不在此节点。</div>}
    {!tasks ? <div className="fleet-task-loading"><LoaderCircle size={17} className="animate-spin" />正在加载节点任务…</div> : tasks.length === 0 ? <div className="fleet-task-empty">此节点暂无任务。</div> : <div className="fleet-task-list">
      {tasks.map(task => {
        const actionName = actionFor(task)
        const percent = progress(task)
        return <article className="fleet-task" key={task.id} data-state={task.status} data-located={task.id === focus || undefined}
          ref={task.id === focus ? selected : undefined} tabIndex={task.id === focus ? -1 : undefined}>
          <div className="fleet-task-main"><strong title={task.name}>{task.name}</strong><span className="fleet-status">{statusNames[task.status] ?? task.status}</span></div>
          <div className="fleet-task-meta"><span>{formatBytes(task.downloaded)}{task.total >= 0 && ` / ${formatBytes(task.total)}`}</span><span>{task.speed > 0 ? `${formatBytes(task.speed)}/s` : '—'}</span></div>
          <div className="fleet-track" role="progressbar" aria-label="下载进度" aria-valuenow={percent ?? undefined}>{percent === null ? task.status === 'downloading' && <i /> : <i style={{ width: `${percent}%` }} />}</div>
          {actionName && <IconButton label={actionLabel(actionName)} disabled={pending[task.id]} onClick={() => void action(task, actionName)}>
            {pending[task.id] ? <LoaderCircle size={15} className="animate-spin" /> : actionName === 'pause' ? <Pause size={15} /> : actionName === 'resume' ? <Play size={15} /> : <RotateCw size={15} />}
          </IconButton>}
        </article>
      })}
    </div>}
    {error && tasks && <Problem code={error} />}
  </div>
}
