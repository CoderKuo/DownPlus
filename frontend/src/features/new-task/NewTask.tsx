import { useState } from 'react'
import { ChevronRight, CircleAlert, Files, FolderOpen, Plus } from 'lucide-react'
import { Button } from '@/components/ui/button'
import { FormDialog } from '@/components/ui/dialog'
import { Select } from '@/components/ui/select'
import { SpeedLimitField } from '@/components/ui/SpeedLimitField'
import { DuplicateReview, type Review } from '@/features/naming/DuplicateReview'
import { naming } from '@/features/naming/service'
import { linkError, parseLinks, parseMirrors, parseSource } from '@/lib/links'
import { formatSpeedLimit, parseSpeedLimit, speedDraft, speedError } from '@/lib/speed'
import { policies } from '@/lib/tasks'
import { nextMinute } from '@/lib/local-time'
import { errorText, suggestedName, validateHashes } from '@/lib/utils'
import { desktop } from '@/services/desktop'
import { resolver } from '@/services/resolve'
import { useTaskStore } from '@/stores/tasks'
import { allTasks, notify } from '@/stores/view'
import type { Input, Policy } from '@/types/task'
import { LinkInput } from './LinkInput'
import { PolicySelect } from './PolicySelect'
import { formatOptions, resolvedFiles, resourceName, ResourcePreview } from './ResourcePreview'
import { defaultSharing, emptyLogin, isRemote, loginOptions, RemoteLogin, sharingOptions, SharingOptions } from './SourceOptions'
import { StartOptions, startOptions, startTitle, type StartPlan } from './StartOptions'
import { TorrentFiles, torrentSelection, type Priorities } from './TorrentFiles'
import { useResolution } from './useResolution'
import '@/styles/resolve.css'

export function NewTask({ initial = '' }: { initial?: string }) {
  const [links, setLinks] = useState(() => parseLinks(initial))
  const { urls, sources } = links
  const batch = urls.length > 1
  const raw = urls[0] ?? ''
  const source = batch ? undefined : sources[0]
  const resolution = useResolution()
  const { result, formatIndex, confirmed } = resolution
  const format = result?.formats?.[formatIndex]
  const bt = source?.kind === 'bt'
  const list = source?.kind === 'links' || result?.kind === 'links'
  const files = result?.torrent?.files
  const direct = result?.kind === 'plugin' ? parseSource(format?.url || '') : source
  const singleFile = !batch && !bt && !list && result?.kind !== 'media' && direct?.kind === 'http'
  const connections = !urls.length || list || singleFile || (batch && sources.some(entry => entry.kind === 'http'))
  const autoName = result ? resourceName(result, format, raw) : !source || bt || source.kind === 'media' ? '' : suggestedName(raw)
  const [name, setName] = useState('')
  const defaultDirectory = useTaskStore(state => state.directory)
  const [chosenDirectory, setDirectory] = useState<string>()
  const directory = chosenDirectory ?? defaultDirectory
  const [policy, setPolicy] = useState<Policy>('smart')
  const [sha256, setSha256] = useState('')
  const [sha512, setSha512] = useState('')
  const [maxConnections, setMaxConnections] = useState(0)
  const [limit, setLimit] = useState(() => speedDraft())
  const speedLimit = parseSpeedLimit(limit)
  const [advanced, setAdvanced] = useState(false)
  const [importing, setImporting] = useState(false)
  const [picking, setPicking] = useState(false)
  const [pickError, setPickError] = useState('')
  const [plan, setPlan] = useState<StartPlan>({ mode: 'now', priority: 0, time: '' })
  const [login, setLogin] = useState(emptyLogin)
  const [priorities, setPriorities] = useState<Priorities>({})
  const [sharing, setSharing] = useState(defaultSharing)
  const [mirrors, setMirrors] = useState('')
  const [http3, setHTTP3] = useState(false)
  const [review, setReview] = useState<Review>()
  const [templateName, setTemplateName] = useState('')
  const [templateChoice, setTemplateChoice] = useState('')
  const [templateError, setTemplateError] = useState('')
  type DownloadTemplate = {
    name: string
    directory: string
    policy: Policy
    maxConnections: number
    speedLimit: number
    mode: StartPlan['mode']
    priority: number
  }
  function readTemplates(): DownloadTemplate[] {
    try {
      const value: unknown = JSON.parse(localStorage.getItem('downplus.download-templates') || '[]')
      if (!Array.isArray(value)) return []
      return value.filter((item): item is DownloadTemplate =>
        !!item && typeof item.name === 'string' && item.name.length <= 40 &&
        typeof item.directory === 'string' && item.directory.length <= 4096 &&
        ['smart', 'strict', 'relaxed'].includes(item.policy) &&
        [0, 1, 2, 4, 8, 16, 32, 64].includes(item.maxConnections) &&
        Number.isSafeInteger(item.speedLimit) && item.speedLimit >= 0 && item.speedLimit <= 10 * 1024 ** 3 &&
        ['now', 'paused', 'scheduled'].includes(item.mode) && [-1, 0, 1].includes(item.priority),
      ).slice(0, 20)
    } catch {
      return []
    }
  }
  const [templates, setTemplates] = useState<DownloadTemplate[]>(readTemplates)

  function saveTemplate() {
    const name = templateName.trim()
    if (!name || name.length > 40) {
      setTemplateError('模板名称需为 1 到 40 个字符。')
      return
    }
    if (templates.some(item => item.name === name)) {
      setTemplateError('模板名称已存在。')
      return
    }
    if (templates.length >= 20) {
      setTemplateError('最多保存 20 个模板，请先删除一个。')
      return
    }
    if (speedLimit === null) {
      setTemplateError(speedError)
      return
    }
    const next = [...templates, {
      name, directory: directory.trim(), policy, maxConnections, speedLimit,
      mode: plan.mode, priority: plan.priority,
    }]
    try {
      localStorage.setItem('downplus.download-templates', JSON.stringify(next))
      setTemplates(next)
      setTemplateName('')
      setTemplateError('')
    } catch {
      setTemplateError('无法保存模板，请检查浏览器本地存储空间。')
    }
  }

  function useTemplate(name: string) {
    const item = templates.find(template => template.name === name)
    if (!item) return
    setDirectory(item.directory)
    setPolicy(item.policy)
    setMaxConnections(item.maxConnections)
    setLimit(speedDraft(item.speedLimit))
    setPlan({
      mode: item.mode,
      priority: item.priority,
      time: item.mode === 'scheduled' ? nextMinute() : '',
    })
    setTemplateChoice(name)
    setTemplateError('')
  }

  function deleteTemplate() {
    const next = templates.filter(template => template.name !== templateChoice)
    try {
      localStorage.setItem('downplus.download-templates', JSON.stringify(next))
      setTemplates(next)
      setTemplateChoice('')
      setTemplateError('')
    } catch {
      setTemplateError('无法删除模板，请重试。')
    }
  }

  function resetResource() {
    setSha256('')
    setSha512('')
    setMirrors('')
    setHTTP3(false)
    setPriorities({})
  }

  function changeLinks(text: string) {
    const next = parseLinks(text)
    if (next.urls[0] !== raw || next.urls.length !== urls.length) {
      resolution.reset()
      resetResource()
      setLogin(emptyLogin)
      setSharing(defaultSharing)
      if (next.urls.length > 1 || raw) setName('')
    }
    setPickError('')
    setLinks(next)
  }

  async function pickTorrent() {
    setImporting(true)
    setPickError('')
    try {
      const address = await resolver.PickTorrent()
      if (!address) return
      if (!parseSource(address)?.local) throw new Error('无法读取本地种子，请选择有效的 .torrent 文件。')
      changeLinks(address)
      void resolution.inspect(address)
    } catch (error) {
      setPickError(errorText(error))
    } finally {
      setImporting(false)
    }
  }

  async function pick() {
    setPicking(true)
    setPickError('')
    try {
      const path = await desktop.PickDirectory()
      if (path) setDirectory(path)
    } catch (error) {
      setPickError(errorText(error))
    } finally {
      setPicking(false)
    }
  }

  async function create(): Promise<void | false> {
    const invalid = linkError(links)
    if (invalid) throw new Error(invalid)
    if (!directory.trim()) throw new Error('请选择保存目录。')
    if (speedLimit === null) {
      setAdvanced(true)
      throw new Error(speedError)
    }
    const shared = {
      directory: directory.trim(), policy, ...startOptions(plan),
      ...(speedLimit && { speedLimit }),
    }
    const httpOptions = connections && maxConnections ? { maxConnections } : {}
    let inputs: Input[]
    if (list) {
      const items = resolvedFiles(result?.inputs, confirmed)
      inputs = items.map(input => ({ ...input, ...shared, ...httpOptions }))
    } else if (batch) {
      inputs = urls.map((url, i) => ({
        ...shared, ...(sources[i]?.kind === 'http' && httpOptions),
        url, name: '', expectedSHA256: '', expectedSHA512: '',
      }))
    } else {
      if (source?.local && !files?.length) throw new Error('请先解析种子并选择下载文件。')
      const chosen = result ? formatOptions(result, format, raw) : {}
      const resolvedName = result ? autoName : ''
      const input: Input = {
        ...shared, ...httpOptions, url: raw, ...chosen, name: name.trim() || resolvedName,
        expectedSHA256: bt ? '' : sha256.trim().toLowerCase(), expectedSHA512: bt ? '' : sha512.trim().toLowerCase(),
      }
      const hashError = validateHashes(input.expectedSHA256, input.expectedSHA512)
      if (hashError) {
        setAdvanced(true)
        throw new Error(hashError)
      }
      if (bt) {
        Object.assign(input, sharingOptions(sharing))
        if (files) Object.assign(input, torrentSelection(files, priorities))
      }
      if (singleFile) {
        if (direct?.https && http3) input.http3 = true
        if (mirrors.trim()) {
          try {
            const list = parseMirrors(mirrors, input.url)
            if (input.http3 && list.some(url => !/^https:/i.test(url))) throw new Error('启用 HTTP/3 时请使用 HTTPS 镜像。')
            if (list.length) input.mirrors = list
          } catch (error) {
            setAdvanced(true)
            throw error
          }
        }
      }
      if (source && isRemote(source)) Object.assign(input, loginOptions(source.kind, login))
      inputs = [input]
    }
    const matches = await naming.duplicates(inputs)
    if (matches.length) {
      setReview({ inputs, matches })
      return false
    }
    await enqueue(inputs)
  }

  async function enqueue(inputs: Input[]) {
    // Skipping or cancelling a duplicate must not change stored credentials.
    if (source && isRemote(source) && login.password) {
      await resolver.SetPassword(raw, login.username.trim(), login.password)
      setLogin({ ...login, password: '' })
    }
    if (inputs.length === 1) await desktop.Create(inputs[0]!)
    else await desktop.CreateBatch(inputs)
    allTasks()
    notify(inputs.length > 1 ? `已创建 ${inputs.length} 个下载任务。` : '已创建下载任务。')
  }

  if (review) return <DuplicateReview {...review} plan={plan} back={() => setReview(undefined)} enqueue={enqueue} />
  const needsReview = (list && !confirmed) || (source?.local && !files?.length)
  return <FormDialog title="新建任务" description="每行输入一个下载地址，或导入种子与 TXT 文件。解析结果确认后再提交。" Icon={Plus}
    submit={startTitle(plan, result?.inputs?.length || urls.length)} onSubmit={create}
    disabled={picking || importing || resolution.busy || needsReview} wide>
    <div className="new-task flex flex-col gap-3">
      <LinkInput links={links} onChange={changeLinks} importing={importing} onImporting={setImporting}
        onTorrent={pickTorrent} onResolve={() => { resetResource(); void resolution.inspect(raw) }}
        resolving={resolution.busy} resolved={!!result} />
      {(pickError || resolution.error) && <p role="alert" className="text-danger">{pickError || resolution.error}</p>}
      {!result && !resolution.busy && (list || source?.local) && <p className="selection-warning">
        <CircleAlert size={15} />{source?.label === 'ED2K' ? '需附带 HTTP 网页源（s=），解析时会读取源文件并校验。' : '请先解析链接，核对内容后再创建任务。'}
      </p>}
      {bt && !source?.local && !result && <p className="text-xs text-muted">默认下载全部文件。解析磁力链接后可选择文件并设置优先级。</p>}
      {result && <ResourcePreview result={result} formatIndex={formatIndex} confirmed={confirmed}
        onConfirm={resolution.setConfirmed} onFormat={index => { resetResource(); resolution.setFormatIndex(index) }} />}
      {files && <TorrentFiles files={files} priorities={priorities} onChange={setPriorities} />}
      {bt && <SharingOptions value={sharing} onChange={setSharing} />}
      {source && isRemote(source) && <RemoteLogin source={source} login={login} onChange={setLogin} />}
      {batch ? <p className="batch-note flex items-center gap-2">
        <Files size={16} className="text-brand" />批量下载自动获取各文件名，不共用文件校验值。
      </p> : !list && <label className="field">{bt ? '任务名称' : '文件名'}
        <input value={name} placeholder={autoName || '留空时自动获取'} onChange={event => setName(event.target.value)} />
      </label>}
      <div className="field">
        <label htmlFor="save-directory">保存目录</label>
        <div className="flex gap-2">
          <input id="save-directory" spellCheck={false} value={directory} placeholder="选择或输入目录" onChange={event => setDirectory(event.target.value)} />
          <Button variant="outline" onClick={pick} disabled={picking}><FolderOpen size={16} />浏览</Button>
        </div>
      </div>
      <section className="rounded-lg border border-border p-3" aria-label="下载模板">
        <div className="flex items-center gap-2">
          <label className="field min-w-0 flex-1"><span>已保存模板</span><Select value={templateChoice} onValueChange={useTemplate} options={[{value:'',label:'选择模板应用到此任务'},...templates.map(t=>({value:t.name,label:t.name}))]} /></label>
          {templateChoice && <Button type="button" variant="outline" size="sm" onClick={deleteTemplate}>删除</Button>}
        </div>
        <div className="mt-2 flex gap-2"><input aria-label="模板名称" maxLength={40} value={templateName} placeholder="模板名称（最多 40 字）" onChange={e=>setTemplateName(e.target.value)} /><Button type="button" variant="outline" size="sm" onClick={saveTemplate}>保存当前设置</Button></div>
        {templateError && <p role="alert" className="mt-1 text-xs text-danger">{templateError}</p>}
        <p className="mt-1 text-xs text-muted">仅保存目录、策略、限速、连接数、启动方式与优先级；不含下载地址、凭据或提交动作。最多 20 个。</p>
      </section>
      <StartOptions value={plan} onChange={setPlan} />
      <button type="button" aria-expanded={advanced} className="advanced flex items-center gap-1.5" onClick={() => setAdvanced(!advanced)}>
        <ChevronRight size={15} className={advanced ? 'rotate-90' : ''} />高级选项
        <span className="ml-auto text-xs font-normal text-muted">
          {!bt && `${policies[policy].name}续传 · `}{connections ? (maxConnections ? `最多 ${maxConnections} 个连接 · ` : '自动连接 · ') : ''}
          {speedLimit === null ? '请检查限速' : formatSpeedLimit(speedLimit)}
          {!batch && (sha256 || sha512) && ' · 已填写校验值'}
        </span>
      </button>
      {advanced && <>
        <div className={connections ? 'grid grid-cols-2 gap-4' : ''}>
          {connections && <div className="field">
            <label htmlFor="max-connections">最大连接数</label>
            <Select id="max-connections" value={maxConnections} aria-describedby="connection-hint"
              onValueChange={setMaxConnections} options={[
                { value: 0, label: '自动（推荐）' }, { value: 1, label: '1（单流）' },
                ...[2, 4, 8, 16, 32, 64].map(count => ({ value: count, label: `最多 ${count} 个` })),
              ]} />
            <p id="connection-hint" className="text-xs text-muted">
              {maxConnections > 8 ? `剩余至少 ${maxConnections * 4} MiB 且服务器支持分段时，才可能达到上限。`
                : maxConnections ? '按文件大小和服务器能力调整' : '自动模式按实测速率调整，最多 8 路。'}
            </p>
          </div>}
          <SpeedLimitField label="单任务限速" value={limit} onChange={setLimit} />
        </div>
        {connections && <p className="text-xs text-muted">HTTP(S) 文件大小已知时，下载前会自动预留磁盘空间。大小未知或文件系统不支持预分配时，边下载边分配。</p>}
        {!bt && <PolicySelect policy={policy} onChange={setPolicy} batch={batch || list} />}
        {singleFile && <>
          {direct?.https && <label className="choice-line"><input type="checkbox" checked={http3} onChange={event => setHTTP3(event.target.checked)} />使用 HTTP/3</label>}
          <label className="field">备用镜像（可选）
            <textarea className="mirror-list" rows={2} wrap="off" spellCheck={false} autoComplete="off" placeholder="同一文件的 HTTP(S) 地址，每行一个，最多 32 个"
              value={mirrors} onChange={event => setMirrors(event.target.value)} />
              {mirrors.trim() && <span className="text-xs text-muted">提供整文件 SHA-256 或 SHA-512 可启用镜像验证，验证通过后按速度分配分段。</span>}
          </label>
        </>}
        {!batch && !bt && !list && <>
          <label className="field hash-field">SHA-256（可选）
            <input className="hash" spellCheck={false} value={sha256} placeholder="64 位十六进制校验值" onChange={event => setSha256(event.target.value)} />
          </label>
          <label className="field hash-field">SHA-512（可选）
            <input className="hash" spellCheck={false} value={sha512} placeholder="128 位十六进制校验值" onChange={event => setSha512(event.target.value)} />
          </label>
        </>}
      </>}
    </div>
  </FormDialog>
}
