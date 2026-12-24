import { useEffect, useRef, useState } from 'react'
import { Call } from '@wailsio/runtime'
import { Activity, CircleCheck, CircleX, LoaderCircle, OctagonAlert, X } from 'lucide-react'
import { Button } from '@/components/ui/button'
import { formatBytes } from '@/lib/utils'

export interface LinkCheckResult { status: 'available' | 'unavailable' | 'unknown'; size?: number }
const invoke = <T,>(method: string, ...args: unknown[]) => Call.ByName(`main.TaskService.${method}`, ...args) as Promise<T>

export function LinkCheck({ links }: { links: string[] }) {
  const [results, setResults] = useState<LinkCheckResult[]>()
  const [busy, setBusy] = useState(false)
  const [failure, setFailure] = useState('')
  const active = useRef('')
  const seq = useRef(0)
  useEffect(() => {
    const previous = active.current
    active.current = ''
    if (previous) void invoke('CancelLinkCheck', previous).catch(() => {})
    setBusy(false); setResults(undefined); setFailure('')
    return () => { if (active.current) void invoke('CancelLinkCheck', active.current).catch(() => {}) }
  }, [links])
  async function check() {
    if (busy || !links.length) return
    const id = `${globalThis.crypto.randomUUID()}-${++seq.current}`
    active.current = id
    setBusy(true); setFailure(''); setResults(undefined)
    try {
      const value = await invoke<LinkCheckResult[]>('CheckLinks', id, links)
      if (active.current === id) setResults(value)
    } catch (error) {
      if (active.current === id) setFailure(String(error))
    } finally {
      if (active.current === id) { active.current = ''; setBusy(false) }
    }
  }
  function cancel() {
    const id = active.current
    if (!id) return
    active.current = ''
    setBusy(false)
    void invoke('CancelLinkCheck', id).catch(() => {})
  }
  return <section className="mt-3 rounded-lg border border-border bg-surface/60 p-3" aria-label="链接批量体检">
    <div className="flex items-center justify-between gap-3">
      <div className="flex items-center gap-2 text-xs text-secondary"><Activity size={15} className="text-brand" />仅检查当前输入；不会开始下载</div>
      {busy ? <Button size="sm" variant="outline" onClick={cancel}><X size={14} />取消检查</Button> :
        <Button size="sm" variant="outline" disabled={!links.length} onClick={() => void check()}><Activity size={14} />批量体检</Button>}
    </div>
    {failure && <p role="alert" className="mt-2 text-xs text-danger">检查未完成：{failure}</p>}
    {results && <ul className="mt-2 divide-y divide-border" aria-live="polite">
      {results.map((result, i) => <li key={`${i}-${links[i]}`} className="flex items-center gap-2 py-2 text-xs">
        {result.status === 'available' ? <CircleCheck size={14} className="shrink-0 text-success" /> : result.status === 'unavailable' ? <CircleX size={14} className="shrink-0 text-danger" /> : <OctagonAlert size={14} className="shrink-0 text-warning" />}
        <span className="min-w-0 flex-1 truncate" title={links[i]}>{links[i]}</span>
        <span className="shrink-0 text-muted">{result.status === 'available' ? '可访问' : result.status === 'unavailable' ? '可能失效' : '无法判断'}{result.size !== undefined && ` · ${formatBytes(result.size)}`}</span>
      </li>)}
    </ul>}
    {busy && <p role="status" className="mt-2 flex items-center gap-2 text-xs text-muted"><LoaderCircle size={13} className="animate-spin" />正在并发检查响应头…</p>}
  </section>
}
