import { useState } from 'react'
import { File, FileBox, FilePlus2, FolderOpen, LoaderCircle, Save, ShieldAlert } from 'lucide-react'
import { Button } from '@/components/ui/button'
import { Failure, Switch } from '@/features/centers/shared'
import { active, bridge, type MakerStatus, type Source } from './bridge'

function trackerIssue(text: string) {
  const encoder = new TextEncoder()
  if (encoder.encode(text).length > 16 * 1024) return { reason: 'total' }
  let count = 0
  for (const [index, raw] of text.split('\n').entries()) {
    const value = raw.trim()
    if (!value) continue
    if (++count > 32) return { reason: 'count' }
    const line = index + 1
    if (encoder.encode(value).length > 4096) return { reason: 'length', line }
    // URL normalizes empty credentials, trailing fragments and extra slashes.
    if (!/^(?:https?|udp):\/\/[^/?#@]+(?:[/?]|$)/i.test(value) || /[\s\\#\x00-\x1f\x7f]/.test(value)) {
      return { reason: 'url', line }
    }
    try {
      const url = new URL(value)
      if (!url.hostname || url.port === '0' || url.protocol === 'udp:' && !url.port) return { reason: 'url', line }
    } catch { return { reason: 'url', line } }
  }
}

export function MakerForm({ started }: { started: (job: MakerStatus) => void }) {
  const [source, setSource] = useState<Source>()
  const [trackers, setTrackers] = useState('')
  const [seed, setSeed] = useState(false)
  const [pending, setPending] = useState<'pick' | 'start'>()
  const [problem, setProblem] = useState<'pick' | 'start' | 'unknown'>()
  const issue = trackerIssue(trackers)
  const busy = !!pending || problem === 'unknown'
  const Icon = !source ? FileBox : source.directory ? FolderOpen : File

  async function pick(folder: boolean) {
    setPending('pick')
    setProblem(undefined)
    try {
      const next = await bridge.pick(folder)
      if (next) setSource(next)
    } catch { setProblem('pick') }
    finally { setPending(undefined) }
  }

  // Starting consumes the choice. A lost reply must not lead to another start
  // or mistake a previous session's output for the newly requested torrent.
  async function checkStart() {
    setPending('start')
    setProblem(undefined)
    try {
      const job = await bridge.status()
      if (active(job) || job.id === source?.id) started(job)
      else setProblem('start')
    } catch { setProblem('unknown') }
    finally { setPending(undefined) }
  }

  async function start() {
    if (busy || !source || issue) return
    setPending('start')
    setProblem(undefined)
    try {
      const job = await bridge.start(source.id, trackers, seed)
      if (job) started(job)
    } catch { await checkStart() }
    finally { setPending(undefined) }
  }

  return <>
    <header className="maker-source">
      <Icon size={32} aria-hidden />
      <div>
        <h2 title={source?.name}>{source?.name || '未选择源文件或文件夹'}</h2>
        <p>根据总大小自动分片</p>
      </div>
      <Button size="sm" variant="outline" disabled={busy} onClick={() => pick(false)}><FilePlus2 size={15} />选择文件</Button>
      <Button size="sm" variant="outline" disabled={busy} onClick={() => pick(true)}><FolderOpen size={15} />选择文件夹</Button>
    </header>
    <p className="maker-caution"><ShieldAlert size={15} />文件夹包含所有常规文件（含隐藏文件），不支持链接。请排除私人文件。</p>
    <div className="field maker-trackers">
      <div className="flex items-center justify-between gap-2">
        <label htmlFor="maker-trackers">Tracker 地址</label>
        <span id="maker-format">每行一个，最多 32 个。留空使用 DHT。</span>
      </div>
      <textarea id="maker-trackers" disabled={busy} value={trackers} onChange={e => setTrackers(e.target.value)}
        aria-invalid={!!issue} aria-describedby="maker-format maker-note" autoComplete="off" spellCheck={false}
        placeholder="https://tracker.example.org/announce" />
      {issue ? <p id="maker-note" role="alert">
        {issue.reason === 'total' && 'Tracker 地址总长度不能超过 16 KiB。'}
        {issue.reason === 'count' && '最多填写 32 个 Tracker 地址。'}
        {issue.reason === 'length' && `第 ${issue.line} 行超过 4096 字节。`}
        {issue.reason === 'url' && `第 ${issue.line} 行：请使用 HTTP、HTTPS 或带端口的 UDP 地址，不含用户凭据或 # 片段。`}
      </p> : <p id="maker-note">分享种子或磁力链接会公开 Tracker 地址，请勿填写私人密钥。</p>}
    </div>
    <div className="maker-seed">
      <Switch label="制成后立即做种" checked={seed} disabled={busy} onChange={setSeed} />
      <div><h3>制成后立即做种</h3><p>遵循全局上传限速和目标分享率。退出应用时停止做种。</p></div>
    </div>
    {problem === 'pick' && <Failure message="无法读取所选内容，请选择本机文件或文件夹，不支持链接。" />}
    {problem === 'start' && <Failure message="无法开始制作，请检查源文件、Tracker 和保存位置后重试。" />}
    {problem === 'unknown' && <Failure message="无法确认制作状态，请重试。" retry={checkStart} />}
    <footer>
      <p>另存为 .torrent 文件，不覆盖已有文件。</p>
      <Button disabled={busy || !source || !!issue} onClick={start}>
        {pending === 'start' ? <LoaderCircle size={16} className="animate-spin" /> : <Save size={16} />}开始制作
      </Button>
    </footer>
  </>
}
