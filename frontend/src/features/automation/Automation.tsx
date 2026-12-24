import { useEffect, useState } from 'react'
import { ArrowDown, ArrowUp, ChevronRight, Clock3, Globe2, ListFilter, Pencil, Plus, ScanSearch, Trash2, Workflow } from 'lucide-react'
import { Button, IconButton } from '@/components/ui/button'
import { Confirm, Failure, Loading, Switch, useResource } from '@/features/centers/shared'
import { formatSpeedLimit } from '@/lib/speed'
import { errorText } from '@/lib/utils'
import { Workflows } from './Workflows'
import { Summary } from './Actions'
import { Editor } from './Editor'
import { RulePreview } from './Preview'
import { ScheduleChart } from './ScheduleChart'
import { dayLabels, days, loadAutomation, MiB, saveAutomation, type Entry, type Section, type View } from './model'
import '@/styles/centers.css'
import './automation.css'

function entryLabel(entry: Entry) {
  return 'weekdays' in entry ? `${entry.start} – ${entry.end}` : entry.name || entry.domain
}

function Details({ entry, active }: { entry: Entry; active: boolean }) {
  if ('weekdays' in entry) {
    const labels = dayLabels()
    return <div className="automation-detail">
      <h3>{entryLabel(entry)}{entry.start > entry.end && <small>次日结束</small>}{active && <small className="automation-live">生效中</small>}</h3>
      <div className="automation-summary">
        <span>{entry.weekdays.length === 7 ? '每天' : days.filter(d => entry.weekdays.includes(d)).map(d => labels[d]).join(' · ')}</span>
        <span>{formatSpeedLimit(entry.speedLimit)}</span>
      </div>
    </div>
  }
  return <div className="automation-detail">
    <h3>{entryLabel(entry)}</h3>
    {entry.name && <div className="automation-summary automation-conditions">
      {entry.domain && <span>{entry.domain}</span>}
      {!!entry.extensions.length && <span>{entry.extensions.join(' / ')}</span>}
      {entry.minBytes > 0 && <span>≥ {entry.minBytes / MiB} MiB</span>}
      {entry.maxBytes > 0 && <span>≤ {entry.maxBytes / MiB} MiB</span>}
    </div>}
    <Summary action={entry.action} />
  </div>
}

function Workspace({ initial }: { initial: View }) {
  const [view, setView] = useState(initial)
  const [tab, setTab] = useState<Section | 'preview' | 'workflows'>('sites')
  const [edit, setEdit] = useState<number>()
  const [remove, setRemove] = useState<number>()
  const [pending, setPending] = useState(false)
  const [error, setError] = useState('')
  const section = tab === 'preview' || tab === 'workflows' ? 'rules' : tab
  const timed = section === 'schedules', site = section === 'sites'
  const entries: Entry[] = view.config[section]
  const Icon = site ? Globe2 : timed ? Clock3 : ListFilter
  const deleting = remove === undefined ? undefined : entries[remove]

  useEffect(() => {
    if (tab !== 'schedules' || pending || edit !== undefined || remove !== undefined) return
    let cancelled = false
    async function refresh() {
      try {
        const result = await loadAutomation()
        if (!cancelled) setView(result)
      } catch (e) {
        if (!cancelled) setError(errorText(e))
      }
    }
    void refresh()
    const id = window.setInterval(refresh, 15000)
    return () => { cancelled = true; window.clearInterval(id) }
  }, [tab, pending, edit, remove])

  async function commit(next: Entry[]) {
    setPending(true)
    setError('')
    try {
      const result = await saveAutomation({ ...view.config, [section]: next })
      setView(result)
      setEdit(undefined)
    } finally {
      setPending(false)
    }
  }
  function change(next: Entry[]) {
    void commit(next).catch(e => setError(errorText(e)))
  }
  function move(i: number, delta: number) {
    const next = entries.slice()
    next.splice(i + delta, 0, ...next.splice(i, 1))
    change(next)
  }
  function navigate(next: typeof tab) {
    setTab(next)
    setError('')
  }

  return <div className="automation">
    <nav aria-label="自动化分类">
      <button type="button" aria-pressed={tab === 'sites'} disabled={pending} onClick={() => navigate('sites')}><Globe2 size={15} />站点规则</button>
      <button type="button" aria-pressed={tab === 'schedules'} disabled={pending} onClick={() => navigate('schedules')}><Clock3 size={15} />分时限速</button>
      <button type="button" aria-pressed={tab === 'rules'} disabled={pending} onClick={() => navigate('rules')}><ListFilter size={15} />下载规则</button>
      <button type="button" aria-pressed={tab === 'workflows'} disabled={pending} onClick={() => navigate('workflows')}><Workflow size={15} />下载工作流</button>
      <button type="button" aria-pressed={tab === 'preview'} disabled={pending} onClick={() => navigate('preview')}><ScanSearch size={15} />规则预览</button>
    </nav>
    <Failure message={error} />
    {tab === 'workflows' ? <Workflows /> : tab === 'preview' ? <RulePreview /> : <>
      <div className="automation-bar">
        <div>
          {timed ? <strong>每周限速计划</strong> : <div className="automation-order">
            <strong>手动设置</strong><ChevronRight size={13} /><strong data-highlight={!site}>下载规则</strong><ChevronRight size={13} /><strong data-highlight={site}>站点规则</strong>
          </div>}
          <p className="automation-hint">{timed
            ? '按本地时间执行，时段重叠时上方优先。结束或停用后恢复常规限速。'
            : '非默认目录和非零手动选项优先。规则从上往下逐项填充，只影响新任务。'}</p>
        </div>
        <Button size="sm" disabled={pending} onClick={() => setEdit(entries.length)}><Plus size={15} />
          {site ? '添加站点' : timed ? '添加时段' : '添加规则'}
        </Button>
      </div>
      {timed && <ScheduleChart view={view} />}
      {entries.length ? <ol aria-label="优先级顺序">
        {entries.map((entry, i) => <li className="automation-line" key={i} data-enabled={entry.enabled}>
          <span className="automation-rank">{String(i + 1).padStart(2, '0')}</span>
          <Details entry={entry} active={timed && view.active === i} />
          <div className="automation-controls">
            <Switch label={`启用：${entryLabel(entry)}`} checked={entry.enabled} disabled={pending}
              onChange={enabled => change(entries.map((e, index) => index === i ? { ...e, enabled } : e))} />
            <IconButton label={`上移：${entryLabel(entry)}`} size="xs" disabled={pending || i === 0} onClick={() => move(i, -1)}><ArrowUp size={14} /></IconButton>
            <IconButton label={`下移：${entryLabel(entry)}`} size="xs" disabled={pending || i === entries.length - 1} onClick={() => move(i, 1)}><ArrowDown size={14} /></IconButton>
            <IconButton label={`编辑：${entryLabel(entry)}`} size="xs" disabled={pending} onClick={() => setEdit(i)}><Pencil size={14} /></IconButton>
            <IconButton label={`删除：${entryLabel(entry)}`} size="xs" disabled={pending} onClick={() => setRemove(i)}><Trash2 size={14} /></IconButton>
          </div>
        </li>)}
      </ol> : <div className="automation-empty">
        <Icon size={22} />
        <strong>{site ? '暂无站点规则' : timed ? '暂无限速时段' : '暂无下载规则'}</strong>
        <p>{site ? '为常用域名设置连接数、单任务限速或保存目录。' : timed ? '添加时段后，下载中的任务也会共享新的全局上限。' : '按域名、扩展名或文件大小应用动作预设，保存后可预览冲突。'}</p>
      </div>}
      {edit !== undefined && <Editor section={section} entry={entries[edit]} onCancel={() => setEdit(undefined)}
        onSave={entry => { const next = entries.slice(); next[edit] = entry; return commit(next) }} />}
      {deleting && <Confirm danger title="删除此项" description="保存后立即停止应用此项，已有任务的单独设置不变。" submit="确认删除"
        onCancel={() => setRemove(undefined)} onConfirm={() => { setRemove(undefined); change(entries.filter((_, i) => i !== remove)) }}>
        {entryLabel(deleting)}
      </Confirm>}
    </>}
  </div>
}

export function Automation() {
  const { data, loading, error, refresh } = useResource(loadAutomation)
  if (loading) return <Loading />
  if (!data) return <Failure message={error} retry={refresh} />
  return <Workspace initial={data} />
}
