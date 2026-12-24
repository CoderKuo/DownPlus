import { useEffect, useMemo, useState } from 'react'
import {
  ArrowDownToLine, ArrowUpFromLine, CheckCircle2, FileBox, FileText, FolderOpen, FolderSync,
  HardDrive, LoaderCircle, MonitorSmartphone, Search,
} from 'lucide-react'
import { Button } from '@/components/ui/button'
import { Confirm, Failure, Loading, Switch, useResource } from '@/features/centers/shared'
import { errorText, formatBytes, parseDownloadURL, sourceHost } from '@/lib/utils'
import { useTaskStore } from '@/stores/tasks'
import type { Task } from '@/types/task'
import { bridge, type Preview, type TransferReport } from './bridge'
import { Backup } from './Backup'
import { FolderSync as FolderSyncPanel } from './FolderSync'
import './porting.css'

const step = 20

// Cap rendered rows in the scrollable toolbox. Both lists are filtered before
// pagination, so all matching files remain reachable without a nested scroll.
function useFiles<T extends { name: string }>(items: T[]) {
  const [query, setQuery] = useState('')
  const [limit, setLimit] = useState(step)
  const key = query.trim().toLowerCase()
  const matching = key ? items.filter(item => item.name.toLowerCase().includes(key)) : items
  return {
    visible: matching.slice(0, limit), query,
    search: (value: string) => { setQuery(value); setLimit(step) },
    more: matching.length > limit && <Button variant="ghost" size="sm" onClick={() => setLimit(limit + step)}>显示更多文件</Button>,
  }
}

function Filter({ label, query, search }: { label: string; query: string; search: (value: string) => void }) {
  return <label className="porting-search">
    <Search size={14} aria-hidden="true" />
    <input type="search" value={query} onChange={event => search(event.target.value)} aria-label={label} placeholder={label} />
  </label>
}

function WatchFolder() {
  const { data, error, refresh } = useResource(bridge.status)
  const [problem, setProblem] = useState('')
  const [busy, setBusy] = useState(false)
  const [review, setReview] = useState<{ file: Preview; accept: boolean }>()
  const [result, setResult] = useState<number | 'ignored'>()
  const files = useFiles(data?.pending ?? [])

  useEffect(() => {
    if (!data?.enabled || busy || review) return
    const timer = window.setInterval(() => { void refresh() }, 3000)
    return () => window.clearInterval(timer)
  }, [data?.enabled, busy, review, refresh])

  async function change(operation: () => Promise<void>) {
    if (busy) return
    setBusy(true)
    setProblem('')
    setResult(undefined)
    try { await operation() } catch (e) { setProblem(errorText(e)) }
    finally { await refresh(); setBusy(false) }
  }

  function confirm() {
    if (!review) return
    const { file, accept } = review
    setReview(undefined)
    void change(async () => {
      const count = await bridge.review(file.id, accept)
      setResult(accept ? count : 'ignored')
    })
  }

  return <section aria-labelledby="porting-watch">
    <header>
      <h2 id="porting-watch"><FolderSync size={18} />文件夹监控</h2>
      <div className="porting-toggle">
        <span>{data?.enabled ? '监控中' : '未启用'}</span>
        <Switch label="文件夹监控" checked={!!data?.enabled} disabled={busy || !data?.directory}
          onChange={enabled => void change(() => bridge.enable(enabled))} />
      </div>
    </header>
    <p className="porting-hint">只检查所选文件夹的第一层。文件写完后等待确认，不移动或删除源文件。</p>
    <Failure message={error || problem} retry={error ? refresh : undefined} />
    {!data && !error && <Loading />}
    {data && <>
      <div className="porting-path">
        <FolderOpen size={16} />
        <span title={data.directory}>{data.directory || '未选择监控目录'}</span>
        <Button size="sm" variant={data.directory ? 'outline' : 'default'} disabled={busy}
          onClick={() => void change(async () => { await bridge.choose(); files.search('') })}>
          {data.directory ? '更换并启用' : '选择文件夹并启用'}
        </Button>
      </div>
      <p className="porting-formats">.txt：UTF-8，每行一个链接，最多 100 条、1 MiB；.torrent：最多 16 MiB。</p>
      {data.warning && <p role="alert" className="porting-alert">
        {data.warning === 'settings' ? '监控设置无法读取，请重新选择文件夹。'
          : data.warning === 'directory' ? '无法访问监控目录，请检查位置和权限。'
            : data.warning === 'limit' ? '可监控的文件数量已达 4096，请选择更小的目录。'
              : '部分文件或导入记录暂不可读，将自动重试。'}
      </p>}
      {result !== undefined && <p role="status" className="porting-result"><CheckCircle2 size={15} />
        {result === 'ignored' ? '已忽略相同内容的文件。' : result ? `已添加 ${result} 个暂停任务，重复链接已跳过。` : '链接已存在，没有重复创建任务。'}
      </p>}
      {data.enabled && <>
        <div className="porting-caption">
          <h3>待确认文件<span>{data.pending.length}</span></h3>
          {(data.pending.length > 0 || files.query) && <Filter label="筛选待确认文件" query={files.query} search={files.search} />}
        </div>
        {(data.waiting > 0 || data.invalid > 0) && <p className="porting-hint">
          {`等待写入完成：${data.waiting} · 格式或大小不符合要求：${data.invalid}`}
        </p>}
        {files.visible.length === 0 && <p className="porting-empty">{files.query ? '未找到匹配的文件。' : '没有待确认的文件。'}</p>}
        <ul>{files.visible.map(file => <li key={file.id}>
          {file.kind === 'txt' ? <FileText size={17} /> : <FileBox size={17} />}
          <div className="porting-file">
            <strong title={file.name}>{file.name}</strong>
            <small>{file.kind === 'txt' ? `${file.count} 条链接 · 首个来源：${file.origin}` : `BTIH · ${file.origin}`}</small>
          </div>
          <Button size="sm" variant="ghost" disabled={busy} aria-label={`忽略 ${file.name}`}
            onClick={() => setReview({ file, accept: false })}>忽略</Button>
          <Button size="sm" variant="outline" disabled={busy} aria-label={`导入 ${file.name}`}
            onClick={() => setReview({ file, accept: true })}>导入文件</Button>
        </li>)}</ul>
        {files.more}
      </>}
    </>}
    {review && <Confirm title={review.accept ? '确认导入文件' : '忽略此文件？'}
      description={review.accept ? '只导入可信文件。新任务将保持暂停，重复链接会跳过，源文件将保留。'
        : '将记录文件摘要，不再提示导入相同内容。源文件将保留。'}
      submit={review.accept ? '确认导入' : '确认忽略'} onCancel={() => setReview(undefined)} onConfirm={confirm}>
      <b>{review.file.name}</b>
      <p>{review.file.kind === 'txt' ? `${review.file.count} 条链接 · 首个来源：${review.file.origin}` : `BTIH · ${review.file.origin}`}</p>
    </Confirm>}
  </section>
}

// The service repeats these checks against the actual durable checkpoint.
function eligible(task: Task) {
  if (task.trashed || task.status !== 'paused' || task.downloaded <= 0 || task.bt || task.pluginId || task.sourceUrl ||
    task.hostKey || task.username || /[?#]/.test(task.url)) return false
  const url = parseDownloadURL(task.url)
  if (!url) return false
  try {
    const path = decodeURIComponent(url.pathname)
    return !/\.(mpd|m3u8)$/i.test(path) && !/[?&#=;@%\\]/.test(path) &&
      !/(^|[/._-])(auth(entication|orization)?|api[-_]?key|access[-_]?key|bearer|cookie|credentials?|jwt|pass(key|word|wd)?|private|secret|session(id)?|sig(n|nature)?|token)([/._-]|$)/i.test(path)
  } catch { return false }
}

function Migration() {
  const revision = useTaskStore(s => s.listRevision)
  const tasks = useMemo(() => {
    const { ids, tasks } = useTaskStore.getState()
    return ids.map(id => tasks[id]!).filter(eligible)
  }, [revision])
  const files = useFiles(tasks)
  const [busy, setBusy] = useState<'save' | 'load'>()
  const [report, setReport] = useState<{ saved: boolean; data: TransferReport }>()
  const [problem, setProblem] = useState('')

  async function transfer(id?: string) {
    if (busy) return
    setBusy(id ? 'save' : 'load')
    setProblem('')
    setReport(undefined)
    try {
      const data = await (id ? bridge.save(id) : bridge.load())
      if (data) setReport({ saved: !!id, data })
    } catch (e) { setProblem(errorText(e)) }
    finally { setBusy(undefined) }
  }

  return <section aria-labelledby="porting-resume">
    <header>
      <h2 id="porting-resume"><MonitorSmartphone size={18} />跨设备续传</h2>
      <Button size="sm" variant="outline" disabled={!!busy} onClick={() => void transfer()}>
        <ArrowDownToLine size={15} />导入续传包
      </Button>
    </header>
    <p className="porting-hint">导出已暂停的 HTTP(S) 文件和有效分块。含查询参数、授权或插件来源的任务不可迁移。</p>
    <p className="porting-hint">仅导入可信的 .dppart 包。选择新目录后逐块校验，不覆盖已有文件。手动继续任务时只补缺口。</p>
    <Failure message={problem} />
    {busy && <p className="porting-result" role="status"><LoaderCircle size={15} className="animate-spin" />
      {busy === 'save' ? '正在校验并导出分块…' : '正在读取并校验续传包…'}
    </p>}
    {report && <div role="status" className="porting-result">
      <CheckCircle2 size={16} />
      <div>
        <strong>{report.saved ? `已导出：${report.data.name}` : `已导入并暂停：${report.data.name}`}</strong>
        <p>{`已校验 ${report.data.blocks} 个分块 · ${formatBytes(report.data.bytes)}`}</p>
        {report.data.skipped > 0 && <p className="porting-alert">{`跳过 ${report.data.skipped} 个损坏分块，继续时将重新下载。`}</p>}
      </div>
    </div>}
    <div className="porting-caption">
      <h3>可导出的任务<span>{tasks.length}</span></h3>
      {(tasks.length > 0 || files.query) && <Filter label="筛选可导出任务" query={files.query} search={files.search} />}
    </div>
    {files.visible.length === 0 && <p className="porting-empty">{files.query ? '未找到匹配的文件。' : '暂无可导出任务。请先暂停已有下载进度的 HTTP 文件任务。'}</p>}
    <ul>{files.visible.map(task => <li key={task.id}>
      <HardDrive size={17} />
      <div className="porting-file"><strong title={task.name}>{task.name}</strong><small>{sourceHost(task.url)}</small></div>
      <div className="porting-bytes">
        <span>{formatBytes(task.downloaded)} / {formatBytes(task.total)}</span>
        {task.total > 0 && <div aria-hidden="true"><i style={{ width: `${100 * Math.min(1, task.downloaded / task.total)}%` }} /></div>}
      </div>
      <Button size="sm" variant="outline" aria-label={`导出 ${task.name} 的续传包`} disabled={!!busy} onClick={() => void transfer(task.id)}>
        <ArrowUpFromLine size={14} />导出续传包
      </Button>
    </li>)}</ul>
    {files.more}
  </section>
}

export function Porting() {
  return <div className="porting-desk"><WatchFolder /><Migration /><Backup /><FolderSyncPanel /></div>
}
