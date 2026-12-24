import { SpaceAnalysis } from '../personal/SpaceAnalysis'
import { useEffect, useMemo, useRef, useState } from 'react'
import * as Dialog from '@radix-ui/react-dialog'
import { Select } from '@/components/ui/select'
import { useLocale } from '@/i18n'
import { Call } from '@wailsio/runtime'
import { Activity, FileSearch, HardDrive, ScanLine, ShieldCheck } from 'lucide-react'
import { Button } from '@/components/ui/button'
import { Confirm } from '@/features/centers/shared'
import { categories, categoryOf, type Category } from '@/lib/tasks'
import { formatBytes } from '@/lib/utils'
import { LibraryFiles } from './LibraryFiles'
import './filecare.css'

type Item = {
  taskId: string
  revision: number
  name: string
  directory: string
  size: number
  sha256: string
  sha512: string
  expectedMatch?: boolean
  suggestedName?: string
  canModify: boolean
}
type Report = { items: Item[]; duplicates: string[][]; totalBytes: number; skipped: number }
type Preview = { kind: 'text' | 'image'; content: string }
type HistoryEvent = { at: number; message: string }
type PendingAction =
  | { type: 'remove'; remove: Item; keep: Item }
  | { type: 'organize'; item: Item }
const categoryKeys = Object.keys(categories) as Category[]

function ErrorMessage({ code }: { code: string }) {
  switch (code) {
    case 'scanFailed': return <>扫描失败，请检查文件状态后重试。</>
    case 'noActiveScan': return <>当前没有可取消的扫描。</>
    case 'cancelFailed': return <>取消扫描失败。</>
    case 'historyFailed': return <>无法读取所选任务的历史事件。</>
    case 'previewFailed': return <>文件状态已变化或预览不可用，请重新扫描。</>
    case 'actionUncertain': return <>操作结果未确认，请重新扫描核实文件和任务记录。</>
    default: return null
  }
}

function NoticeMessage({ code }: { code: string }) {
  switch (code) {
    case 'scanCancelled': return <>扫描已取消。</>
    case 'removed': return <>副本及其任务记录已移除。请重新扫描以更新报告。</>
    case 'organized': return <>整理完成。请重新扫描以更新报告。</>
    default: return null
  }
}

export function FileCare() {
  const [report, setReport] = useState<Report>()
  const [localBusy, setBusy] = useState(false)
  const [libraryBusy, setLibraryBusy] = useState(false)
  const [libraryVersion, setLibraryVersion] = useState(0)
  const busy = localBusy || libraryBusy
  const [error, setError] = useState('')
  const [notice, setNotice] = useState('')
  const [preview, setPreview] = useState<Preview>()
  const [historyFor, setHistoryFor] = useState('')
  const [history, setHistory] = useState<HistoryEvent[]>([])
  const [historyBusy, setHistoryBusy] = useState(false)
  const [keepers, setKeepers] = useState<Record<string, string>>({})
  const [pending, setPending] = useState<PendingAction>()
  const cancelRequested = useRef(false)
  const historyRequest = useRef(0)
  const locale = useLocale()
  const previewRequest = useRef(0)
  const scanning = useRef(false)
  useEffect(() => () => {
    historyRequest.current++
    previewRequest.current++
    if (scanning.current && !cancelRequested.current) void Call.ByName('main.TaskService.CancelFileCareScan').catch(() => {})
  }, [])

  function clearDetails() {
    historyRequest.current++
    previewRequest.current++
    setPreview(undefined)
    setHistoryBusy(false)
    setHistory([])
    setHistoryFor('')
  }

  const categoryTotals = useMemo(() => {
    const totals = Object.fromEntries(categoryKeys.map(category => [category, 0])) as Record<Category, number>
    for (const item of report?.items ?? []) totals[categoryOf(item.name)] += item.size
    return totals
  }, [report])

  async function scan() {
    if (busy || scanning.current) return
    scanning.current = true
    setBusy(true)
    cancelRequested.current = false
    setError('')
    setNotice('')
    clearDetails()
    setKeepers({})
    setReport(undefined)
    try {
      const result = await Call.ByName('main.TaskService.ScanFileCare') as Report
      if (cancelRequested.current) setNotice('scanCancelled')
      else setReport(result)
    } catch {
      if (cancelRequested.current) setNotice('scanCancelled')
      else setError('scanFailed')
    } finally {
      scanning.current = false
      setBusy(false)
    }
  }

  async function cancelScan() {
    if (!scanning.current || cancelRequested.current) return
    cancelRequested.current = true
    try {
      const cancelled = await Call.ByName('main.TaskService.CancelFileCareScan')
      if (cancelled !== true && scanning.current) {
        cancelRequested.current = false
        setError('noActiveScan')
      }
    } catch {
      cancelRequested.current = false
      setError('cancelFailed')
    }
  }

  async function loadHistory(taskId: string) {
    const request = ++historyRequest.current
    setHistoryFor(taskId)
    setHistory([])
    if (!taskId) {
      setHistoryBusy(false)
      return
    }
    setHistoryBusy(true)
    try {
      const detail = await Call.ByName('main.TaskService.Details', taskId) as { events?: HistoryEvent[] }
      if (request === historyRequest.current) setHistory(detail.events ?? [])
    } catch {
      if (request === historyRequest.current) setError('historyFailed')
    } finally {
      if (request === historyRequest.current) setHistoryBusy(false)
    }
  }

  async function openPreview(item: Item) {
    const request = ++previewRequest.current
    setError('')
    setPreview(undefined)
    try {
      const result = await Call.ByName('main.TaskService.PreviewFileCare', item.taskId, item.revision) as Preview
      if (request === previewRequest.current) setPreview(result)
    } catch {
      if (request === previewRequest.current) setError('previewFailed')
    }
  }

  async function confirmAction() {
    if (!pending || busy) return
    clearDetails()
    setBusy(true)
    setError('')
    try {
      if (pending.type === 'remove') {
        await Call.ByName(
          'main.TaskService.RemoveFileCareDuplicate',
          pending.remove.taskId,
          pending.remove.revision,
          pending.keep.taskId,
          pending.keep.revision,
          pending.remove.sha256,
        )
        setNotice('removed')
      } else {
        await Call.ByName(
          'main.TaskService.OrganizeFileCare',
          pending.item.taskId,
          pending.item.revision,
          pending.item.sha256,
          pending.item.suggestedName,
        )
        setNotice('organized')
      }
      setReport(undefined)
      setKeepers({})
      setLibraryVersion(value => value + 1)
      setPending(undefined)
    } catch {
      setError('actionUncertain')
    } finally {
      setBusy(false)
    }
  }

  const itemById = (taskId: string) => report?.items.find(item => item.taskId === taskId)

  return <div className="filecare">
    <header className="filecare-head">
      <div>
        <span className="filecare-kicker">DOWNPLUS / LOCAL FILES</span>
        <h2>文件维护</h2>
        <p>仅检查已完成的本地普通文件。扫描在你点击后开始，不会自动修改文件。</p>
      </div>
      <div className="filecare-controls">
        <Button onClick={() => void scan()} disabled={busy}>
          <ScanLine size={15} />{localBusy ? '正在扫描…' : report ? '重新扫描' : '开始扫描'}
        </Button>
        {localBusy && !pending && <Button variant="outline" onClick={() => void cancelScan()}>取消扫描</Button>}
      </div>
    </header>

    <LibraryFiles key={libraryVersion} disabled={localBusy || !!pending} onBusy={value => {
      setLibraryBusy(value)
      if (value) clearDetails()
    }} onChange={() => {
      setReport(undefined)
      setKeepers({})
      setError('')
      setNotice('')
    }} />

    <SpaceAnalysis />
    {error && <p className="filecare-error" role="alert"><ErrorMessage code={error} /></p>}
    {notice && <p className="filecare-notice" role="status"><NoticeMessage code={notice} /></p>}

    {report ? <>
      <div className="filecare-stats">
        <article><HardDrive /><span>扫描占用</span><strong>{formatBytes(report.totalBytes)}</strong></article>
        <article><FileSearch /><span>已核验文件</span><strong>{report.items.length}</strong></article>
        <article><Activity /><span>跳过项目</span><strong>{report.skipped}</strong></article>
      </div>

      <section className="filecare-section" aria-labelledby="filecare-storage">
        <div className="filecare-section-title"><HardDrive /><h3 id="filecare-storage">按类型统计占用</h3></div>
        <div className="filecare-categories">
          {categoryKeys.map(category => <div key={category}><span>{categories[category]}</span><strong>{formatBytes(categoryTotals[category])}</strong></div>)}
        </div>
      </section>

      <section className="filecare-section" aria-labelledby="filecare-integrity">
        <div className="filecare-section-title"><ShieldCheck /><h3 id="filecare-integrity">完整性校验</h3><span>SHA-256 · SHA-512</span></div>
        <p>哈希从实际文件内容计算；有预期值时显示匹配状态。扫描不会写入文件。</p>
        {!report.items.length && <div className="filecare-empty">没有可检查的已完成文件。</div>}
        {report.items.map(item => <article className="filecare-row" key={item.taskId}>
          <div className="filecare-file">
            <strong title={item.name}>{item.name}</strong>
            <small>{item.directory} · {formatBytes(item.size)}</small>
            <small>SHA-256 {item.sha256}</small>
            <small>SHA-512 {item.sha512}</small>
          </div>
          <span className="filecare-valid">{item.expectedMatch === undefined ? '未提供预期值' : item.expectedMatch ? '预期值匹配' : '预期值不匹配'}</span>
          <Button size="sm" variant="outline" disabled={busy} onClick={() => void openPreview(item)}>预览</Button>
          {item.suggestedName && item.canModify && <Button size="sm" variant="outline" disabled={busy} onClick={() => setPending({ type: 'organize', item })}>预览整理</Button>}
        </article>)}
      </section>

      <section className="filecare-section" aria-labelledby="filecare-duplicates">
        <div className="filecare-section-title"><FileSearch /><h3 id="filecare-duplicates">重复内容</h3><span>按内容哈希分组</span></div>
        <p>每组先选择要保留的文件；清理会删除副本和对应任务记录，并要求再次确认。</p>
        {!report.duplicates.length && <div className="filecare-empty">未发现内容完全相同的文件。</div>}
        {report.duplicates.map((group, index) => {
          const groupKey = [...group].sort().join('|')
          const keepId = keepers[groupKey] ?? ''
          const keep = itemById(keepId)
          return <article className="filecare-duplicate-group" key={groupKey || index}>
            <h4>重复组 {index + 1}</h4>
            <div className="filecare-duplicate-list">
              {group.map(taskId => {
                const item = itemById(taskId)
                if (!item) return null
                const isKeep = keepId === taskId
                const canRemove = keep && !isKeep && item.canModify && keep.canModify
                return <div className="filecare-duplicate-item" key={taskId}>
                  <label>
                    <input type="radio" name={`keep-${index}`} checked={isKeep} onChange={() => setKeepers(value => ({ ...value, [groupKey]: taskId }))} />
                    <span>{isKeep ? '保留此文件' : '设为保留文件'}</span>
                  </label>
                  <strong>{item.name}</strong>
                  <small>{item.directory}</small>
                  <small>{formatBytes(item.size)} · SHA-256 {item.sha256}</small>
                  <small>SHA-512 {item.sha512}</small>
                  {keep && !isKeep && <Button size="sm" variant="danger" disabled={busy || !canRemove}
                    title={!canRemove ? '文件当前不可修改' : undefined}
                    onClick={() => setPending({ type: 'remove', remove: item, keep })}>清理此副本</Button>}
                </div>
              })}
            </div>
            {keep && <p className="filecare-keep-note">保留副本：{keep.name} · {keep.directory}</p>}
          </article>
        })}
      </section>
    </> : <div className="filecare-empty filecare-start">{localBusy ? '正在扫描本地文件…' : '点击“开始扫描”后查看占用、校验和重复内容。'}</div>}

    <section className="filecare-section filecare-history" aria-labelledby="filecare-history-title">
      <div className="filecare-section-title"><Activity /><h3 id="filecare-history-title">历史时间轴</h3></div>
      <label className="filecare-history-select">选择任务查看历史事件
        <Select aria-label="选择任务查看历史事件" value={historyFor} disabled={!report || busy} onValueChange={id => void loadHistory(id)}
          options={[{ value: '', label: '未选择' }, ...(report?.items.map(item => ({ value: item.taskId, label: item.name })) ?? [])]} />
      </label>
      {historyBusy && <div className="filecare-empty">正在读取历史事件…</div>}
      {!historyBusy && historyFor && !history.length && <div className="filecare-empty">该任务暂无历史事件记录。</div>}
      {history.map((event, index) => <article className="filecare-event" key={`${event.at}-${index}`}>
        <time dateTime={new Date(event.at).toISOString()}>{new Date(event.at).toLocaleString(locale)}</time><span>{event.message}</span>
      </article>)}
    </section>

    {preview && <Dialog.Root open onOpenChange={open => { if (!open) setPreview(undefined) }}>
      <Dialog.Portal>
        <Dialog.Overlay className="dialog-overlay" />
        <Dialog.Content className="dialog filecare-preview" aria-describedby={undefined}>
          <header><Dialog.Title>本地预览</Dialog.Title><Dialog.Close asChild><Button variant="ghost" size="sm">关闭</Button></Dialog.Close></header>
          {preview.kind === 'text' ? <pre>{preview.content}</pre> : <img src={preview.content} alt="" aria-label="本地图片预览" referrerPolicy="no-referrer" />}
        </Dialog.Content>
      </Dialog.Portal>
    </Dialog.Root>}

    {pending?.type === 'remove' && <Confirm danger title="确认清理重复副本" submit="删除副本与任务记录"
      description="此操作会删除所选副本文件及其下载任务记录。保留副本会再次核验；此操作不可撤销。"
      onCancel={() => { if (!busy) setPending(undefined) }} busy={busy} onConfirm={() => void confirmAction()}>
      <div className="filecare-confirm-files">
        <div><b>将删除</b><strong>{pending.remove.name}</strong><span>{pending.remove.directory}</span><span>{formatBytes(pending.remove.size)}</span><code>SHA-256 {pending.remove.sha256}</code><code>SHA-512 {pending.remove.sha512}</code></div>
        <div><b>保留副本</b><strong>{pending.keep.name}</strong><span>{pending.keep.directory}</span><span>{formatBytes(pending.keep.size)}</span><code>SHA-256 {pending.keep.sha256}</code><code>SHA-512 {pending.keep.sha512}</code></div>
        {error && <p className="filecare-error" role="alert"><ErrorMessage code={error} /></p>}
      </div>
    </Confirm>}
    {pending?.type === 'organize' && <Confirm title="确认整理文件" submit="确认重命名"
      description="检查重命名前后的名称和路径。仅在再次确认后执行，不覆盖已有文件。"
      onCancel={() => { if (!busy) setPending(undefined) }} busy={busy} onConfirm={() => void confirmAction()}>
      <div className="filecare-confirm-files">
        <div><b>当前文件</b><strong>{pending.item.name}</strong><span>{pending.item.directory}</span><code>SHA-256 {pending.item.sha256}</code></div>
        <div><b>整理后</b><strong>{pending.item.suggestedName}</strong><span>{pending.item.directory}</span></div>
        {error && <p className="filecare-error" role="alert"><ErrorMessage code={error} /></p>}
      </div>
    </Confirm>}
  </div>
}
