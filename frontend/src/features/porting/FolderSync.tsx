import { useEffect, useState } from 'react'
import { Call } from '@wailsio/runtime'
import { ArrowRight, Clock3, FolderOpen, FolderTree, LoaderCircle, Play, ScanSearch, Trash2 } from 'lucide-react'
import { Button, IconButton } from '@/components/ui/button'
import { Select } from '@/components/ui/select'
import { Confirm, Failure, Loading, Switch, useResource } from '@/features/centers/shared'
import { getLocale, t } from '@/i18n'
import { errorText, formatBytes } from '@/lib/utils'
import { notify } from '@/stores/view'
import './folder-sync.css'

interface Choice { token: string; path: string }
interface Report {
  files: number; folders: number; bytes: number; same: number; conflicts: number; skipped: number
  changes: { path: string; kind: 'copy' | 'folder' | 'conflict' | 'skip' }[] | null
}
interface Rule {
  id: string; source: string; target: string; recursive: boolean; minutes: number
  last: number; next: number; failed: boolean; result: Report
}
interface Feedback { id: string; preview: boolean; report: Report }

const call = <T,>(name: string, ...args: unknown[]): Promise<T> => Call.ByName(`main.TaskService.${name}`, ...args)
const list = () => call<Rule[]>('FolderSyncRules')
const updated = new EventTarget()
const date = (time: number) => new Intl.DateTimeFormat(getLocale(), { dateStyle: 'short', timeStyle: 'short' }).format(time)

// Go owns deadlines and serialization. A focus check catches up after sleep.
export function FolderSyncSchedule() {
  useEffect(() => {
    let disposed = false, running = false, lastError = ''
    async function tick() {
      if (running || disposed) return
      running = true
      try {
        if (await call<boolean>('TickFolderSync') && !disposed) {
          updated.dispatchEvent(new Event('change'))
          const rules = await list()
          if (!disposed && rules?.some(r => r.failed && r.minutes)) notify(t('有定时同步未完成，请检查文件夹同步规则。'), true)
        }
        lastError = ''
      } catch (e) {
        const message = errorText(e)
        if (!disposed && message !== lastError) notify(message, true)
        lastError = message
      } finally { running = false }
    }
    queueMicrotask(tick)
    const timer = window.setInterval(tick, 60_000)
    window.addEventListener('focus', tick)
    return () => {
      disposed = true
      window.clearInterval(timer)
      window.removeEventListener('focus', tick)
    }
  }, [])
  return null
}

function Frequency({ value, disabled, onChange }: { value: number; disabled: boolean; onChange: (minutes: number) => void }) {
  return <Select<number> aria-label="同步周期" icon={<Clock3 size={14} />} variant="compact"
    value={value} disabled={disabled} onValueChange={onChange} options={[
      { value: 0, label: '仅手动' }, { value: 15, label: '每 15 分钟' }, { value: 60, label: '每小时' },
      { value: 360, label: '每 6 小时' }, { value: 1440, label: '每 24 小时' },
    ]} />
}

function Summary({ report, preview }: { report: Report; preview: boolean }) {
  return <div className="fs-summary">
    <strong>{preview ? `待复制 ${report.files} 个文件` : `已复制 ${report.files} 个文件`}</strong>
    <span>{formatBytes(report.bytes)}</span>
    {!!report.folders && <span>{`新建文件夹 ${report.folders}`}</span>}
    <span>{`相同 ${report.same}`}</span>
    <span className={report.conflicts ? 'fs-conflict' : ''}>{`冲突 ${report.conflicts}`}</span>
    <span>{`跳过 ${report.skipped}`}</span>
  </div>
}

function Result({ preview, report }: Feedback) {
  const changes = report.changes ?? []
  return <div className="fs-result" role="status">
    <Summary report={report} preview={preview} />
    {changes.length > 0 && <details open={changes.length <= 5}>
      <summary>文件明细（最多显示 100 项）</summary>
      <ul>{changes.map(item => <li key={item.path}>
        <span className={item.kind === 'conflict' ? 'fs-conflict' : ''}>
          {item.kind === 'conflict' ? '保留冲突' : item.kind === 'skip' ? '已跳过' : item.kind === 'folder' ? '新建文件夹' : preview ? '待复制' : '已复制'}
        </span><bdi>{item.path}</bdi>
      </li>)}</ul>
    </details>}
  </div>
}

export function FolderSync() {
  const { data, error, refresh, loading } = useResource(list)
  const [source, setSource] = useState<Choice>()
  const [target, setTarget] = useState<Choice>()
  const [recursive, setRecursive] = useState(true)
  const [minutes, setMinutes] = useState(0)
  const [feedback, setFeedback] = useState<Feedback>()
  const [problem, setProblem] = useState('')
  const [pending, setPending] = useState(false)
  const [remove, setRemove] = useState<Rule>()
  const busy = loading || pending
  useEffect(() => {
    function onChange() { setFeedback(undefined); void refresh() }
    updated.addEventListener('change', onChange)
    return () => updated.removeEventListener('change', onChange)
  }, [refresh])

  async function change(work: () => Promise<unknown>) {
    if (busy) return
    setPending(true)
    setProblem('')
    setFeedback(undefined)
    try { await work() } catch (e) { setProblem(errorText(e)) }
    finally { await refresh(); setPending(false) }
  }
  function pick(from: boolean) {
    void change(async () => {
      const choice = await call<Choice | null>('ChooseFolderSync', from)
      if (choice) (from ? setSource : setTarget)(choice)
    })
  }
  function preview(id = '') {
    void change(async () => {
      const report = await call<Report>('PreviewFolderSync', id, id ? '' : source?.token, id ? '' : target?.token, !id && recursive)
      setFeedback({ id, preview: true, report })
    })
  }
  function save() {
    if (!source || !target) return
    void change(async () => {
      await call('SaveFolderSync', source.token, target.token, recursive, minutes)
      setSource(undefined); setTarget(undefined); setMinutes(0)
    })
  }
  function run(id: string) {
    void change(async () => {
      const report = await call<Report>('RunFolderSync', id)
      setFeedback({ id, preview: false, report })
    })
  }

  return <section className="folder-sync" aria-labelledby="fs-title">
    <header>
      <h2 id="fs-title"><FolderTree size={18} />电脑与 NAS 文件夹同步</h2>
      {pending && <LoaderCircle size={16} className="animate-spin" aria-label="正在处理同步规则" />}
    </header>
    <p className="porting-hint">在系统选择器中选择本地目录、映射盘或已挂载的共享目录。Windows 也可输入 UNC 路径。</p>
    <p className="porting-hint">单向复制缺少的文件，跳过符号链接。同名内容不同时保留两边原件，不覆盖或删除。定时同步仅在应用运行时执行。</p>
    <Failure message={error || problem} retry={error ? refresh : undefined} />
    {!data && loading && <Loading />}
    <div className="fs-route">
      <Button variant="ghost" disabled={busy} aria-label="选择源文件夹" onClick={() => pick(true)}>
        <FolderOpen size={17} /><span><small>源文件夹</small><bdi title={source?.path}>{source?.path || '选择源文件夹'}</bdi></span>
      </Button>
      <ArrowRight size={16} aria-hidden="true" />
      <Button variant="ghost" disabled={busy} aria-label="选择目标文件夹" onClick={() => pick(false)}>
        <FolderOpen size={17} /><span><small>目标文件夹</small><bdi title={target?.path}>{target?.path || '选择目标文件夹'}</bdi></span>
      </Button>
    </div>
    <div className="fs-actions">
      <div className="porting-toggle">
        <Switch label="包含子文件夹" checked={recursive} disabled={busy} onChange={value => { setRecursive(value); setFeedback(undefined) }} />
        <span>包含子文件夹</span>
      </div>
      <Frequency value={minutes} disabled={busy} onChange={setMinutes} />
      <Button variant="outline" size="sm" disabled={busy || !source || !target} onClick={() => preview()}><ScanSearch size={14} />同步预览</Button>
      <Button size="sm" disabled={busy || !source || !target} onClick={save}>保存同步规则</Button>
    </div>
    {feedback?.id === '' && <Result {...feedback} />}
    {!!data?.length && <div className="porting-caption"><h3>同步规则<span>{data.length}</span></h3></div>}
    {data?.map(rule => <article key={rule.id} className="fs-rule">
      <div className="fs-paths"><bdi>{rule.source}</bdi><ArrowRight size={14} /><bdi>{rule.target}</bdi></div>
      <div className="fs-actions">
        <small>{rule.recursive ? '包含子文件夹' : '仅顶层文件'}</small>
        <Frequency value={rule.minutes} disabled={busy} onChange={n => void change(() => call('ChangeFolderSync', rule.id, n, false))} />
        <Button variant="ghost" size="sm" disabled={busy} onClick={() => preview(rule.id)}>预览规则</Button>
        <Button variant="outline" size="sm" disabled={busy} onClick={() => run(rule.id)}><Play size={13} />立即同步</Button>
        <IconButton label="移除同步规则" disabled={busy} onClick={() => setRemove(rule)}><Trash2 size={15} /></IconButton>
      </div>
      <div className="fs-times">
        {!!rule.last && <small>{`上次同步：${date(rule.last)}`}</small>}
        {!!rule.next && <small>{`下次同步：${date(rule.next)}`}</small>}
      </div>
      {rule.failed && <p className="porting-alert">上次同步未完成，请检查目录、共享连接和权限，重新预览后再试。</p>}
      {feedback?.id === rule.id ? <Result {...feedback} /> : !!rule.last && <Summary report={rule.result} preview={false} />}
    </article>)}
    {remove && <Confirm title="移除同步规则？" description="仅移除规则并停止定时同步，两个文件夹中的文件都会保留。"
      submit="确认移除规则" busy={busy} onCancel={() => setRemove(undefined)} onConfirm={() => {
        setRemove(undefined)
        void change(() => call('ChangeFolderSync', remove.id, 0, true))
      }}>{remove.source} → {remove.target}</Confirm>}
  </section>
}
