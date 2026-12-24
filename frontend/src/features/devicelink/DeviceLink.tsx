import { useEffect, useMemo, useRef, useState } from 'react'
import { Call } from '@wailsio/runtime'
import { Check, Clipboard, FilePlus2, List, LockOpen, MonitorSmartphone, Pause, QrCode, RefreshCw,
  Send, ShieldCheck, SlidersHorizontal, Square, Wifi } from 'lucide-react'
import { Button, IconButton } from '@/components/ui/button'
import { Select } from '@/components/ui/select'
import { pairingQR } from '@/features/handoff/qr'
import { useTaskStore } from '@/stores/tasks'
import './devicelink.css'

type Network = { id: string; name: string; address: string }
type Review = {
  id: string; kind: 'pause' | 'resume' | 'clipboard' | 'handoff' | 'concurrency' | 'speedLimit'
  taskId?: string; taskNumber?: number; text?: string; url?: string; value: number; expiresAt?: number
}
const none = { tasks: false, control: false, clipboard: false, handoff: false, config: false }
type Grants = typeof none
type Status = {
  active: boolean; address: string; pairURL?: string; peer?: string; expiresAt: number
  code?: string; approved: boolean; permissions: Grants; pending?: Review; hasText: boolean
}
const bridge = {
  networks: (): Promise<Network[]> => Call.ByName('main.TaskService.DeviceLinkNetworks'),
  start: (id: string): Promise<Status> => Call.ByName('main.TaskService.DeviceLinkStart', id),
  status: (): Promise<Status> => Call.ByName('main.TaskService.DeviceLinkStatus'),
  approve: (code: string, grants: Grants) => Call.ByName('main.TaskService.DeviceLinkApprove', code, grants),
  decide: (id: string, yes: boolean) => Call.ByName('main.TaskService.DeviceLinkDecide', id, yes),
  send: (text: string) => Call.ByName('main.TaskService.DeviceLinkSend', text),
  stop: () => Call.ByName('main.TaskService.DeviceLinkStop'),
}

function PairingCode({ url }: { url: string }) {
  const path = useMemo(() => pairingQR(url).map((row, y) =>
    row.map((dark, x) => dark ? `M${x} ${y}h1v1h-1z` : '').join('')).join(''), [url])
  return <svg role="img" aria-label="手机配对二维码" width="205" height="205" viewBox="0 0 41 41" shapeRendering="crispEdges">
    <rect width="41" height="41" fill="white" /><path d={path} fill="black" />
  </svg>
}

function Permissions({ grants, change, busy }: { grants: Grants; change?: (value: Grants) => void; busy?: boolean }) {
  const choices = [
    { key: 'tasks', icon: List, label: <>查看任务进度（不含文件名和链接）</> },
    { key: 'control', icon: Pause, label: <>请求暂停或恢复下载</> },
    { key: 'handoff', icon: FilePlus2, label: <>请求新建下载任务（保持暂停）</> },
    { key: 'clipboard', icon: Clipboard, label: <>双向文本剪贴板</> },
    { key: 'config', icon: SlidersHorizontal, label: <>配置同步（仅并发与全局限速）</> },
  ] as const
  return <div className="dl-grants">
    {choices.map(({ key, icon: Icon, label }) => change ?
      <button type="button" key={key} aria-pressed={grants[key]} disabled={busy || (key === 'control' && !grants.tasks)}
        onClick={() => {
          const next = { ...grants, [key]: !grants[key] }
          if (!next.tasks) next.control = false
          change(next)
        }}>
        <Icon size={15} />{label}<span>{grants[key] && <Check size={13} />}</span>
      </button> : grants[key] && <p key={key}><Icon size={15} />{label}</p>)}
    {change && <p>先允许查看任务，才能授权暂停或恢复。新建任务可单独授权。</p>}
  </div>
}

function ReviewRequest({ request: r, now, disabled, decide }: {
  request: Review; now: number; disabled: boolean; decide: (yes: boolean) => void
}) {
  const task = useTaskStore(state => r.taskId ? state.tasks[r.taskId] : undefined)
  const stale = (r.kind === 'pause' || r.kind === 'resume') && (!task || task.trashed || (r.kind === 'pause'
    ? !['queued', 'connecting', 'downloading'].includes(task.status) : task.status !== 'paused'))
  const remaining = r.expiresAt && Math.max(0, Math.ceil((r.expiresAt - now) / 1000))
  return <section className="dl-review" role="region" aria-label="等待本机确认">
    <h3>等待本机确认{remaining !== undefined && <time>{remaining} 秒后过期</time>}</h3>
    {r.kind === 'pause' && <p>暂停下载</p>}
    {r.kind === 'resume' && <p>继续下载</p>}
    {r.taskNumber && <p>手机任务 #{String(r.taskNumber).padStart(2, '0')}</p>}
    {r.taskId && <pre>{task?.name || '任务已移除'}</pre>}
    {stale && <p role="alert">任务状态已变化，请拒绝并在手机上刷新。</p>}
    {r.kind === 'clipboard' && <><p>确认后将覆盖本机剪贴板。</p><pre dir="auto">{r.text}</pre></>}
    {r.kind === 'handoff' && <><p>确认来源后，新建任务将保存至默认目录并保持暂停，仅允许同源重定向。</p><pre>{r.url}</pre></>}
    {r.kind === 'concurrency' && <><p>最大并发任务数</p><pre>{r.value}</pre></>}
    {r.kind === 'speedLimit' && <><p>全局限速</p><pre>{r.value === 0 ? '不限速' : `${r.value} B/s`}</pre></>}
    <div className="dl-actions">
      <Button size="sm" variant="outline" disabled={disabled || remaining === 0} onClick={() => decide(false)}>拒绝</Button>
      <Button size="sm" disabled={disabled || stale || remaining === 0} onClick={() => decide(true)}>
        {r.kind === 'clipboard' ? '确认复制到本机' : r.kind === 'handoff' ? '确认新建（保持暂停）' : '确认并执行'}
      </Button>
    </div>
  </section>
}

export function DeviceLink() {
  const [nets, setNets] = useState<Network[]>([])
  const [network, setNetwork] = useState('')
  const [status, setStatus] = useState<Status>()
  const [grants, setGrants] = useState(none)
  const [text, setText] = useState('')
  const [busy, setBusy] = useState(true)
  const [problem, setProblem] = useState(false)
  const [now, setNow] = useState(Date.now)
  const revision = useRef(0)
  const active = status?.active
  const seconds = status ? Math.max(0, Math.ceil((status.expiresAt - now) / 1000)) : 0
  const time = [Math.floor(seconds / 60), seconds % 60].map(n => String(n).padStart(2, '0')).join(':')

  function update(next: Status) {
    setStatus(next)
    setNow(Date.now())
    if (!next.active) { setText(''); setGrants(none); setNetwork('') }
  }

  // Never let an earlier poll resurrect a QR or a request after revocation.
  async function run(action?: () => Promise<unknown>) {
    const seq = ++revision.current
    setBusy(true)
    setProblem(false)
    try {
      await action?.()
      const next = await bridge.status()
      if (revision.current !== seq) return
      update(next)
      if (!next.active) setNets(await bridge.networks())
    } catch {
      setProblem(true)
      // Start/stop may have succeeded even if the bridge lost the response.
      try { update(await bridge.status()) } catch { setStatus(undefined); setText(''); setGrants(none) }
    } finally { if (revision.current === seq) setBusy(false) }
  }

  useEffect(() => {
    let disposed = false
    queueMicrotask(() => { if (!disposed) void run() })
    return () => { disposed = true; revision.current++ }
  }, [])
  useEffect(() => {
    if (!active || busy) return
    const seq = revision.current
    let polling = false
    const timer = window.setInterval(async () => {
      if (polling) return
      polling = true
      try {
        const next = await bridge.status()
        if (seq !== revision.current) return
        update(next)
        if (!next.active) void run()
      } catch { if (seq === revision.current) setProblem(true) }
      finally { polling = false }
    }, 1000)
    return () => clearInterval(timer)
  }, [active, busy])

  return <div className="device-link">
    <header>
      <h2><MonitorSmartphone size={18} />手机互联</h2>
      {active || (!status && problem) ? <Button size="sm" variant="danger" disabled={busy} onClick={() => run(bridge.stop)}>
        <Square size={13} />关闭手机互联
      </Button> : <p role="status">{busy ? '正在加载…' : '手机互联未开启'}</p>}
    </header>
    <p className="dl-warning"><LockOpen size={15} />仅限同一可信局域网。HTTP 未加密，请勿发送敏感信息。</p>
    {problem && <div className="dl-actions"><p role="alert">无法确认操作结果，请重试或关闭手机互联。</p>
      <Button size="sm" variant="outline" disabled={busy} onClick={() => run()}>重试</Button></div>}
    {status && <div className="dl-grid">
      <div className="dl-main">
        {!status.active ? <>
          <label htmlFor="dl-nic"><Wifi size={15} />私网网卡</label>
          <div className="dl-actions">
            <Select id="dl-nic" disabled={busy || !nets.length} value={network} onValueChange={setNetwork} options={[
              { value: '', label: '选择与手机同网段的网卡' },
              ...nets.map(n => ({ value: n.id, label: `${n.name} · ${n.address}` })),
            ]} />
            <IconButton label="刷新网卡" disabled={busy} onClick={() => run()}><RefreshCw size={15} /></IconButton>
          </div>
          {!nets.length && !busy && <p>未找到可用的私网 IPv4，请连接局域网后刷新。</p>}
          <p>仅连接一台手机，不扫描设备，不读取剪贴板。扫码后逐项授权。</p>
          <Button disabled={busy || !network} onClick={() => run(() => bridge.start(network))}>
            <QrCode size={16} />开启手机互联（5 分钟）
          </Button>
        </> : <>
          <p><Wifi size={15} /><code>{status.address}</code></p>
          {status.pending && <ReviewRequest key={status.pending.id} request={status.pending} now={now} disabled={busy || problem}
            decide={yes => run(() => bridge.decide(status.pending!.id, yes))} />}
          {status.code && <>
            <h3>核对手机上的代码，再选择本次权限</h3>
            <Permissions grants={grants} change={setGrants} busy={busy || problem} />
            <Button disabled={busy || problem || !Object.values(grants).some(Boolean)} onClick={() => run(() => bridge.approve(status.code!, grants))}>
              <ShieldCheck size={15} />代码一致，确认配对
            </Button>
          </>}
          {status.pairURL && <><h3>请用手机相机扫码</h3><p>仅首次扫码有效，请勿分享二维码。</p></>}
          {status.approved && <>
            <h3>已授予的权限</h3><Permissions grants={status.permissions} />
            {status.permissions.clipboard && <>
              <label htmlFor="dl-text">发送到手机</label>
              <textarea id="dl-text" autoComplete="off" spellCheck={false} disabled={busy || status.hasText} value={text}
                maxLength={2048} placeholder="手动粘贴或输入文本，最多 2 KiB" onChange={e => setText(e.target.value)} />
              <Button size="sm" disabled={busy || problem || status.hasText || !text.trim() || new TextEncoder().encode(text).length > 2048}
                onClick={() => run(async () => { await bridge.send(text); setText('') })}>
                <Send size={14} />{status.hasText ? '等待手机接收' : '发送文本'}
              </Button>
            </>}
          </>}
          <p>离开页面后连接仍有效。手机操作需在此逐条确认，倒计时结束自动关闭。</p>
        </>}
      </div>
      <aside className="dl-plate">
        {!status.active ? <>
          <div className="dl-rings"><MonitorSmartphone size={40} strokeWidth={1.5} /></div>
          <h3>扫码配对，按需授权</h3><p>查看进度、暂停下载或新建任务。也可互传文本和同步配置。</p>
        </> : <>
          {status.pairURL && seconds > 0 && !problem && <PairingCode url={status.pairURL} />}
          {status.code && <><p>配对核对码</p><strong>{status.code}</strong></>}
          {status.approved && <><ShieldCheck size={36} /><h3 role="status">手机已配对</h3></>}
          {status.peer && <code>{status.peer}</code>}
          <p>剩余时间：<time>{time}</time></p>
        </>}
      </aside>
    </div>}
  </div>
}
