import { useEffect } from 'react'
import { QueueEstimate } from '@/app/QueueEstimate'
import { ArrowDown, ArrowUp, Check, CircleAlert, Gauge, LoaderCircle, X } from 'lucide-react'
import { formatSpeedLimit } from '@/lib/speed'
import { formatBytes } from '@/lib/utils'
import { Button, IconButton } from '@/components/ui/button'
import { useTaskStore } from '@/stores/tasks'
import { setView, useView } from '@/stores/view'

export function StatusBar() {
  const { speed, upload, counts } = useTaskStore(state => state.summary)
  const concurrency = useTaskStore(state => state.concurrency)
  const limit = useTaskStore(state => state.globalSpeedLimit)
  const ready = useTaskStore(state => state.sequence >= 0)
  const syncing = useTaskStore(state => state.syncing)
  const error = useTaskStore(state => state.syncError)
  return <footer className="statusbar flex items-center gap-5 px-4 text-xs tabular-nums">
    <strong className="flex items-center gap-1" title="下载速度"><ArrowDown size={14} />{ready ? `${formatBytes(speed)}/s` : '—'}</strong>
    <strong className="upload-rate flex items-center gap-1" title="上传速度"><ArrowUp size={14} />{ready ? `${formatBytes(upload)}/s` : '—'}</strong>
    {ready && <>
      <span title={concurrency > 0 ? `最大并发下载数：${concurrency}` : undefined}>活动 {counts.downloading + counts.seeding}</span>
      <span>等待 {counts.queued}</span><span>已完成 {counts.completed}</span>
      {counts.seeding > 0 && <span>做种 {counts.seeding}</span>}
      {!error && <QueueEstimate />}
    </>}
    <Button variant="ghost" size="sm" className="global-limit ml-auto" data-limited={limit > 0}
      aria-haspopup="dialog" disabled={!ready || !!error}
      onClick={() => setView({ menu: null, modal: { kind: 'SetGlobalSpeedLimit' } })}>
      <Gauge size={14} />全局限速<span>{ready ? formatSpeedLimit(limit) : '—'}</span>
    </Button>
    <span className="flex items-center gap-1.5">
      {syncing ? <><LoaderCircle size={13} className="animate-spin" />同步中</>
        : error ? <><CircleAlert size={13} />同步中断</> : ready ? `共 ${counts.all} 个任务` : null}
    </span>
  </footer>
}

export function Notice() {
  const notice = useView(state => state.notice)
  useEffect(() => {
    if (!notice) return
    const timer = window.setTimeout(() => setView({ notice: null }), notice.error ? 8000 : 3500)
    return () => window.clearTimeout(timer)
  }, [notice])
  if (!notice) return null
  return <div className="notice flex items-center gap-2" role={notice.error ? 'alert' : 'status'}>
    {notice.error ? <CircleAlert className="shrink-0 text-danger" size={17} /> : <Check className="shrink-0 text-brand" size={17} />}
    <span>{notice.message}</span>
    <IconButton label="关闭提示" size="xs" onClick={() => setView({ notice: null })}><X size={15} /></IconButton>
  </div>
}
