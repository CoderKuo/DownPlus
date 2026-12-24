import { useEffect, useMemo, useState } from 'react'
import { Call } from '@wailsio/runtime'
import { ArrowDownToLine, ArrowUpFromLine, CircleCheck, FolderOpen, FilePlus2, LoaderCircle,
  LockOpen, QrCode, RefreshCw, Smartphone, Square, Wifi, X } from 'lucide-react'
import { Button, IconButton } from '@/components/ui/button'
import { Select } from '@/components/ui/select'
import { formatBytes } from '@/lib/utils'
import { pairingQR } from './qr'
import './handoff.css'

type Choice = { id: string; label: string; size: number }
type Network = { id: string; name: string; address: string }
type Session = {
  active: boolean; expiresAt: number; address: string; pairURL?: string; peer?: string
  file?: string; size: number; directory?: string; sending: boolean; receiving: boolean
  sent: boolean; received?: string
}
type Problem = 'network' | 'file' | 'folder' | 'start' | 'status' | 'stop'

const bridge = {
  networks: (): Promise<Network[]> => Call.ByName('main.TaskService.HandoffNetworks'),
  status: (): Promise<Session> => Call.ByName('main.TaskService.HandoffStatus'),
  pick: (folder: boolean): Promise<Choice | null> => Call.ByName('main.TaskService.HandoffPick', folder),
  start: (network: string, file: string, folder: string): Promise<Session> =>
    Call.ByName('main.TaskService.HandoffStart', network, file, folder),
  stop: (): Promise<void> => Call.ByName('main.TaskService.HandoffStop'),
}

function PairingCode({ url }: { url: string }) {
  const path = useMemo(() => pairingQR(url).map((row, y) =>
    row.map((dark, x) => dark ? `M${x} ${y}h1v1h-1z` : '').join('')).join(''), [url])
  return <svg role="img" aria-label="手机配对二维码" width="205" height="205" viewBox="0 0 41 41" shapeRendering="crispEdges">
    <rect width="41" height="41" fill="white" /><path d={path} fill="black" />
  </svg>
}

function Diagram() {
  return <svg width="164" height="94" viewBox="0 0 164 94" fill="none" aria-hidden="true">
    <g stroke="currentColor" strokeWidth="1.8" strokeLinejoin="round" strokeLinecap="round">
      <rect x="11" y="21" width="82" height="54" rx="5" fill="var(--background)" />
      <path d="M4 75h96l-6 6H10Z" fill="var(--illustration)" />
      <rect x="119" y="9" width="38" height="72" rx="7" fill="var(--background)" />
      <path d="M135 15h6m-7 59h8" />
      <path d="M61 39h48l-5-5m5 5-5 5M109 56H61l5-5m-5 5 5 5" stroke="var(--brand)" strokeWidth="2.3" />
      <path d="M28 36h9l6 6v17H28Zm9 0v7h6m-11 5h7m-7 5h5" />
      <path d="M129 51l5-6 4 4 4-5 5 7zm1-12h1" />
    </g>
  </svg>
}

function ErrorMessage({ problem }: { problem: Problem }) {
  // Never surface bridge diagnostics, local paths or pairing URLs as errors.
  return <p className="handoff-problem" role="alert">
    {problem === 'network' && '无法读取网卡，请检查网络后刷新。'}
    {problem === 'file' && '文件不可用，请选择不超过 256 MiB 的普通文件，不支持隐藏文件、临时文件或链接。'}
    {problem === 'folder' && '请选择本机已有的接收目录，不支持链接。'}
    {problem === 'start' && '无法开启快传，请确认网卡可用，文件或目录未变更。'}
    {problem === 'status' && '无法确认快传状态，请重试或停止快传。'}
    {problem === 'stop' && '未能确认已停止，请重试。'}
  </p>
}

function countdown(seconds: number) {
  return [Math.floor(seconds / 60), seconds % 60].map(value => String(value).padStart(2, '0')).join(':')
}

export function Handoff() {
  const [network, setNetwork] = useState('')
  const [networks, setNetworks] = useState<Network[]>([])
  const [file, setFile] = useState<Choice>()
  const [folder, setFolder] = useState<Choice>()
  const [session, setSession] = useState<Session>()
  const [problem, setProblem] = useState<Problem>()
  const [pending, setPending] = useState(true)
  const [now, setNow] = useState(Date.now)
  const [ended, setEnded] = useState<'stopped' | 'expired'>()
  const active = session?.active === true
  const remaining = session ? Math.max(0, Math.ceil((session.expiresAt - now) / 1000)) : 0

  function reset() {
    setNetwork('')
    setFile(undefined)
    setFolder(undefined)
  }

  async function refresh() {
    setPending(true)
    setProblem(undefined)
    try {
      const status = await bridge.status()
      setSession(status)
      if (status.active) {
        setNow(Date.now())
        reset()
      } else {
        setNetwork('')
        setNetworks([])
        try { setNetworks(await bridge.networks()) } catch { setProblem('network') }
      }
    } catch {
      setSession(undefined)
      setProblem('status')
    } finally { setPending(false) }
  }

  useEffect(() => {
    let disposed = false
    queueMicrotask(() => { if (!disposed) void refresh() })
    return () => { disposed = true }
  }, [])

  useEffect(() => {
    if (!active || pending) return
    let disposed = false, loading = false
    const timer = window.setInterval(async () => {
      setNow(Date.now())
      if (loading) return
      loading = true
      try {
        const next = await bridge.status()
        if (disposed) return
        setSession(next)
        setProblem(current => current === 'status' ? undefined : current)
        if (!next.active) {
          setEnded('expired')
          void refresh()
        }
      } catch { if (!disposed) setProblem('status') }
      finally { loading = false }
    }, 1000)
    return () => { disposed = true; clearInterval(timer) }
  }, [active, pending])

  async function pick(directory: boolean) {
    setPending(true)
    setProblem(undefined)
    try {
      const choice = await bridge.pick(directory)
      if (choice) {
        if (directory) setFolder(choice)
        else setFile(choice)
        setEnded(undefined)
      }
    } catch { setProblem(directory ? 'folder' : 'file') }
    finally { setPending(false) }
  }

  async function start() {
    if (!network || (!file && !folder) || !session || active || pending) return
    setPending(true)
    setProblem(undefined)
    setEnded(undefined)
    try {
      setSession(await bridge.start(network, file?.id ?? '', folder?.id ?? ''))
      setNow(Date.now())
      reset()
    } catch {
      // The response may have been lost after binding. Recheck before allowing
      // another start and keep Stop available if the bridge stays unavailable.
      try {
        const status = await bridge.status()
        setSession(status)
        if (status.active) reset()
        else setProblem('start')
      } catch { setSession(undefined); setProblem('status') }
    } finally { setPending(false) }
  }

  async function stop() {
    setPending(true)
    try {
      await bridge.stop()
      reset()
      setEnded('stopped')
      setSession(undefined)
      await refresh()
    } catch { setProblem('stop'); setPending(false) }
  }

  const stopButton = <Button size="sm" variant="danger" disabled={pending} onClick={stop}><Square size={13} />停止快传</Button>
  return <div className="handoff">
    <header>
      <h2><Smartphone size={17} />手机快传</h2>
      {active ? stopButton : <span role="status">
        {pending && <LoaderCircle size={15} className="animate-spin" />}
        {session && (ended === 'stopped' ? '快传已停止' : ended === 'expired' ? '会话已结束' : '未开启快传')}
      </span>}
    </header>
    <p className="handoff-notice"><LockOpen size={15} />仅限同一可信局域网。HTTP 明文传输，未加密，请勿传输敏感文件。</p>
    {problem && <ErrorMessage problem={problem} />}
    {!session && !pending && <div className="flex gap-2">
      <Button size="sm" variant="outline" onClick={refresh}>重试</Button>{stopButton}
    </div>}
    {session && <div className="handoff-layout" data-active={active}>
      <div className="handoff-controls">
        {!active ? <>
          <label htmlFor="handoff-network"><Wifi size={15} />私网网卡</label>
          <div className="flex items-center gap-1">
            <Select id="handoff-network" disabled={pending || networks.length === 0} value={network}
              onValueChange={id => { setNetwork(id); setProblem(undefined) }} options={[
                { value: '', label: '选择与手机同网段的网卡' },
                ...networks.map(n => ({ value: n.id, label: `${n.name} · ${n.address}` })),
              ]} />
            <IconButton label="刷新网卡" disabled={pending} onClick={refresh}><RefreshCw size={15} /></IconButton>
          </div>
          {!networks.length && !pending && !problem && <p>未找到可用的私网 IPv4，请连接局域网后刷新。</p>}
        </> : <div className="handoff-address"><Wifi size={15} />{session.address}</div>}
        <div className="handoff-line">
          <ArrowUpFromLine size={17} />
          <div>
            <h3>电脑发给手机</h3>
            {active ? <>
              <p>{session.file || '未共享文件'}</p>
              {session.file && <small>{formatBytes(session.size)} · {session.sending ? '正在发送文件' : session.sent ? '已发送文件' : '等待手机下载'}</small>}
            </> : <p>{file ? `${file.label} · ${formatBytes(file.size)}` : '只共享所选文件'}</p>}
          </div>
          {!active && <div className="flex items-center">
            <Button size="sm" variant="outline" disabled={pending} onClick={() => pick(false)}><FilePlus2 size={14} />{file ? '换个文件' : '选择共享文件'}</Button>
            {file && <IconButton label="取消共享文件" disabled={pending} onClick={() => setFile(undefined)}><X size={15} /></IconButton>}
          </div>}
        </div>
        <div className="handoff-line">
          <ArrowDownToLine size={17} />
          <div>
            <h3>手机发给电脑</h3>
            <p>{active ? session.directory || '不接收文件' : folder?.label || '不覆盖同名文件'}</p>
            {active && session.directory && <small>{session.received ? `已保存：${session.received}` : session.receiving ? '正在接收文件' : '等待手机发送'}</small>}
          </div>
          {!active && <div className="flex items-center">
            <Button size="sm" variant="outline" disabled={pending} onClick={() => pick(true)}><FolderOpen size={14} />{folder ? '换个目录' : '选择接收目录'}</Button>
            {folder && <IconButton label="取消接收文件" disabled={pending} onClick={() => setFolder(undefined)}><X size={15} /></IconButton>}
          </div>}
        </div>
        <p className="handoff-hint">每次限一台手机，每个方向 1 个文件，单文件最大 256 MiB。</p>
        {!active && <Button onClick={start} disabled={pending || !network || (!file && !folder)}>
          <QrCode size={16} />开启快传（10 分钟）
        </Button>}
        {active && <p>离开页面后快传仍会运行，倒计时结束自动停止。</p>}
      </div>
      <div className="handoff-plate">
        {!active ? <>
          <Diagram />
          <h3>手机扫码，无需安装</h3>
          <p>选择发送或接收，也可以同时选择。开启后在这里扫码。</p>
        </> : <>
          {session.peer ? <>
            <CircleCheck className="handoff-check" size={40} />
            <h3 role="status">手机已连接</h3>
            <code>{session.peer}</code>
            <p>二维码已失效。如非你的手机，请立即停止快传。</p>
          </> : session.pairURL && remaining > 0 && !problem ? <>
            <PairingCode url={session.pairURL} />
            <h3>请用手机相机扫码</h3>
            <p>仅首次扫码有效，请勿分享二维码。</p>
          </> : <p>正在确认会话状态…</p>}
          <div className="handoff-time">剩余时间：<time>{countdown(remaining)}</time></div>
        </>}
      </div>
    </div>}
  </div>
}
