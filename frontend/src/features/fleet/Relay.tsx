import { useEffect, useRef, useState, type FormEvent } from 'react'
import { ArrowDownToLine, ArrowUpRight, CheckCircle2, Link2, LoaderCircle, Monitor, RefreshCw, SendHorizontal } from 'lucide-react'
import { Button, IconButton } from '@/components/ui/button'
import { Select } from '@/components/ui/select'
import { Confirm } from '@/features/centers/shared'
import { statusNames } from '@/lib/tasks'
import { fleet, problemCode, type FleetNode, type RelayPreview, type RelaySource } from './bridge'
import { Problem } from './Problem'

function LocalTasks({ choose, selected }: { choose: (source?: RelaySource) => void; selected?: RelaySource }) {
  const [tasks, setTasks] = useState<RelaySource[]>()
  const [filter, setFilter] = useState('')
  const [attempt, refresh] = useState(0)
  const [error, setError] = useState('')
  const [limit, setLimit] = useState(30)
  useEffect(() => {
    let active = true
    queueMicrotask(async () => {
      if (!active) return
      try {
        const list = await fleet.sources()
        if (!Array.isArray(list)) throw new Error('fleet.response')
        if (active) setTasks(list)
      } catch (e) { if (active) setError(problemCode(e)) }
    })
    return () => { active = false }
  }, [attempt])
  const needle = filter.trim().toLowerCase()
  const matches = tasks?.filter(t => !needle || t.name.toLowerCase().includes(needle))
  return <div className="fleet-local">
    <div className="fleet-keyword">
      <label className="field"><input type="search" aria-label="筛选本机任务" placeholder="筛选本机任务" value={filter}
        onChange={e => { choose(); setFilter(e.target.value); setLimit(30) }} /></label>
      <IconButton label="刷新本机任务" disabled={!tasks && !error}
        onClick={() => { choose(); setTasks(undefined); setError(''); refresh(attempt + 1) }}>
        <RefreshCw size={15} className={!tasks && !error ? 'animate-spin' : ''} />
      </IconButton>
    </div>
    <Problem code={error} />
    {matches && (matches.length ? <div className="fleet-source-list" role="radiogroup" aria-label="选择本机任务">
      {matches.slice(0, limit).map(t => <label key={t.id}>
        <input type="radio" name="source" checked={selected?.id === t.id} onChange={() => choose(t)} />
        <span className="min-w-0"><bdi className="block truncate" title={t.name}>{t.name}</bdi>
          <code dir="ltr" className="block truncate">{t.host}</code></span>
        <small>{statusNames[t.status]}</small>
      </label>)}
      {matches.length > limit && <Button variant="ghost" size="sm" onClick={() => setLimit(limit + 30)}>显示更多任务</Button>}
    </div> : <p className="fleet-tool-empty">{tasks?.length ? '未找到匹配项，请尝试其他关键词。' : '没有可接力的公开任务，请粘贴文件直链。'}</p>)}
  </div>
}

export function Relay({ nodes, initialNode, open }: {
  nodes: FleetNode[]; initialNode?: string; open: (id: string) => void
}) {
  const [target, setTarget] = useState(initialNode ?? '')
  const [link, setLink] = useState(!!initialNode)
  const [source, setSource] = useState<RelaySource>()
  const [paused, setPaused] = useState(!!initialNode)
  const [pending, setPending] = useState(false)
  const [error, setError] = useState('')
  const [preview, setPreview] = useState<RelayPreview>()
  const [done, setDone] = useState<RelayPreview>()
  const field = useRef<HTMLInputElement>(null)
  const review = useRef<RelayPreview | undefined>(undefined)
  const mounted = useRef(false)
  const node = nodes.find(n => n.id === target && n.hasToken)
  useEffect(() => {
    mounted.current = true
    return () => {
      mounted.current = false
      const active = review.current
      if (active) void fleet.resolve(active.nodeId, active.id, false).catch(() => {})
    }
  }, [])
  function switchSource(next: boolean) {
    if (next === link) return
    setError(''); setSource(undefined); setLink(next)
  }
  async function check(event: FormEvent) {
    event.preventDefault()
    if (!node || pending || preview || (!link && !source)) return
    setPending(true); setError('')
    const input = !link && source ? { taskId: source.id, version: source.version, paused } : { url: field.current?.value.trim() ?? '', paused }
    try {
      const result = await fleet.preview(node.id, input)
      if (!result?.id || result.nodeId !== node.id || result.paused !== paused) throw new Error('fleet.response')
      if (!mounted.current) { await fleet.resolve(node.id, result.id, false); return }
      review.current = result
      setPreview(result)
    } catch (e) {
      if (field.current) field.current.value = ''
      setError(problemCode(e))
    } finally { setPending(false) }
  }
  async function resolve(accept: boolean) {
    if (!preview || !node || pending || !review.current) return
    review.current = undefined
    setPending(true)
    try {
      await fleet.resolve(node.id, preview.id, accept)
      if (accept) { setDone(preview); setSource(undefined) }
    } catch (e) { setError(problemCode(e)) }
    finally { setPending(false); setPreview(undefined) }
  }
  return <section className="fleet-panel fleet-tool" aria-label="任务接力">
    <header className="fleet-tool-heading"><h3>任务接力</h3>
      <p>只发送公开 HTTP(S) 文件直链。含凭据、查询参数或私有来源的任务不可接力。</p>
    </header>
    {!nodes.length ? <p className="fleet-tool-empty">请先选择节点并连接。</p> : done && node ? <div className="fleet-receipt">
      <CheckCircle2 size={24} aria-hidden />
      <div role="status"><h4>{done.paused ? '目标节点已创建暂停任务' : '目标节点已接受下载任务'}</h4>
        <bdi>{done.name}</bdi><p><bdi>{node.name}</bdi> · <bdi>{node.origin}</bdi></p>
      </div>
      <div className="flex flex-wrap gap-2">
        <Button size="sm" variant="outline" onClick={() => setDone(undefined)}>继续接力</Button>
        <Button size="sm" onClick={() => open(node.id)}>查看节点<ArrowUpRight size={14} /></Button>
      </div>
    </div> : <form className="fleet-relay" autoComplete="off" onSubmit={check}>
      <fieldset disabled={pending}>
        <div className="fleet-switch">
          <Button size="sm" variant="ghost" aria-pressed={!link} onClick={() => switchSource(false)}><Monitor size={15} />本机任务</Button>
          <Button size="sm" variant="ghost" aria-pressed={link} onClick={() => switchSource(true)}><Link2 size={15} />粘贴链接</Button>
        </div>
        {link ? <label className="field">下载链接<input ref={field} required maxLength={16384} dir="ltr" spellCheck={false}
          placeholder="https://example.org/file.zip" onChange={() => setError('')} /></label>
          : <LocalTasks selected={source} choose={next => { setSource(next); setError('') }} />}
        <div className="fleet-destination">
          <ArrowDownToLine size={17} aria-hidden />
          <label className="field">目标节点
            <Select aria-label="目标节点" placeholder="选择已授权节点" value={target} onValueChange={id => { setTarget(id); setError('') }}
              options={nodes.map(n => ({ value: n.id, label: n.name }))} />
          </label>
          {node && <code dir="ltr">{node.origin}</code>}
        </div>
        <div className="fleet-create-foot">
          <label className="fleet-check"><input type="checkbox" checked={paused} onChange={e => setPaused(e.target.checked)} />保持暂停</label>
          <Button type="submit" disabled={!node || !link && !source}>
            {pending ? <LoaderCircle size={15} className="animate-spin" /> : <SendHorizontal size={15} />}检查接力信息
          </Button>
        </div>
      </fieldset>
      <Problem code={error} />
    </form>}
    {preview && node && <Confirm title="确认任务接力" submit="确认交给此节点" busy={pending}
      description="节点将按原链接新建下载，不复制凭据、设置或本机进度。本机任务保持不变。"
      onConfirm={() => void resolve(true)} onCancel={() => void resolve(false)}>
      <bdi>{preview.name}</bdi><p dir="ltr">{preview.host}</p>
      <hr className="fleet-confirm-rule" />
      <bdi>{node.name}</bdi><p dir="ltr">{node.origin}</p>
      <p>{preview.paused ? '保持暂停' : '立即开始下载'}</p>
    </Confirm>}
  </section>
}
