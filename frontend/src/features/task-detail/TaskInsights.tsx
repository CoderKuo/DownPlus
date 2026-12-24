import { useEffect, useState, type ReactNode } from 'react'
import { ArrowDown, ArrowUp, ChevronLeft, ChevronRight, RefreshCw } from 'lucide-react'
import { IconButton } from '@/components/ui/button'
import { useSelectionMark } from '@/components/ui/selection-mark'
import { formatSpeedLimit } from '@/lib/speed'
import { getLocale } from '@/i18n'
import { protocolOf, routeNames } from '@/lib/tasks'
import { errorText, formatBytes } from '@/lib/utils'
import { desktop, type TaskDetails } from '@/services/desktop'
import { useTaskStore } from '@/stores/tasks'
import { ConnectionSetting, TransferPanel } from './TransferPanel'
import type { Task } from '@/types/task'

const tabs = { basic: '基本信息', files: '文件', speed: '速度', pieces: '分片', connections: '连接', trackers: 'Tracker', logs: '日志' }
export type Tab = keyof typeof tabs

export function DetailTabs({ task, current, change }: { task: Task; current: Tab; change: (tab: Tab) => void }) {
  const protocol = protocolOf(task)
  const mark = useSelectionMark('line')
  const visible = (Object.keys(tabs) as Tab[]).filter(tab => {
    if (tab === 'files' || tab === 'trackers') return protocol === 'bt'
    if (tab === 'pieces') return protocol === 'bt' || protocol === 'http'
    return true
  })
  return <div className="detail-tabs" role="tablist" aria-label="详情分页">
    {visible.map((tab, index) => <button type="button" key={tab} role="tab" id={`tab-${tab}`}
      aria-controls="detail-panel" aria-selected={tab === current} tabIndex={tab === current ? 0 : -1}
      onClick={() => change(tab)} onKeyDown={event => {
        const position = { ArrowLeft: index - 1, ArrowRight: index + 1, Home: 0, End: visible.length - 1 }
        if (!(event.key in position)) return
        event.preventDefault()
        const next = visible[(position[event.key as keyof typeof position] + visible.length) % visible.length]!
        change(next)
        document.getElementById(`tab-${next}`)?.focus()
      }}>{tabs[tab]}{mark(tab === current)}</button>)}
  </div>
}

const pageSize = 30
function DetailList<Item>({ items, empty, render }: { items: Item[]; empty: string; render: (item: Item) => ReactNode }) {
  const [page, setPage] = useState(0)
  if (!items.length) return <p className="insight-note">{empty}</p>
  const pages = Math.ceil(items.length / pageSize)
  const index = Math.min(page, pages - 1)
  return <>
    {pages > 1 && <div className="page-controls flex items-center gap-2">
      <span className="mr-auto">共 {items.length} 项</span>
      <IconButton size="xs" label="上一页" disabled={!index} onClick={() => setPage(index - 1)}><ChevronLeft size={16} /></IconButton>
      {index + 1} / {pages}
      <IconButton size="xs" label="下一页" disabled={index === pages - 1} onClick={() => setPage(index + 1)}><ChevronRight size={16} /></IconButton>
    </div>}
    <ol className="insight-list">
      {items.slice(index * pageSize, (index + 1) * pageSize).map((item, row) => <li key={row}>{render(item)}</li>)}
    </ol>
  </>
}

// 仅在速度页开启 1 Hz 采样，历史不超过 60 点，不依赖进度事件的频率。
const sampleCount = 60
function readRates(id: string) {
  const task = useTaskStore.getState().tasks[id]
  return { down: task?.speed ?? 0, up: task?.uploadSpeed ?? 0 }
}

function SpeedChart({ task }: { task: Task }) {
  const [samples, setSamples] = useState(() => [readRates(task.id)])
  const bt = protocolOf(task) === 'bt'
  useEffect(() => {
    const timer = window.setInterval(() => {
      const point = readRates(task.id)
      setSamples(previous => [...previous.slice(1 - sampleCount), point])
    }, 1000)
    return () => window.clearInterval(timer)
  }, [task.id])
  const max = Math.max(...samples.map(item => Math.max(item.down, item.up)), task.speed, task.uploadSpeed ?? 0)
  const y = (rate: number) => 110 - 106 * rate / (max || 1)
  const points = (key: 'up' | 'down') => samples.map((item, i) => {
    const x = 297 * (sampleCount - samples.length + i) / (sampleCount - 1)
    return `${x},${y(item[key])}`
  }).join(' ')
  return <>
    <div className="chart-rates flex gap-5">
      <div><span><ArrowDown size={14} />下载速度</span><b>{formatBytes(task.speed)}/s</b></div>
      {bt && <div><span><ArrowUp size={14} />上传速度</span><b>{formatBytes(task.uploadSpeed ?? 0)}/s</b></div>}
    </div>
    <figure className="rate-chart">
      <figcaption>峰值 {formatBytes(max)}/s</figcaption>
      <svg viewBox="0 0 300 114" preserveAspectRatio="none" role="img" aria-label={bt ? '实时下载及上传曲线' : '实时下载曲线'}>
        <path d="M0 4H300 M0 39H300 M0 75H300 M0 110H300" stroke="var(--line)" strokeDasharray="3 3" />
        <polyline points={points('down')} stroke="var(--brand)" />
        <circle cx={297} cy={y(samples.at(-1)!.down)} r={2.5} fill="var(--brand)" />
        {bt && <>
          <polyline points={points('up')} stroke="var(--seed)" />
          <circle cx={297} cy={y(samples.at(-1)!.up)} r={2.5} fill="var(--seed)" />
        </>}
      </svg>
      <div className="flex justify-between"><span>最近 60 秒</span><span>现在</span></div>
    </figure>
    <dl className="detail-info">
      <div><dt>单任务限速</dt><dd>{formatSpeedLimit(task.speedLimit)}</dd></div>
      {bt && <><div><dt>上传限速</dt><dd>{formatSpeedLimit(task.uploadLimit)}</dd></div>
        <div><dt>累计上传</dt><dd>{formatBytes(task.uploaded ?? 0)}</dd></div></>}
    </dl>
    {protocolOf(task) === 'http' && <TransferPanel task={task} />}
  </>
}

const blockSize = 4 * 1024 ** 2 // internal/task.BlockSize，与请求分段大小无关。
const eventDate = new Intl.DateTimeFormat('zh-CN', { dateStyle: 'short', timeStyle: 'medium' })
function StoredDetails({ task, logs }: { task: Task; logs: boolean }) {
  const [data, setData] = useState<TaskDetails>()
  const [loading, setLoading] = useState(false)
  const [error, setError] = useState('')
  const [refresh, setRefresh] = useState(0)
  const [cursors, setCursors] = useState([0])
  const first = cursors.at(-1)!
  useEffect(() => {
    let disposed = false
    setError('')
    setLoading(true)
    // 日志与检查点只在打开、状态变化或显式刷新时拉取，不随每个字节增量重读数据库。
    const request = first === 0 ? desktop.Details(task.id) : desktop.BlockPage(task.id, first)
    void request.then(result => {
      if (!disposed) setData(result)
    }).catch(error => {
      if (!disposed) setError(errorText(error))
    }).finally(() => {
      if (!disposed) setLoading(false)
    })
    return () => { disposed = true }
  }, [task.id, task.status, refresh, first])
  const blocks = data?.blocks ?? []
  return <>
    {!logs && <TransferPanel task={task} map />}
    <div className="flex items-center justify-between">
      <b className="font-medium">{logs ? '任务运行记录' : '逻辑校验块'}</b>
      <IconButton size="xs" label={logs ? '刷新日志' : '刷新校验块'} disabled={loading} onClick={() => { setCursors([0]); setRefresh(refresh + 1) }}>
        <RefreshCw size={15} className={loading ? 'animate-spin' : ''} />
      </IconButton>
    </div>
    {error && <p role="alert" className="text-danger">{error}</p>}
    {data && (logs ? <DetailList items={data.events ?? []} empty="暂无运行记录" render={item => <>
      <time>{eventDate.format(item.at)}</time><p>{item.message}</p>
    </>} /> : <>
      <p className="insight-note">{task.segmented ? '已启用网络分段' : '未启用网络分段'}，当前 {task.connections ?? 0} 个活跃请求。</p>
      <p className="insight-note">每块 4 MiB，独立于网络分段。以下为已保存的有效字节区间（含首尾），未记录的区间不计入。</p>
      {task.status === 'verifying' && <p className="text-brand">正在校验本地数据…</p>}
      {task.issue === 'digest' && <p className="text-warning">文件校验未通过，请核对资源与校验值。</p>}
      {(cursors.length > 1 || data.hasMore) && <div className="page-controls flex items-center gap-2">
        <IconButton size="xs" label="上一页" disabled={loading || cursors.length === 1} onClick={() => { setData(undefined); setCursors(cursors.slice(0, -1)) }}><ChevronLeft size={16} /></IconButton>
        <span>{cursors.length}</span>
        <IconButton size="xs" label="下一页" disabled={loading || !data.hasMore || !blocks.length} onClick={() => { setData(undefined); setCursors([...cursors, blocks.at(-1)!.index + 1]) }}><ChevronRight size={16} /></IconButton>
      </div>}
      <DetailList items={blocks} empty="暂无已保存的校验块" render={({ index, length }) => {
        const from = index * blockSize
        const expected = task.total < 0 ? blockSize : Math.min(blockSize, task.total - from)
        return <><div className="flex items-center justify-between">
          <span>块 {index + 1}</span><span>{length === expected ? '完整' : '部分'} · {formatBytes(length)}</span>
        </div><small>{from.toLocaleString(getLocale())} – {(from + length - 1).toLocaleString(getLocale())} B</small></>
      }} />
    </>)}
  </>
}

export function TaskInsights({ task, tab }: { task: Task; tab: Exclude<Tab, 'basic'> }) {
  const bt = task.bt
  if (tab === 'speed') return <SpeedChart task={task} />
  if (tab === 'logs' || (tab === 'pieces' && protocolOf(task) === 'http')) return <StoredDetails key={`${tab}:${task.status}`} task={task} logs={tab === 'logs'} />
  if (tab === 'connections' && protocolOf(task) !== 'bt') return <><dl className="detail-info">
    <div><dt>活跃请求</dt><dd>{task.connections ?? 0} 个</dd></div>
    {task.route && <div><dt>连接方式</dt><dd>{routeNames[task.route]}</dd></div>}
    {protocolOf(task) === 'http' && <>
      <div><dt>最大连接数</dt><dd>{task.maxConnections || '自动'}</dd></div>
      <div><dt>分段下载</dt><dd>{task.segmented ? '已启用' : '未启用'}</dd></div>
      <div><dt>下载镜像</dt><dd>{task.mirrors?.length ?? 0} 个</dd></div>
    </>}
  </dl>{protocolOf(task) === 'http' && <><ConnectionSetting task={task} /><TransferPanel task={task} /></>}</>
  if (!bt) return <p className="insight-note">尚未获取种子元数据</p>
  if (tab === 'pieces') return <>
    <div className="flex items-center justify-between">已完成分片<b>{bt.completedPieces} / {bt.pieces}</b></div>
    <div className="track" role="progressbar" aria-label="分片完成数" aria-valuenow={bt.completedPieces} aria-valuemax={bt.pieces}>
      <div style={{ width: `${bt.pieces ? 100 * bt.completedPieces / bt.pieces : 0}%` }} />
    </div>
    <dl className="detail-info"><div><dt>Info Hash</dt><dd className="hash">{bt.hash}</dd></div></dl>
  </>
  if (tab === 'files') return <DetailList items={bt.files ?? []} empty="暂无文件信息" render={file => <>
    <p>{file.path}</p>
    <small className="flex justify-between gap-2"><span>{formatBytes(file.downloaded)} / {formatBytes(file.size)}</span>
      <span>{['已跳过', '低优先级', '普通优先级', '高优先级'][file.priority] ?? '—'}</span></small>
  </>} />
  if (tab === 'trackers') return <DetailList items={bt.trackers ?? []} empty="未提供 Tracker 地址" render={tracker => tracker} />
  return <>
    <div className="flex gap-4"><span>做种者 {bt.seeds}</span><span>下载者 {bt.leeches}</span></div>
    <DetailList items={bt.peers ?? []} empty="当前没有连接的用户" render={peer => peer} />
  </>
}
