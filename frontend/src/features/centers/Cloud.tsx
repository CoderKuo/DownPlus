import { useRef, useState, type FormEvent } from 'react'
import { ArrowUp, CloudCog, CloudDownload, CloudUpload, Copy, File, Folder, FolderOpen, FolderPlus,
  FolderSymlink, LoaderCircle, Server, ShieldCheck, Trash2 } from 'lucide-react'
import { Button, IconButton } from '@/components/ui/button'
import { Select } from '@/components/ui/select'
import { errorText, formatBytes, parseDownloadURL } from '@/lib/utils'
import { centers, type CloudEntry, type CloudRequest } from '@/services/centers'
import { Confirm, Empty, Failure, Toolbar } from './shared'

type Action = CloudRequest['action']
type Protocol = CloudRequest['protocol']
const operations = {
  list: { name: '浏览目录', Icon: FolderOpen },
  download: { name: '下载', Icon: CloudDownload },
  upload: { name: '上传', Icon: CloudUpload },
  mkdir: { name: '新建目录', Icon: FolderPlus },
  move: { name: '移动', Icon: FolderSymlink },
  copy: { name: '复制', Icon: Copy },
  delete: { name: '删除', Icon: Trash2 },
}
const actions = Object.keys(operations) as Action[]

function initial(protocol: Protocol): CloudRequest {
  return { protocol, action: protocol === 's3' ? 'download' : 'list', url: '', path: '', destination: '', username: '', confirm: false }
}

function cloudURL(raw: string) {
  const parsed = parseDownloadURL(raw)
  if (!parsed || parsed.username || parsed.password || raw.includes('#')) return null
  if (parsed.protocol === 'https:') return parsed
  return parsed.protocol === 'http:' && (/^127(?:\.\d{1,3}){3}$/.test(parsed.hostname) || parsed.hostname === '[::1]') ? parsed : null
}

function validate(request: CloudRequest) {
  const { protocol, action, url, path, username, destination } = request
  const source = cloudURL(url)
  if (!source) return '请输入不含账号和密码的 HTTPS 地址，仅本机回环 IP 可以使用 HTTP。'
  if (action !== 'list' && (source.pathname === '/' || (action !== 'mkdir' && source.pathname.endsWith('/')))) {
    return action === 'mkdir' ? '请填写要创建的完整目录地址。' : '请填写包含文件名的完整地址。'
  }
  if (protocol === 's3') {
    const signatures = [...source.searchParams].filter(([key]) => /^(x-amz-)?signature$/i.test(key))
    if (signatures.length !== 1 || !signatures[0]?.[1].trim()) return '请使用带签名参数的 S3 预签名地址。'
  }
  if (username && (username.includes(':') || source.protocol !== 'https:' || source.search)) {
    return '使用系统凭据时请填写不带查询参数的 HTTPS 地址，用户名不能包含冒号。'
  }
  if (action === 'upload' || action === 'download') {
    if (path.split(/[/\\]/).some(part => !part || part === '.' || part === '..' || part.includes(':'))) {
      return '请填写下载目录内的相对文件路径，不可使用绝对路径或上级目录。'
    }
  } else if (source.search) return '此操作不支持带查询参数的地址。'
  if (action === 'move' || action === 'copy') {
    const target = cloudURL(destination)
    if (!target || source.origin !== target.origin || target.search || target.pathname === source.pathname || target.pathname.endsWith('/')) {
      return '目标地址须为同一 WebDAV 服务器上的另一个文件地址。'
    }
  }
  return ''
}

function CloudConfirm({ request, close, submit }: { request: CloudRequest; close: () => void; submit: () => void }) {
  const label = operations[request.action].name
  const deleting = request.action === 'delete'
  return <Confirm title={`确认${label}`} danger={deleting} submit={`确认${label}`}
    description={deleting ? '将直接删除此云端文件，此操作无法撤销。' : '此操作将更改云端内容，请核对地址和文件。'}
    onCancel={close} onConfirm={submit}>
    <dl className="center-data">
      {request.path && <><dt>本地文件</dt><dd>{request.path}</dd></>}
      <dt>云端地址</dt><dd>{request.url.split('?')[0]}</dd>
      {request.destination && <><dt>目标地址</dt><dd>{request.destination}</dd></>}
      {request.username && <><dt>用户名</dt><dd>{request.username}</dd></>}
    </dl>
  </Confirm>
}

export function Cloud() {
  const [draft, setDraft] = useState(() => initial('webdav'))
  const [entries, setEntries] = useState<CloudEntry[]>()
  const [parents, setParents] = useState<string[]>([])
  const [collection, setCollection] = useState<{ url: string; parents: string[] }>()
  const [pending, setPending] = useState(false)
  const [confirmation, setConfirmation] = useState<CloudRequest>()
  const [error, setError] = useState('')
  const [status, setStatus] = useState('')
  const scroll = useRef<HTMLDivElement>(null)
  const { protocol, action } = draft
  const s3 = protocol === 's3'
  const transfer = action === 'upload' || action === 'download'
  const needsTarget = action === 'move' || action === 'copy'
  const { name, Icon } = operations[action]

  function edit(next: Partial<CloudRequest>) {
    if (next.protocol || next.username !== undefined || (next.url !== undefined && !next.action)) setCollection(undefined)
    else if (entries && next.action && next.action !== 'list') setCollection({ url: draft.url.trim(), parents })
    setDraft({ ...draft, ...next })
    setEntries(undefined)
    setParents([])
    setError('')
    setStatus('')
  }
  async function run(request: CloudRequest, history: string[] = []) {
    if (pending) return
    setPending(true)
    setConfirmation(undefined)
    setError('')
    setStatus('')
    setEntries(undefined)
    try {
      const result = await centers.Cloud(request)
      if (request.action === 'list') {
        setParents(history)
        setEntries(result ?? [])
      } else {
        setStatus(`${operations[request.action].name}完成`)
        // 临时授权链接不进任务队列、历史、提示或持久化存储。
        setDraft({ ...initial(request.protocol), action: request.action, username: request.username })
      }
    } catch (e) {
      setError(errorText(e).replace(/https?:\/\/[^\s]+/gi, '云端地址'))
    } finally {
      setPending(false)
    }
  }
  function execute(event: FormEvent) {
    event.preventDefault()
    const request = { ...draft, url: draft.url.trim(), username: draft.username.trim(),
      path: draft.path.trim(), destination: draft.destination.trim() }
    const message = validate(request)
    if (message) { setError(message); return }
    if (action === 'list' || action === 'download') void run(request, parents)
    else setConfirmation(request)
  }
  function browse(url: string, history: string[]) {
    const request = { ...initial('webdav'), url, username: draft.username.trim() }
    const message = validate(request)
    if (message) { setError(message); return }
    setCollection(undefined)
    setDraft(request)
    scroll.current?.scrollTo(0, 0)
    void run(request, history)
  }
  function select(entry: CloudEntry, next: Action) {
    if (entry.directory) browse(entry.url, [...parents, draft.url.trim()])
    else {
      edit({ action: next, url: entry.url, path: next === 'download' ? entry.name : '' })
      scroll.current?.scrollTo(0, 0)
    }
  }
  return <>
    <Toolbar title="云服务">
      {collection && <Button variant="ghost" size="sm" disabled={pending}
        onClick={() => browse(collection.url, collection.parents)}><FolderOpen size={15} />返回目录</Button>}
      <div role="group" aria-label="云服务协议" className="segmented cloud-protocol">
        <button type="button" disabled={pending} aria-pressed={!s3} onClick={() => s3 && edit(initial('webdav'))}>
          <Server size={14} />WebDAV
        </button>
        <button type="button" disabled={pending} aria-pressed={s3} onClick={() => !s3 && edit(initial('s3'))}>
          <CloudCog size={15} />S3
        </button>
      </div>
    </Toolbar>
    <div className="center-scroll" ref={scroll}>
      <form className="cloud-form" autoComplete="off" noValidate onSubmit={execute}>
        <fieldset disabled={pending}>
          <label className="field">操作类型
            <Select value={action} onValueChange={action => edit({ action, path: '', destination: '', url: s3 ? '' : draft.url })}
              options={actions.filter(key => !s3 || key === 'download' || key === 'upload').map(key =>
                ({ value: key, label: operations[key].name }))} />
          </label>
          <label className="field cloud-url">{s3 ? 'S3 预签名地址' : '云端地址'}
            <input type="url" value={draft.url} onChange={e => edit({ url: e.target.value })} spellCheck={false}
              placeholder={s3 ? '粘贴此对象的临时授权链接' : action === 'list' || action === 'mkdir' ? 'https://example.org/dav/' : 'https://example.org/dav/file.zip'} />
          </label>
          {!s3 && <label className="field cloud-user">用户名（可选）
            <input value={draft.username} placeholder="使用系统凭据" autoComplete="off" spellCheck={false}
              onChange={e => edit({ username: e.target.value })} />
          </label>}
          {transfer && <label className="field cloud-file">本地文件路径
            <input value={draft.path} spellCheck={false} placeholder="相对下载目录，例如 docs/file.zip"
              onChange={e => edit({ path: e.target.value })} />
          </label>}
          {needsTarget && <label className="field cloud-file">目标地址
            <input value={draft.destination} type="url" spellCheck={false} placeholder="同一服务器上的完整文件地址"
              onChange={e => edit({ destination: e.target.value })} />
          </label>}
          <Button type="submit" variant={action === 'delete' ? 'danger' : 'default'} disabled={!draft.url.trim()}>
            {pending ? <LoaderCircle size={16} className="animate-spin" /> : <Icon size={16} />}{name}
          </Button>
        </fieldset>
        <p className="cloud-hint"><ShieldCheck size={15} />{s3
          ? `仅使用授权的 ${action === 'download' ? 'GET' : 'PUT'} 预签名链接。链接不会保存到任务列表。`
          : '使用 HTTPS 地址。填写用户名时从系统凭据读取密码，请勿在地址中填写账号或密码。'}</p>
        {transfer && <p>本地文件必须位于默认下载目录中，子目录需已存在。传输不会覆盖已有文件。</p>}
      </form>
      <Failure message={error} />
      {status && <div role="status" className="cloud-status"><ShieldCheck size={16} />{status}</div>}
      {entries && <>
        <div className="center-caption">目录内容 · {entries.length} 项
          {parents.length > 0 && <Button variant="ghost" className="text-xs" size="sm"
            onClick={() => browse(parents[parents.length - 1]!, parents.slice(0, -1))}><ArrowUp size={14} />返回上一级</Button>}
        </div>
        {entries.length === 0 ? <Empty title="此目录为空" Icon={Folder}>可以切换至上传或新建目录。</Empty>
          : <ul>{entries.map(entry => {
            const EntryIcon = entry.directory ? Folder : File
            return <li key={entry.url} className="center-item cloud-entry">
              <button type="button" className="flex min-w-0 flex-1 items-center gap-3" title={entry.name}
                onClick={() => select(entry, 'download')}><EntryIcon size={18} /><span className="truncate">{entry.name}</span></button>
              <span className="text-xs text-muted">{entry.directory ? '文件夹' : formatBytes(entry.size)}</span>
              <div className="center-actions">
                {entry.directory ? <Button variant="ghost" size="sm" onClick={() => select(entry, 'list')}>打开</Button>
                  : (['download', 'copy', 'move', 'delete'] as const).map(key => {
                    const OpIcon = operations[key].Icon
                    return <IconButton key={key} label={`${operations[key].name} ${entry.name}`} size="xs"
                      onClick={() => select(entry, key)}><OpIcon size={15} /></IconButton>
                  })}
              </div>
            </li>
          })}</ul>}
      </>}
      {!entries && !pending && !error && !status && action === 'list' && <Empty Icon={Server} title="浏览 WebDAV 目录">
        输入目录地址后，可选择云端文件进行下载、复制或移动。
      </Empty>}
    </div>
    {confirmation && <CloudConfirm request={confirmation} close={() => setConfirmation(undefined)}
      submit={() => void run({ ...confirmation, confirm: true })} />}
  </>
}
