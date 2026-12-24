import { useEffect, useRef, useState, type FormEvent } from 'react'
import { ArrowUpRight, FileCheck2, ListChecks, LoaderCircle, Search } from 'lucide-react'
import { Button } from '@/components/ui/button'
import { Select } from '@/components/ui/select'
import { statusNames } from '@/lib/tasks'
import { formatBytes } from '@/lib/utils'
import { fleet, problemCode, type FleetNode, type SearchGroup, type SearchKind } from './bridge'
import { Problem } from './Problem'

export function FleetSearch({ nodes, open }: {
  nodes: FleetNode[]; open: (node: string, task?: string) => void
}) {
  const [scope, setScope] = useState('')
  const [kind, setKind] = useState<SearchKind>('tasks')
  const [query, setQuery] = useState('')
  const [groups, setGroups] = useState<SearchGroup[]>()
  const [error, setError] = useState('')
  const [pending, setPending] = useState(false)
  const request = useRef<ReturnType<typeof fleet.search> | undefined>(undefined)
  const targets = nodes.filter(n => n.hasToken && (!scope || n.id === scope))
  const count = groups?.reduce((sum, g) => sum + g.count, 0) ?? 0
  const failures = groups?.filter(g => g.error).length ?? 0
  const files = kind === 'files'
  const RowIcon = files ? FileCheck2 : ListChecks

  function cancel() {
    const active = request.current
    request.current = undefined
    void active?.cancel?.()
  }
  useEffect(() => cancel, [])
  function reset() {
    cancel()
    setPending(false); setError(''); setGroups(undefined)
  }
  async function submit(event: FormEvent) {
    event.preventDefault()
    if (!query.trim() || !targets.length || request.current) return
    setError(''); setGroups(undefined); setPending(true)
    const active = fleet.search(targets.map(n => n.id), query.trim(), kind)
    request.current = active
    try {
      const next = await active
      if (request.current !== active) return
      if (!Array.isArray(next) || next.length !== targets.length || next.some((g, i) =>
        g.nodeId !== targets[i]?.id || !Array.isArray(g.matches) || g.matches.length > g.count)) throw new Error('fleet.response')
      setGroups(next)
    } catch (e) {
      if (request.current === active) setError(problemCode(e))
    } finally {
      if (request.current === active) { request.current = undefined; setPending(false) }
    }
  }

  return <section className="fleet-panel fleet-tool" aria-label="统一搜索">
    <header className="fleet-tool-heading"><h3>统一搜索</h3>
      <p>按名称搜索已授权节点。文件来自已完成的下载记录，不扫描磁盘。关键词仅在本机匹配。</p>
    </header>
    {!nodes.length ? <p className="fleet-tool-empty">请先选择节点并连接。</p> : <>
      <form onSubmit={submit} autoComplete="off" className="fleet-search-form">
        <div className="fleet-switch">
          <Button size="sm" variant="ghost" aria-pressed={!files} onClick={() => { reset(); setKind('tasks') }}><ListChecks size={15} />任务</Button>
          <Button size="sm" variant="ghost" aria-pressed={files} onClick={() => { reset(); setKind('files') }}><FileCheck2 size={15} />已下载文件</Button>
        </div>
        <div className="field fleet-search-scope">
          <Select aria-label="搜索范围" value={scope} onValueChange={value => { reset(); setScope(value) }}
            options={[{ value: '', label: '全部已授权节点' }, ...nodes.map(n => ({ value: n.id, label: n.name }))]} />
        </div>
        <div className="fleet-keyword">
          <label className="field"><input type="search" required maxLength={256} value={query} aria-label="搜索关键词"
            placeholder={files ? '输入文件名或扩展名' : '输入任务名称'} spellCheck={false}
            onChange={e => { reset(); setQuery(e.target.value) }} /></label>
          {pending ? <Button variant="outline" onClick={event => { event.preventDefault(); reset() }}><LoaderCircle size={15} className="animate-spin" />取消搜索</Button>
            : <Button type="submit" disabled={!query.trim() || !targets.length}><Search size={15} />搜索</Button>}
        </div>
      </form>
      <Problem code={error} />
      {groups && <div className="fleet-results">
        <p role="status">{`已搜索 ${groups.length - failures} 个节点，找到 ${count} 条结果`}</p>
        {groups.map((group, index) => {
          const node = targets[index]
          if (!node || node.id !== group.nodeId || !group.error && !group.count) return null
          return <section key={node.id} className="fleet-result-group">
            <header><h4><bdi>{node.name}</bdi></h4>
              {!group.error && <span>{group.count}</span>}
              <Button size="xs" variant="ghost" onClick={() => open(node.id)}>查看节点<ArrowUpRight size={14} /></Button>
            </header>
            {group.error ? <Problem code={group.error} /> : <>
              {group.matches.map(t => <button className="fleet-result" key={t.id} type="button" onClick={() => open(node.id, t.id)}>
                <RowIcon size={16} aria-hidden />
                <bdi className="truncate" title={t.name}>{t.name}</bdi>
                <small>{statusNames[t.status]}</small>
                <span>{files ? formatBytes(t.downloaded) : formatBytes(t.downloaded) + (t.total < 0 ? '' : ` / ${formatBytes(t.total)}`)}</span>
                <ArrowUpRight size={14} aria-hidden />
              </button>)}
              {group.count > group.matches.length && <p>{`仅显示前 ${group.matches.length} 条，请缩小搜索范围。`}</p>}
            </>}
          </section>
        })}
        {!count && groups.length > failures && <p className="fleet-tool-empty">未找到匹配项，请尝试其他关键词。</p>}
      </div>}
    </>}
  </section>
}
