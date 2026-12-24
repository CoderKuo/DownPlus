import { useEffect, useRef, useState } from 'react'
import { Call } from '@wailsio/runtime'
import { ArrowDown, FolderInput, FolderOpen, FolderSearch, RefreshCw, ShieldCheck } from 'lucide-react'
import { Button } from '@/components/ui/button'
import { Select } from '@/components/ui/select'
import { Confirm, useResource } from '@/features/centers/shared'
import { formatBytes } from '@/lib/utils'
import { desktop } from '@/services/desktop'
import { candidates, destination, fileRefs, recoverySelection, selectionLimit, type FileSearch, type LibraryFile, type LibraryMode, type LibraryResult } from './library'
import './library.css'

type Props = { disabled: boolean; onBusy: (value: boolean) => void; onChange: () => void }
const load = (): Promise<LibraryFile[]> => Call.ByName('main.TaskService.ListLibraryFiles')
const cancel = (): Promise<boolean> => Call.ByName('main.TaskService.CancelFileCareScan')

function Outcome({ code }: { code: string }) {
  switch (code) {
    case 'moved': return <>已移动并更新路径</>
    case 'recovered': return <>已重新关联</>
    case 'found': return <>找到匹配文件</>
    case 'verified': return <>校验通过</>
    case 'blocks': return <>分块匹配，无整文件参考值</>
    case 'unverified': return <>无可用校验记录</>
    case 'mismatch': return <>内容与下载记录不符</>
    case 'noMatch': return <>未找到匹配文件</>
    case 'cancelled': return <>已取消</>
    case 'busy': return <>文件正在使用，请稍后重试</>
    case 'changed': return <>任务或文件已变化，请刷新</>
    case 'missing': return <>文件缺失</>
    case 'unsafe': return <>路径不可用或包含链接</>
    case 'occupied': return <>目标已占用，未覆盖</>
    case 'retained': return <>已更新路径，请手动检查原文件</>
    case 'cleanup': return <>操作失败，请检查目标目录的残留文件</>
    default: return <>处理失败，请检查文件和目录权限</>
  }
}

export function LibraryFiles(props: Props) {
  const [mode, setMode] = useState<LibraryMode>()
  const [working, setWorking] = useState(false)
  const busy = working || props.disabled
  const toggle = (key: LibraryMode) => setMode(mode === key ? undefined : key)
  return <section className="fc-batch" aria-label="批量文件操作">
    <div className="fc-batch-tabs">
      <Button size="sm" variant="ghost" aria-pressed={mode === 'move'} disabled={busy} onClick={() => toggle('move')}><FolderInput />批量移动</Button>
      <Button size="sm" variant="ghost" aria-pressed={mode === 'recover'} disabled={busy} onClick={() => toggle('recover')}><FolderSearch />找回丢失文件</Button>
      <Button size="sm" variant="ghost" aria-pressed={mode === 'verify'} disabled={busy} onClick={() => toggle('verify')}><ShieldCheck />批量完整性校验</Button>
    </div>
    {mode && <LibraryPanel key={mode} mode={mode} {...props} onBusy={value => { setWorking(value); props.onBusy(value) }} />}
  </section>
}

function LibraryPanel({ mode, disabled, onBusy, onChange }: Props & { mode: LibraryMode }) {
  const { data, loading, error: loadError, refresh } = useResource(load)
  const [query, setQuery] = useState('')
  const [directory, setDirectory] = useState('')
  const [selected, setSelected] = useState<LibraryFile[]>([])
  const [choices, setChoices] = useState<Record<string, string>>({})
  const [search, setSearch] = useState<FileSearch>()
  const [results, setResults] = useState<LibraryResult[]>()
  const [pending, setPending] = useState(false)
  const [working, setWorking] = useState(false)
  const [picking, setPicking] = useState(false)
  const [error, setError] = useState('')
  const active = useRef(false)
  const cancelling = useRef(false)
  const move = mode === 'move'
  const recover = mode === 'recover'
  const visible = candidates(loadError ? [] : data ?? [], mode, query)
  const busy = disabled || working || picking || loading
  const { picks, conflict } = recoverySelection(selected, search, choices)
  const applying = !!search && !results
  const ready = !busy && (applying ? !conflict && picks.length > 0 : selected.length > 0 && (mode === 'verify' || !!directory))
  const selectedIds = new Set(selected.map(file => file.id))
  const rows = results ?? search?.items
  const outcomeFiles = new Map(selected.map(file => [file.id, file]))
  useEffect(() => () => {
    if (active.current && !cancelling.current) void cancel().catch(() => {})
    active.current = false
  }, [])

  function reset() {
    setSearch(undefined)
    setResults(undefined)
    setSelected([])
    setChoices({})
    setError('')
    setQuery('')
    void refresh()
  }

  async function pick() {
    setPicking(true)
    onBusy(true)
    setError('')
    try {
      const folder = await desktop.PickDirectory()
      if (folder) setDirectory(folder)
    } catch {
      setError('pick')
    } finally {
      setPicking(false)
      onBusy(false)
    }
  }

  async function run() {
    if (!ready || active.current || ((move || applying) && !pending)) return
    setPending(false)
    active.current = true
    cancelling.current = false
    setError('')
    setWorking(true)
    onBusy(true)
    const refs = fileRefs(selected)
    try {
      if (move) {
        setResults(await Call.ByName('main.TaskService.MoveCompletedFiles', refs, directory))
      } else if (applying) {
        setResults(await Call.ByName('main.TaskService.RecoverCompletedFiles', picks, directory))
      } else if (recover) {
        setSearch(await Call.ByName('main.TaskService.FindMissingFiles', refs, directory))
      } else {
        setResults(await Call.ByName('main.TaskService.VerifyCompletedFiles', refs))
      }
    } catch {
      if (move || applying) {
        setError('uncertain')
        setResults([])
      } else setError(cancelling.current ? 'cancelled' : 'failed')
    } finally {
      if (move || applying) onChange()
      active.current = false
      setWorking(false)
      onBusy(false)
    }
  }

  async function stop() {
    if (!active.current || cancelling.current) return
    cancelling.current = true
    try {
      if (await cancel()) return
    } catch { /* Report the failure only if the job is still active. */ }
    cancelling.current = false
    if (active.current) setError('cancel')
  }

  return <div className="fc-batch-panel">
    <p>{move ? '选择已完成的普通文件。保留文件名，不覆盖已有文件。' : recover
      ? '仅列出原路径缺失的任务。在所选目录及子目录中按大小筛选，再核对内容哈希。'
      : '重新计算 SHA-256 和 SHA-512，核对下载时的摘要和分块记录。不会修改文件。'}</p>
    {error && <p className="filecare-error" role="alert">{error === 'pick' ? '无法选择目录，请重试。' : error === 'cancel' ? '取消操作失败，请重试。'
      : error === 'uncertain' ? '操作结果未确认，请重新读取列表并核对文件。' : error === 'cancelled' ? '已取消' : '无法完成操作，请检查目录和任务状态。'}</p>}
    {mode !== 'verify' && <div className="fc-batch-folder">
      <Button variant="outline" size="sm" disabled={busy || !!rows} onClick={() => void pick()}><FolderOpen />{move ? '选择目标目录' : '选择查找目录'}</Button>
      <code>{directory || '尚未选择目录'}</code>
    </div>}
    {!rows && <>
      <div className="fc-batch-tools">
        <input type="search" aria-label="筛选文件" placeholder="按文件名或路径筛选" disabled={busy} value={query} onChange={event => setQuery(event.target.value)} />
        <Button variant="ghost" size="sm" disabled={busy || !visible.length} onClick={() => setSelected(visible.slice(0, selectionLimit))}>
          {visible.length > selectionLimit ? '选择前 100 项' : '全选当前列表'}
        </Button>
        <Button variant="ghost" size="sm" disabled={busy || !selected.length} onClick={() => setSelected([])}>清空选择</Button>
        <Button variant="ghost" size="sm" disabled={busy} onClick={reset}><RefreshCw />刷新列表</Button>
      </div>
      {loading ? <p role="status">正在读取文件列表…</p> : loadError ? <p role="alert">无法读取文件列表，请刷新重试。</p>
        : !visible.length ? <p className="filecare-empty">{recover && !query ? '没有丢失的已完成文件。' : '没有符合条件的已完成文件。'}</p>
        : <div className="fc-batch-list">{visible.map(file => <label key={file.id} className="filecare-row">
          <input type="checkbox" aria-label={file.name} checked={selectedIds.has(file.id)} disabled={busy || (!selectedIds.has(file.id) && selected.length >= selectionLimit)}
            onChange={event => setSelected(event.target.checked ? [...selected, file] : selected.filter(item => item.id !== file.id))} />
          <span className="filecare-file"><strong>{file.name}</strong><small>{file.path}</small></span>
          {file.state !== 'ready' && <span className="filecare-valid"><Outcome code={file.state} /></span>}
          <span>{formatBytes(file.size)}</span>
        </label>)}</div>}
    </>}
    {applying && search && <>
      <p role="status">{`已核对 ${search.checked} 个候选文件，跳过 ${search.skipped} 项。请逐项选择要关联的文件。`}</p>
      {search.limited && <p className="filecare-error" role="alert">已达目录深度、文件数量或匹配数量上限，请缩小查找范围。</p>}
      {conflict && <p className="filecare-error" role="alert">同一路径不能关联到多个任务。</p>}
    </>}
    {rows && <div className="fc-batch-list" aria-live="polite">{rows.map(row => {
      const file = outcomeFiles.get(row.id)
      if (!file) return null
      return <article key={row.id} className="fc-batch-outcome">
        <div className="filecare-file">
          <strong>{file.name}</strong><small>{file.path}</small>
          {['moved', 'retained', 'recovered'].includes(row.code) && <small>→ {destination(directory, choices[row.id] ?? file.name)}</small>}
          {row.sha256 && <small>SHA-256 · {row.sha256}</small>}
          {row.sha512 && <small>SHA-512 · {row.sha512}</small>}
          {row.sha256 && file.sha256 && <small>参考 SHA-256 · {file.sha256}</small>}
          {row.sha512 && file.sha512 && <small>参考 SHA-512 · {file.sha512}</small>}
        </div>
        <span data-ok={['moved', 'verified', 'blocks', 'recovered', 'found'].includes(row.code)}><Outcome code={row.code} /></span>
        {applying && !!row.matches?.length && <Select aria-label={`选择匹配文件：${file.name}`} disabled={busy} value={choices[row.id] ?? ''}
          onValueChange={relative => setChoices(current => ({ ...current, [row.id]: relative }))}
          options={[{ value: '', label: '暂不关联' }, ...row.matches.map(relative => ({ value: relative, label: relative }))]} />}
      </article>
    })}</div>}
    <div className="fc-batch-footer">
      {working ? <><span role="status">{move ? '正在核验并移动…' : applying ? '正在重新核验并关联…' : recover ? '正在查找匹配文件…' : '正在计算文件哈希…'}</span>
        <Button variant="outline" size="sm" onClick={() => void stop()}>取消操作</Button></> : <>
        {!results && <span>{applying ? `将关联 ${picks.length} 项` : `已选 ${selected.length} / 100 项`}</span>}
        {rows && <Button variant="outline" size="sm" disabled={busy} onClick={reset}>重新选择</Button>}
        {!results && <Button size="sm" disabled={!ready} onClick={() => move || applying ? setPending(true) : void run()}>
          {move ? '预览移动' : applying ? '预览关联' : recover ? '开始查找' : '开始校验'}
        </Button>}
      </>}
    </div>
    {pending && <Confirm title={move ? '确认批量移动' : '确认找回文件'} submit={move ? '确认移动' : '确认关联'}
      description={move ? '将逐个核验文件、更新任务路径并移除原文件。遇到冲突会跳过，不会覆盖。' : '将再次核验内容并更新任务路径和文件名，不移动或删除磁盘文件。'}
      onCancel={() => setPending(false)} onConfirm={() => void run()}>
      <div className="filecare-confirm-files fc-batch-confirm">{selected.map(file => {
        const relative = move ? file.name : choices[file.id]
        return relative && <div key={file.id}><strong>{file.path}</strong><ArrowDown size={14} /><code>{destination(directory, relative)}</code></div>
      })}</div>
    </Confirm>}
  </div>
}
