import { useEffect, useMemo, useState } from 'react'
import * as QRCode from 'qrcode'
import { getLocale } from '@/i18n'
import { ArrowDownToLine, Check, Clipboard, FilePlus2, History, Link2, PackageOpen, QrCode, Share2, Trash2 } from 'lucide-react'
import { Button, IconButton } from '@/components/ui/button'
import { useSelectionMark } from '@/components/ui/selection-mark'
import { OnlineShare } from './OnlineShare'
import { Confirm } from '@/features/centers/shared'
import { desktop } from '@/services/desktop'
import { notify, setView, useView } from '@/stores/view'
import { useTaskStore } from '@/stores/tasks'
import type { Input, Task } from '@/types/task'
import { decodeShare, encodeShare, sanitizeShareItem, type ShareBundle, type ShareItem } from './codec'
import { clearShareHistory, readShareHistory, rememberShare, removeShare, type ShareHistoryEntry } from './history'
import './sharing.css'

const sharingTabs = ['create', 'receive', 'online', 'history'] as const
type Tab = typeof sharingTabs[number]
type Result = { title: string; note: string; code: string }
type QRState = { data?: string; unavailable: boolean }

const posterLabels = {
  instructions: '扫码复制口令，到分享中心粘贴解析；如设置密码，请另行告知。',
  footer: 'DownPlus 离线分享口令 · 不会自动开始下载',
}
const shareDefaults = { title: 'DownPlus 资源合集' }

function safeItem(task: Task): ShareItem | null {
  try {
    return sanitizeShareItem({
      name: task.name, url: task.url,
      sha256: task.expectedSHA256 || task.sha256 || undefined,
      sha512: task.expectedSHA512 || task.sha512 || undefined,
    })
  } catch { return null }
}

function errorLabel(error: unknown) {
  const code = typeof error === 'object' && error !== null && 'code' in error ? String(error.code) : ''
  if (code === 'PASSWORD_REQUIRED') return '此口令需要解锁密码。'
  if (code === 'AUTHENTICATION_FAILED') return '解锁密码错误，或口令已损坏。'
  if (code === 'CHECKSUM_MISMATCH') return '口令校验失败，内容可能已损坏。'
  if (code === 'LIMIT_EXCEEDED') return '口令或资源数量超出上限。'
  return '口令格式无效，或包含不安全的资源链接。'
}

function dateLabel(value: number) {
  try { return new Intl.DateTimeFormat(getLocale(), { dateStyle: 'medium', timeStyle: 'short' }).format(value) }
  catch { return new Date(value).toLocaleString(getLocale()) }
}

async function savePoster(result: Result) {
  const qr = await QRCode.toDataURL(result.code, { errorCorrectionLevel: 'M', margin: 4, width: 620 })
  const image = new Image()
  image.src = qr
  await image.decode()
  const canvas = document.createElement('canvas')
  canvas.width = 900
  canvas.height = 1120
  const context = canvas.getContext('2d')
  if (!context) throw new Error('canvas')
  context.fillStyle = '#fff'
  context.fillRect(0, 0, canvas.width, canvas.height)
  context.fillStyle = '#151923'
  context.font = '600 38px system-ui, sans-serif'
  context.fillText('DownPlus · D+ Share', 72, 84)
  context.font = '600 32px system-ui, sans-serif'
  context.fillText(result.title.slice(0, 40), 72, 146, 756)
  context.fillStyle = '#646b78'
  context.font = '20px system-ui, sans-serif'
  const note = result.note.trim().slice(0, 160)
  if (note) context.fillText(note, 72, 190, 756)
  context.fillStyle = '#fff'
  context.fillRect(140, 225, 620, 620)
  context.drawImage(image, 140, 225, 620, 620)
  context.fillStyle = '#555d69'
  context.font = '20px system-ui, sans-serif'
  context.fillText(posterLabels.instructions, 72, 900, 756)
  context.font = '16px system-ui, sans-serif'
  context.fillText(posterLabels.footer, 72, 950, 756)
  const link = document.createElement('a')
  link.download = `DPlus-${result.title.replace(/[\\/:*?"<>|\u0000-\u001f]/g, '_').slice(0, 40) || 'Share'}.png`
  link.href = canvas.toDataURL('image/png')
  link.click()
}

export function Sharing() {
  const ids = useTaskStore(state => state.ids)
  const tasks = useTaskStore(state => state.tasks)
  const request = useView(state => state.shareRequest)
  const safeTasks = useMemo(() => ids.flatMap(id => {
    const task = tasks[id]
    if (!task || task.trashed) return []
    const item = safeItem(task)
    return item ? [{ id, item }] : []
  }), [ids, tasks])
  const allTasks = useMemo(() => ids.flatMap(id => {
    const task = tasks[id]
    return task && !task.trashed ? [{ id, task }] : []
  }), [ids, tasks])
  const [tab, setTab] = useState<Tab>('create')
  const mark = useSelectionMark('line')
  const [selected, setSelected] = useState<Set<string>>(() => new Set())
  const [title, setTitle] = useState('')
  const [note, setNote] = useState('')
  const [passphrase, setPassphrase] = useState('')
  const [confirmPassphrase, setConfirmPassphrase] = useState('')
  const [result, setResult] = useState<Result>()
  const [qr, setQR] = useState<QRState>({ unavailable: false })
  const [code, setCode] = useState('')
  const [unlock, setUnlock] = useState('')
  const [preview, setPreview] = useState<ShareBundle>()
  const [receiveSelected, setReceiveSelected] = useState<Set<number>>(() => new Set())
  const [targetDirectory, setTargetDirectory] = useState('')
  const [confirmAdd, setConfirmAdd] = useState(false)
  const [pending, setPending] = useState(false)
  const [problem, setError] = useState('')
  const [history, setHistory] = useState<ShareHistoryEntry[]>(() => readShareHistory())

  useEffect(() => {
    if (!request?.length) return
    setTab('create')
    setSelected(new Set(request))
    setResult(undefined)
    setView({ shareRequest: null })
  }, [request])

  useEffect(() => {
    let disposed = false
    if (!result) {
      setQR({ unavailable: false })
      return () => { disposed = true }
    }
    setQR({ unavailable: false })
    void QRCode.toDataURL(result.code, { errorCorrectionLevel: 'M', margin: 4, width: 260 })
      .then(data => { if (!disposed) setQR({ data, unavailable: false }) })
      .catch(() => { if (!disposed) setQR({ unavailable: true }) })
    return () => { disposed = true }
  }, [result])

  const selectedTasks = safeTasks.filter(({ id }) => selected.has(id))
  const existingURLs = useMemo(() => new Set(Object.values(tasks).filter(task => !task.trashed).map(task => task.url)), [tasks])
  const incoming = useMemo(() => {
    const seen = new Set(existingURLs)
    return (preview?.items ?? []).map((item, index) => {
      const duplicate = seen.has(item.url)
      seen.add(item.url)
      return { item, index, duplicate }
    })
  }, [preview, existingURLs])
  const chosenIncoming = incoming.filter(({ index, duplicate }) => !duplicate && receiveSelected.has(index))
  const addableCount = incoming.filter(({ duplicate }) => !duplicate).length

  function remember(entry: ShareHistoryEntry) {
    rememberShare(entry)
    setHistory(current => [entry, ...current.filter(value => value.id !== entry.id)].slice(0, 50))
  }

  async function createShare() {
    if (pending || !selectedTasks.length || (passphrase && passphrase !== confirmPassphrase)) return
    setPending(true)
    setError('')
    try {
      const bundle: ShareBundle = {
        version: 1,
        title: title.trim() || shareDefaults.title,
        note,
        createdAt: Date.now(),
        items: selectedTasks.map(({ item }) => item),
      }
      const shareCode = await encodeShare(bundle, passphrase || undefined)
      const next = { title: bundle.title, note: bundle.note, code: shareCode }
      setResult(next)
      const entry: ShareHistoryEntry = {
        id: globalThis.crypto.randomUUID(), title: bundle.title, createdAt: bundle.createdAt,
        count: bundle.items.length, direction: 'sent', code: shareCode,
      }
      remember(entry)
    } catch {
      setError('无法生成口令。请移除不安全链接，并检查口令长度和资源数量。')
    } finally { setPending(false) }
  }

  async function copy(value: string) {
    try {
      await navigator.clipboard.writeText(value)
      notify('已复制离线分享口令。')
    } catch { setError('无法写入剪贴板，请手动选择并复制口令。') }
  }

  function resetPreview(value: string) {
    setCode(value)
    setUnlock('')
    setPreview(undefined)
    setReceiveSelected(new Set())
    setTargetDirectory('')
    setConfirmAdd(false)
    setError('')
  }
  async function parseCode() {
    if (pending || !code.trim()) return
    setPending(true)
    setError('')
    setPreview(undefined)
    setReceiveSelected(new Set())
    setTargetDirectory('')
    try {
      const bundle = await decodeShare(code.trim(), unlock || undefined)
      setPreview(bundle)
      setTab('receive')
      const entry: ShareHistoryEntry = {
        id: globalThis.crypto.randomUUID(), title: bundle.title, createdAt: Date.now(),
        count: bundle.items.length, direction: 'received',
      }
      remember(entry)
    } catch (error) { setError(errorLabel(error)) }
    finally { setPending(false) }
  }

  async function pickDirectory() {
    setError('')
    try {
      const chosen = await desktop.PickDirectory()
      if (chosen) setTargetDirectory(chosen)
    } catch { setError('无法选择目录，请重试。') }
  }

  async function addPausedTasks() {
    if (pending || !preview || !targetDirectory || !chosenIncoming.length) return
    setPending(true)
    setError('')
    const inputs: Input[] = chosenIncoming.map(({ item }) => ({
      url: item.url, name: item.name, directory: targetDirectory,
      expectedSHA256: item.sha256 ?? '', expectedSHA512: item.sha512 ?? '',
      policy: 'smart', startPaused: true,
    }))
    try {
      await desktop.CreateBatch(inputs)
      notify(`已添加 ${inputs.length} 个暂停任务；请检查后手动开始下载。`)
      setPreview(undefined)
      setCode('')
      setUnlock('')
      setReceiveSelected(new Set())
      setTargetDirectory('')
      setConfirmAdd(false)
    } catch { setError('未能添加任务。请刷新任务列表后检查重复项和目标目录。') }
    finally { setPending(false) }
  }

  function showHistory(entry: ShareHistoryEntry) {
    if (!entry.code) return
    setResult({ title: entry.title, note: '', code: entry.code })
    setTab('create')
    setError('')
  }

  function deleteEntry(id: string) {
    removeShare(id)
    setHistory(current => current.filter(entry => entry.id !== id))
  }

  function clearHistory() {
    clearShareHistory()
    setHistory([])
  }

  return <section className="sharing setting-body" aria-label="分享中心">
    <header className="sharing-header">
      <div><h2><Share2 size={17} />分享中心</h2><p>离线口令只包含筛选后的公开资源地址和校验值，不包含账户、Cookie、令牌或下载目录。</p></div>
    </header>
    <nav className="sharing-tabs" aria-label="分享操作">
      {sharingTabs.map(key => <button key={key} type="button" disabled={pending}
        aria-current={tab === key ? 'page' : undefined} onClick={() => {
          setTab(key); setError('')
          if (key === 'history') setHistory(readShareHistory())
        }}>
        {key === 'create' ? '创建分享口令' : key === 'receive' ? '接收口令' : key === 'online' ? '在线短口令' : <><History size={14} />历史记录</>}
        {mark(tab === key)}
      </button>)}
    </nav>
    {problem && <p className="sharing-problem" role="alert">{problem}</p>}
    {tab === 'online' && <OnlineShare source={result} receive={value => { resetPreview(value); setTab('receive') }} create={() => setTab('create')} />}

    {tab === 'create' && <div className="sharing-content">
      <div className="sharing-form">
        <label>资源合集名称<input value={title} maxLength={160} onChange={event => setTitle(event.target.value)} placeholder="例如：旅行照片" /></label>
        <label>分享说明<textarea value={note} maxLength={500} rows={2} onChange={event => setNote(event.target.value)} placeholder="可选" /></label>
        <div className="sharing-passwords">
          <label>设置解锁口令（可选）<input type="password" autoComplete="new-password" value={passphrase} maxLength={1024} onChange={event => setPassphrase(event.target.value)} /></label>
          {passphrase && <label>再次输入口令<input type="password" autoComplete="new-password" value={confirmPassphrase} onChange={event => setConfirmPassphrase(event.target.value)} /></label>}
        </div>
        {passphrase && passphrase !== confirmPassphrase && <p className="sharing-muted">两次输入的口令不一致。</p>}
      </div>
      <div className="sharing-list-head"><strong>可分享任务</strong><span>{selectedTasks.length} / {safeTasks.length} 已选择；{allTasks.length - safeTasks.length} 项因链接含敏感或私有信息而排除</span></div>
      {!safeTasks.length ? <p className="sharing-empty">当前没有可安全分享的任务链接。仅支持公开 HTTP(S) 且不含参数的链接。</p> :
        <ul className="sharing-resource-list">{safeTasks.map(({ id, item }) => <li key={id}>
          <label><input type="checkbox" checked={selected.has(id)} onChange={event => setSelected(current => {
            const next = new Set(current)
            if (event.target.checked) next.add(id); else next.delete(id)
            return next
          })} /><span className="sharing-resource-name">{item.name}</span><small>{item.url}</small></label>
          {(item.sha256 || item.sha512) && <span className="sharing-hash" title="包含预期校验值"><Check size={14} />校验值</span>}
        </li>)}</ul>}
      <div className="sharing-actions"><Button disabled={pending || !selectedTasks.length || (!!passphrase && passphrase !== confirmPassphrase)} onClick={() => void createShare()}>
        <PackageOpen size={15} />{pending ? '正在生成…' : '生成离线口令'}
      </Button><Button size="sm" variant="outline" disabled={!safeTasks.length} onClick={() => setSelected(new Set(safeTasks.map(item => item.id)))}>全选可分享项</Button>
        <Button size="sm" variant="ghost" disabled={!selected.size} onClick={() => setSelected(new Set())}>清除选择</Button></div>
      {result && <section className="sharing-result" aria-label="生成的分享口令">
        <div className="sharing-result-header"><h3><Link2 size={15} />{result.title}</h3><div className="sharing-actions">
          <Button size="sm" variant="outline" disabled={pending} onClick={() => { setError(''); setTab('online') }}><Share2 size={14} />转为短口令</Button>
          <Button size="sm" variant="outline" onClick={() => void copy(result.code)}><Clipboard size={14} />复制口令</Button>
          <Button size="sm" variant="outline" disabled={qr.unavailable || !qr.data} onClick={() => void savePoster(result).catch(() => setError('无法生成海报。'))}><ArrowDownToLine size={14} />保存分享海报</Button>
        </div></div>
        <textarea className="sharing-code" aria-label="离线分享口令" readOnly rows={4} value={result.code} />
        <div className="sharing-qr">
          {qr.data ? <img src={qr.data} role="img" aria-label="离线分享口令二维码" alt="" /> : <QrCode size={28} aria-hidden />}
          <p>{qr.data ? '扫码后仍需在分享中心粘贴或导入口令；口令不会自动下载。' : qr.unavailable ? '口令内容较长，无法生成单张二维码；请复制完整口令分享。' : '正在生成二维码…'}</p>
        </div>
      </section>}
    </div>}

    {tab === 'receive' && <div className="sharing-content">
      <p className="sharing-safety">解析口令只显示预览，不创建任务、不启动下载，也不会打开文件。确认前请检查资源名称和链接。</p>
      <label className="sharing-paste">粘贴 D+ 离线分享口令<textarea value={code} rows={5} maxLength={65_536} disabled={pending} onChange={event => resetPreview(event.target.value)} placeholder="DP1.p.…" /></label>
      <label className="sharing-unlock">解锁口令（如发送者设置）<input type="password" autoComplete="off" value={unlock} onChange={event => setUnlock(event.target.value)} /></label>
      <div className="sharing-actions"><Button disabled={pending || !code.trim()} onClick={() => void parseCode()}><QrCode size={15} />{pending ? '正在校验…' : '解析并预览'}</Button>
        <Button size="sm" variant="outline" disabled={pending || (!code && !preview)} onClick={() => resetPreview('')}>清除预览</Button></div>
      {preview && <section className="sharing-preview" aria-label="资源合集预览">
        <h3>{preview.title}</h3>{preview.note && <p>{preview.note}</p>}
        <p className="sharing-muted">创建于 {dateLabel(preview.createdAt)} · {preview.items.length} 个资源</p>
        <ul className="sharing-resource-list">{incoming.map(({ item, index, duplicate }) => <li key={`${index}:${item.url}`} data-duplicate={duplicate}>
          <label><input type="checkbox" disabled={duplicate} checked={receiveSelected.has(index)} onChange={event => setReceiveSelected(current => {
            const next = new Set(current)
            if (event.target.checked) next.add(index); else next.delete(index)
            return next
          })} /><span className="sharing-resource-name">{item.name}</span><small>{item.url}</small></label>
          {duplicate ? <span className="sharing-duplicate">已存在，跳过重复项</span> : (item.sha256 || item.sha512) ? <span className="sharing-hash"><Check size={14} />含校验值</span> : null}
        </li>)}</ul>
        {addableCount > 0 && <div className="sharing-actions sharing-import-actions">
          <Button size="sm" variant="outline" disabled={pending} onClick={() => void pickDirectory()}><FilePlus2 size={14} />{targetDirectory ? '更改下载目录' : '选择下载目录'}</Button>
          {targetDirectory && <span className="sharing-directory" title={targetDirectory}>{targetDirectory}</span>}
          <Button className="ml-auto" disabled={pending || !targetDirectory || !chosenIncoming.length} onClick={() => setConfirmAdd(true)}>添加为暂停任务（{chosenIncoming.length}）</Button>
        </div>}
      </section>}
    </div>}

    {tab === 'history' && <div className="sharing-history">
      <div className="sharing-history-head"><p>本机保存最近 50 条记录；发送口令仅包含已筛选的公开链接。接收记录只保留标题与时间。</p>
        <Button size="sm" variant="outline" disabled={!history.length} onClick={clearHistory}><Trash2 size={14} />清空历史</Button></div>
      {!history.length ? <p className="sharing-empty">还没有分享记录。</p> : history.map(entry => <article className="sharing-history-item" key={entry.id}>
        <div><h3>{entry.title}</h3><p>{entry.direction === 'sent' ? '已发送' : '已接收'} · {entry.count} 个资源 · {dateLabel(entry.createdAt)}</p></div>
        <div className="sharing-actions">
          {entry.code && <><IconButton label="复制分享口令" size="xs" onClick={() => void copy(entry.code!)}><Clipboard size={14} /></IconButton>
            <Button size="sm" variant="outline" onClick={() => showHistory(entry)}><QrCode size={14} />查看口令</Button></>}
          <IconButton label="删除分享记录" size="xs" onClick={() => deleteEntry(entry.id)}><Trash2 size={14} /></IconButton>
        </div>
      </article>)}
    </div>}

    {confirmAdd && preview && <Confirm title="确认添加为暂停任务" description="仅将所选公开链接添加到任务列表。任务创建后保持暂停，不会自动开始下载。" submit={`添加 ${chosenIncoming.length} 个暂停任务`} onCancel={() => setConfirmAdd(false)} onConfirm={() => void addPausedTasks()}>
      <div><b>资源合集</b><br />{preview.title}</div><div><b>目标目录</b><br />{targetDirectory}</div><div><b>资源数量</b><br />{chosenIncoming.length} 个（已跳过 {incoming.length - addableCount} 个重复项）</div>
    </Confirm>}
  </section>
}
