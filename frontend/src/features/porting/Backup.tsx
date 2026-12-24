import { useEffect, useState } from 'react'
import { Call } from '@wailsio/runtime'
import { CalendarClock, CheckCircle2, DatabaseBackup, FolderOpen, History, Save } from 'lucide-react'
import { Button } from '@/components/ui/button'
import { Select } from '@/components/ui/select'
import { Confirm, Failure, Loading, Switch, useResource } from '@/features/centers/shared'
import { useOrganizer } from '@/features/personal/library-store'
import { writePreference } from '@/features/personal/preferences'
import { getLocale, t } from '@/i18n'
import { errorText } from '@/lib/utils'
import { notify } from '@/stores/view'
import { useTaskStore } from '@/stores/tasks'
import { backupLibrary, mergeLibrary, serializeLibrary } from './backup-library'
import './backup.css'

interface Status {
  directory: string; enabled: boolean; hours: number; keep: number
  next: number; last: number; file: string; problem: string
}
interface Review {
  token: string; created: number; tasks: number; eligible: number; labels: number; rules: number
}
interface Report { added: number; skipped: number; library: unknown; warning: string }
const call = <T,>(method: string, ...args: unknown[]): Promise<T> => Call.ByName(`main.TaskService.${method}`, ...args)
const status = () => call<Status>('BackupStatus')
const run = (scheduled: boolean) => call<boolean>('RunBackup', backupLibrary(useOrganizer.getState().library), scheduled)
const date = (time: number) => new Intl.DateTimeFormat(getLocale(), { dateStyle: 'medium', timeStyle: 'short' }).format(time)
const updated = new EventTarget()

// The service owns the durable deadline and rechecks it under the same lock
// as manual backups. No timer or opt-in is tied to the toolbox page lifetime.
export function BackupSchedule() {
  useEffect(() => {
    let disposed = false, running = false, lastProblem = ''
    async function check() {
      if (disposed || running) return
      running = true
      try {
        const state = await status()
        if (disposed || !state?.enabled || state.next > Date.now()) return
        if (await run(true)) updated.dispatchEvent(new Event('change'))
        lastProblem = ''
      } catch (e) {
        if (disposed) return
        const problem = errorText(e)
        if (lastProblem !== problem) notify(t(problem), true)
        lastProblem = problem
        updated.dispatchEvent(new Event('change'))
      } finally { running = false }
    }
    queueMicrotask(check)
    const timer = window.setInterval(check, 60_000)
    window.addEventListener('focus', check)
    document.addEventListener('visibilitychange', check)
    return () => {
      disposed = true
      window.clearInterval(timer)
      window.removeEventListener('focus', check)
      document.removeEventListener('visibilitychange', check)
    }
  }, [])
  return null
}

// Batched progress events can arrive after ImportBackup resolves. Wait for the
// marked task IDs before the organizer's stale-ID pruning sees the new marks.
async function waitForImportedMarks(library: unknown) {
  const ids = Object.keys((library as { marks?: object })?.marks ?? {})
  const ready = () => ids.every(id => Object.hasOwn(useTaskStore.getState().tasks, id))
  if (ready()) return
  await new Promise<void>(resolve => {
    function finish() { stop(); window.clearTimeout(timer); resolve() }
    const stop = useTaskStore.subscribe((state, prev) => { if (state.ids !== prev.ids && ready()) finish() })
    const timer = window.setTimeout(finish, 3000)
  })
}

export function Backup() {
  const { data, error, refresh, loading } = useResource(status)
  const [busy, setBusy] = useState(false)
  const [problem, setProblem] = useState('')
  const [review, setReview] = useState<Review>()
  const [report, setReport] = useState<Report>()
  const [settings, setSettings] = useState(false)
  const [rules, setRules] = useState(true)
  useEffect(() => {
    function afterRun() { setProblem(''); void refresh() }
    updated.addEventListener('change', afterRun)
    return () => updated.removeEventListener('change', afterRun)
  }, [refresh])

  async function change(operation: () => Promise<unknown>) {
    if (busy) return
    setBusy(true)
    setProblem('')
    setReport(undefined)
    try { await operation() } catch (e) { setProblem(errorText(e)) }
    finally { await refresh(); setBusy(false) }
  }
  function configure(patch: Partial<Status>) {
    if (!data) return
    const next = { ...data, ...patch }
    void change(() => call('ConfigureBackup', next.enabled, next.hours, next.keep))
  }
  async function preview() {
    const picked = await call<Review | null>('PreviewBackup')
    if (picked) { setSettings(false); setRules(true); setReview(picked) }
  }
  async function restore() {
    if (!review) return
    try {
      const result = await call<Report>('ImportBackup', review.token, settings, rules)
      if (result.added) await waitForImportedMarks(result.library)
      const merged = mergeLibrary(useOrganizer.getState().library, result.library)
      useOrganizer.setState({ library: merged.result })
      writePreference('downplus.organizer.v1', serializeLibrary(merged.result))
      setReport(result)
      if (result.warning) setProblem(result.warning)
      else if (merged.skipped) setProblem(t('标签或分类已达上限，部分标记未导入。'))
    } finally { setReview(undefined) }
  }
  const message = error || problem || data?.problem
  return <section aria-labelledby="backup-heading">
    <header>
      <h2 id="backup-heading"><DatabaseBackup size={18} />定期备份</h2>
      <div className="porting-toggle">
        <span>{data?.enabled ? '自动备份中' : '未启用'}</span>
        <Switch label="定期备份" checked={!!data?.enabled} disabled={busy || !data?.directory} onChange={enabled => configure({ enabled })} />
      </div>
    </header>
    <p className="porting-hint">明文 JSON v1 包含任务记录、下载设置、标签和自动化规则。请保存在受信任的本地目录。</p>
    <p className="porting-hint">不备份文件内容、备注、凭据或私密来源链接。应用运行时执行，错过的备份将在下次启动时补做。</p>
    {loading && !data && <Loading />}
    {data && <>
      <div className="porting-path"><FolderOpen size={16} />
        <span title={data.directory}>{data.directory || '未选择备份目录'}</span>
        <Button size="sm" variant={data.directory ? 'outline' : 'default'} disabled={busy}
          onClick={() => void change(() => call('ChooseBackupDirectory'))}>{data.directory ? '更换备份目录' : '选择备份目录'}</Button>
      </div>
      <div className="backup-policy">
        <div><span>备份周期</span>
          <Select aria-label="备份周期" value={data.hours} disabled={busy} onValueChange={hours => configure({ hours })}
            options={[{ value: 1, label: '每小时' }, { value: 24, label: '每天' }, { value: 168, label: '每周' }]} /></div>
        <div><span>保留最近</span>
          <Select aria-label="备份保留数量" value={data.keep} disabled={busy} onValueChange={keep => configure({ keep })}
            options={[1, 3, 7, 14, 30, 100].map(n => ({ value: n, label: `${n} 份` }))} /></div>
      </div>
      <p className="porting-hint">成功写入后才清理本目录中的旧备份。更换目录后需重新开启定期备份。</p>
      <div className="backup-timeline">
        <p><History size={14} />上次成功<span>{data.last ? date(data.last) : '暂无备份'}</span></p>
        {data.enabled && <p><CalendarClock size={14} />下次备份<span>{date(data.next)}</span></p>}
      </div>
      {data.file && <small className="backup-file" role="status">{data.file}</small>}
    </>}
    <Failure message={message ? t(message) : ''} retry={error ? refresh : undefined} />
    {report && <p className="porting-result" role="status"><CheckCircle2 size={15} />{`新增 ${report.added} 个暂停任务，跳过 ${report.skipped} 条记录。`}</p>}
    <div className="backup-actions">
      <Button size="sm" variant="outline" disabled={busy} onClick={() => void change(preview)}><History size={14} />从备份导入</Button>
      <Button size="sm" disabled={busy || !data?.directory} onClick={() => void change(() => run(false))}><Save size={14} />立即备份</Button>
    </div>
    {review && <Confirm title="导入本地备份" submit="确认导入" busy={busy}
      description="仅导入可信备份。合并标签和收藏，将公开 HTTP(S) 任务暂停添加到当前下载目录。跳过重复、私密及回收站记录，不恢复下载进度。"
      onCancel={() => { setReview(undefined); void call('CancelBackupPreview', review.token).catch(() => {}) }} onConfirm={() => void change(restore)}>
      <strong>{date(review.created)}</strong>
      <p>{`${review.tasks} 条记录 · ${review.eligible} 条可导入链接 · ${review.labels} 个标签和分类`}</p>
      <div className="backup-option"><span>{`合并自动化规则（${review.rules} 条，新增项停用）`}</span>
        <Switch label="合并自动化规则" checked={rules} disabled={busy} onChange={setRules} /></div>
      <div className="backup-option"><span>覆盖并发数、限速、分享率与自动分类</span>
        <Switch label="覆盖下载设置" checked={settings} disabled={busy} onChange={setSettings} /></div>
    </Confirm>}
  </section>
}
