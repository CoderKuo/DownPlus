import { useEffect, useRef, useState } from 'react'
import { Call } from '@wailsio/runtime'
import * as QRCode from 'qrcode'
import { ArrowLeftRight, Check, Clipboard, Fingerprint, Laptop, MonitorUp, QrCode, Radio, RefreshCw,
  ScanLine, ShieldCheck, Square, Timer, Unlink, Wifi, X } from 'lucide-react'
import { Button, IconButton } from '@/components/ui/button'
import { Select } from '@/components/ui/select'
import { Confirm, Loading } from '@/features/centers/shared'
import { encodeInvitation, parseInvitation, validCandidate, type Candidate, type Invitation } from './invitation'
import { Exchange } from './Exchange'
import type { Device } from './exchange-model'
import './pairing.css'

type Network = { id: string; name: string; address: string }
type Grants = Device['grants']
type Status = {
  state: 'idle' | 'listening' | 'connecting' | 'pending' | 'approved' | 'paired' | 'rejected' | 'expired' | 'failed'
  id?: string; networkID?: string; address?: string; expiresAt?: number
  name?: string; fingerprint?: string; sas?: string; peer?: string
}
const bridge = {
  networks: (): Promise<Network[]> => Call.ByName('main.TaskService.LANNetworks'),
  devices: (): Promise<Device[]> => Call.ByName('main.TaskService.LANDevices'),
  status: (): Promise<Status> => Call.ByName('main.TaskService.LANStatus'),
  start: (network: string): Promise<Invitation> => Call.ByName('main.TaskService.LANStart', network),
  pair: (network: string, invitation: Invitation): Promise<void> => Call.ByName('main.TaskService.LANPair', network, invitation),
  approve: (id: string, sas: string): Promise<void> => Call.ByName('main.TaskService.LANApprove', id, sas),
  reject: (id: string): Promise<void> => Call.ByName('main.TaskService.LANReject', id),
  stop: (): Promise<void> => Call.ByName('main.TaskService.LANStop'),
  announce: (): Promise<void> => Call.ByName('main.TaskService.LANAnnounce'),
  discover: (network: string): Promise<Candidate[]> => Call.ByName('main.TaskService.LANDiscover', network),
  stopDiscovery: (): Promise<void> => Call.ByName('main.TaskService.LANStopDiscovery'),
  setGrants: (pin: string, grants: Grants): Promise<void> => Call.ByName('main.TaskService.LANSetGrants', pin, grants),
  revoke: (pin: string): Promise<void> => Call.ByName('main.TaskService.LANRevoke', pin),
  stopExchange: (): Promise<void> => Call.ByName('main.TaskService.LANExchangeStop'),
}

function Identity({ name, fingerprint }: { name: string; fingerprint: string }) {
  return <div className="lp-identity">
    <strong><Laptop size={16} aria-hidden /><bdi>{name}</bdi></strong>
    <span><Fingerprint size={14} aria-hidden />设备指纹</span><code>{fingerprint}</code>
  </div>
}

function DeviceRow({ device, busy, save, revoke }: {
  device: Device; busy: boolean; save: (grants: Grants) => void; revoke: () => void
}) {
  const [draft, setDraft] = useState(device.grants)
  const [confirm, setConfirm] = useState(false)
  const choices = [
    ['sendFiles', <>向本机发送文件</>], ['receiveFiles', <>接收本机文件</>], ['sync', <>同步文件夹</>],
    ['readLibrary', <>读取共享库</>], ['taskHandoff', <>任务接力</>], ['text', <>互传文本</>],
  ] as const
  const dirty = choices.some(([key]) => draft[key] !== device.grants[key])
  return <article className="lp-device">
    <Identity name={device.name} fingerprint={device.fingerprint} />
    <div className="lp-grants" role="group" aria-label="授予对方的权限">
      {choices.map(([key, label]) => <Button key={key} variant="ghost" size="sm" disabled={busy}
        aria-pressed={draft[key]} onClick={() => setDraft({ ...draft, [key]: !draft[key] })}>
        <span aria-hidden>{draft[key] && <Check size={12} />}</span>{label}
      </Button>)}
    </div>
    <div className="lp-actions">
      <Button size="sm" disabled={busy || !dirty} onClick={() => save(draft)}>保存授权</Button>
      {dirty && <Button size="sm" variant="ghost" disabled={busy} onClick={() => setDraft(device.grants)}>取消</Button>}
      <Button size="sm" variant="outline" disabled={busy} onClick={() => setConfirm(true)}><Unlink size={13} />撤销配对</Button>
    </div>
    {confirm && <Confirm danger title="撤销这台电脑的配对？" description="移除本机上的信任和全部授权，作废未使用的邀请。再次连接需要重新配对。"
      submit="确认撤销" busy={busy} onCancel={() => setConfirm(false)} onConfirm={() => { setConfirm(false); revoke() }}>
      <Identity name={device.name} fingerprint={device.fingerprint} />
    </Confirm>}
  </article>
}

// Use a local canvas, never a URL, title, image source or text node containing the invitation.
function InvitationQR({ code }: { code: string }) {
  const canvas = useRef<HTMLCanvasElement>(null)
  const [failed, setFailed] = useState(false)
  useEffect(() => {
    if (canvas.current) void QRCode.toCanvas(canvas.current, code, { margin: 4, width: 260 }).catch(() => setFailed(true))
  }, [code])
  return failed ? <p role="alert">无法生成二维码，请复制邀请。</p> :
    <canvas ref={canvas} aria-label="一次性邀请二维码" role="img" />
}

function Listening({ invitation, busy }: { invitation: Invitation; busy: boolean }) {
  const [show, setShow] = useState(false)
  const [copy, setCopy] = useState<'ok' | 'failed'>()
  const [notice, setNotice] = useState<'sending' | 'ok' | 'failed'>()
  const code = encodeInvitation(invitation)
  async function copyCode() {
    try { await navigator.clipboard.writeText(code); setCopy('ok') } catch { setCopy('failed') }
  }
  async function announce() {
    setNotice('sending')
    try { await bridge.announce(); setNotice('ok') } catch { setNotice('failed') }
  }
  return <div className="lp-panes">
    <div className="lp-stack">
      <Identity name={invitation.address} fingerprint={invitation.fingerprint} />
      <p>邀请仅限使用一次。只通过可信渠道交给对方，使用后请清理剪贴板历史。</p>
      <div className="lp-actions">
        <Button size="sm" disabled={busy || !code} onClick={copyCode}><Clipboard size={14} />复制邀请</Button>
        <Button size="sm" variant="outline" disabled={busy || !code} aria-pressed={show} onClick={() => setShow(!show)}>
          <QrCode size={14} />{show ? '隐藏二维码' : '显示二维码'}
        </Button>
      </div>
      {copy === 'ok' && <p role="status">邀请已复制，请在对方电脑上粘贴。</p>}
      {copy === 'failed' && <p role="alert">无法写入剪贴板，请重试或显示二维码。</p>}
      {show && <InvitationQR code={code} />}
    </div>
    <div className="lp-stack">
      <h3><Radio size={16} />可选：播报邀请</h3>
      <p>在所选网卡上公开邀请地址和指纹，不含令牌。请先让对方点击「发现附近电脑」。</p>
      <Button size="sm" variant="outline" disabled={busy || notice === 'sending'} onClick={announce}>播报一次</Button>
      {notice === 'ok' && <p role="status">已播报。对方仍需完整邀请。</p>}
      {notice === 'failed' && <p role="alert">播报失败，可直接复制邀请。</p>}
    </div>
  </div>
}

function Decision({ status, busy, decide }: { status: Status; busy: boolean; decide: (sas?: string) => void }) {
  const [sas, setSas] = useState('')
  return <div className="lp-panes">
    <div className="lp-stack">
      <Identity name={status.name ?? ''} fingerprint={status.fingerprint ?? ''} />
      <p>本机核对码</p><strong className="lp-sas">{status.sas}</strong>
    </div>
    <div className="lp-stack">
      <label htmlFor="lp-other">对方电脑上的六位核对码</label>
      <p>两台电脑都须手动批准。请当面核对，代码不同或设备陌生时选择拒绝。</p>
      <input id="lp-other" type="text" autoComplete="off" spellCheck={false} inputMode="numeric" placeholder="000000"
        value={sas} disabled={busy} onChange={e => setSas(/^\d{0,6}$/.test(e.target.value) ? e.target.value : '')} />
      <div className="lp-actions">
        <Button variant="outline" size="sm" disabled={busy || !status.id} onClick={() => decide()}>拒绝配对</Button>
        <Button size="sm" disabled={busy || !status.id || !/^\d{6}$/.test(sas)} onClick={() => decide(sas)}>
          <ShieldCheck size={14} />批准配对
        </Button>
      </div>
    </div>
  </div>
}

function Join({ network, busy, searching, onSearching, onPair }: {
  network: string; busy: boolean; searching: boolean; onSearching: (value: boolean) => void; onPair: (invitation: Invitation) => void
}) {
  const [results, setResults] = useState<Candidate[]>()
  const [selected, setSelected] = useState<Candidate>()
  const [ticket, setTicket] = useState<Invitation>()
  const [invalid, setInvalid] = useState(false)
  const [failed, setFailed] = useState(false)
  const revision = useRef(0)
  const pending = useRef(false)
  useEffect(() => () => {
    revision.current++
    if (pending.current) void bridge.stopDiscovery().catch(() => {})
  }, [])
  function select(peer?: Candidate) {
    setSelected(peer); setTicket(undefined); setInvalid(false)
  }
  async function discover(stop: boolean) {
    const seq = ++revision.current
    setFailed(false); setResults(undefined); select()
    pending.current = true
    onSearching(true)
    try {
      if (stop) await bridge.stopDiscovery()
      else {
        const peers = await bridge.discover(network)
        if (seq === revision.current) setResults((peers ?? []).filter(validCandidate))
      }
    } catch { if (seq === revision.current) setFailed(true) }
    finally {
      if (seq === revision.current) { pending.current = false; onSearching(false) }
    }
  }
  function paste(value: string) {
    const next = parseInvitation(value, selected)
    setTicket(next); setInvalid(!next)
  }
  return <div className="lp-stack">
    <h3><Clipboard size={16} />加入配对</h3>
    <input type="text" autoComplete="off" spellCheck={false} aria-label="粘贴一次性邀请" aria-invalid={invalid}
      disabled={busy || searching || !network} placeholder={ticket ? '邀请已载入，可重新粘贴' : '在此粘贴一次性邀请'}
      value="" onPaste={event => { event.preventDefault(); paste(event.clipboardData.getData('text/plain')) }}
      onChange={event => paste(event.target.value)} />
    {ticket && <Identity name={ticket.address} fingerprint={ticket.fingerprint} />}
    {invalid && <p role="alert">邀请无效或与所选电脑不符，请核对地址和指纹后重新粘贴。</p>}
    <div className="lp-actions">
      <Button size="sm" variant="outline" disabled={busy || searching || !network || !ticket}
        onClick={() => { if (ticket) { onPair(ticket); setTicket(undefined) } }}>请求配对</Button>
      {ticket && <IconButton label="清除邀请" onClick={() => setTicket(undefined)}><X size={14} /></IconButton>}
      {searching ? <Button size="sm" variant="outline" onClick={() => discover(true)}><Square size={13} />停止发现</Button> :
        <Button size="sm" variant="ghost" disabled={busy || !network || !!ticket} onClick={() => discover(false)}>
          <ScanLine size={14} />发现附近电脑
        </Button>}
    </div>
    <p>发现仅接收所选网卡上的播报，最长 5 秒。选择后仍需粘贴匹配的邀请。</p>
    {searching && <p role="status">正在等待播报…</p>}
    {failed && <p role="alert">发现失败，可重试或直接粘贴邀请。</p>}
    {results?.length === 0 && <p role="status">未收到播报，请让对方在发现期间播报。</p>}
    {results?.map(peer => <Button variant="outline" key={peer.address + peer.fingerprint} className="lp-candidate"
      disabled={busy} aria-pressed={peer === selected} onClick={() => select(peer === selected ? undefined : peer)}>
      <strong>{peer.address}</strong><code>{peer.fingerprint}</code>
    </Button>)}
  </div>
}

function active(status?: Status) {
  return !!status && ['listening', 'connecting', 'pending', 'approved'].includes(status.state)
}

export function Workspace() {
  const [exchange, setExchange] = useState(false)
  const [networks, setNetworks] = useState<Network[]>([])
  const [network, setNetwork] = useState('')
  const [devices, setDevices] = useState<Device[]>([])
  const [status, setStatus] = useState<Status>()
  const [ticket, setTicket] = useState<Invitation>()
  const [busy, setBusy] = useState(true)
  const [problem, setProblem] = useState(false)
  const [searching, setSearching] = useState(false)
  const [exchangeStop, setExchangeStop] = useState<'busy' | 'ok' | 'failed'>()
  const [now, setNow] = useState(Date.now)
  const revision = useRef(0)
  const pairing = useRef(false)
  const live = active(status)
  const disabled = busy || searching
  const seconds = Math.max(0, Math.ceil(((status?.expiresAt ?? 0) - now) / 1000))
  const time = [Math.floor(seconds / 60), seconds % 60].map(n => String(n).padStart(2, '0')).join(':')

  function update(next: Status, invite?: Invitation) {
    pairing.current = active(next)
    setStatus(next); setNow(Date.now())
    if (next.state !== 'listening') setTicket(undefined)
    else if (invite && invite.address === next.address && encodeInvitation(invite)) setTicket(invite)
    else if (next.id !== status?.id || next.address !== status?.address) setTicket(undefined)
  }

  // Serialize mutations with snapshots; a late poll must not restore an expired invitation or SAS.
  async function run(action?: () => Promise<Invitation | void>, refreshNetworks = false) {
    const seq = ++revision.current
    setBusy(true); setProblem(false)
    let result: Invitation | void = undefined
    try {
      try { result = await action?.() } catch { if (seq === revision.current) setProblem(true) }
      const next = await bridge.status()
      if (seq !== revision.current) return
      update(next, result || undefined)
      if (refreshNetworks) {
        try {
          const list = await bridge.networks() ?? []
          if (seq !== revision.current) return
          setNetworks(list)
          setNetwork(id => list.some(item => item.id === id) ? id : '')
        } catch { setNetworks([]); setNetwork(''); setProblem(true) }
      }
      try {
        const peers = await bridge.devices()
        if (seq === revision.current) setDevices(peers ?? [])
      } catch {
        // A list error must not hide the stop control for an active pairing.
        if (seq === revision.current) { setProblem(true); setDevices([]) }
      }
    } catch {
      if (seq !== revision.current) return
      setProblem(true); setStatus(undefined); setTicket(undefined); setDevices([])
    } finally { if (seq === revision.current) setBusy(false) }
  }
  useEffect(() => {
    const seq = revision.current
    queueMicrotask(() => { if (seq === revision.current) void run(undefined, true) })
    return () => {
      revision.current++
      if (pairing.current) void bridge.stop().catch(() => {})
    }
  }, [])
  useEffect(() => {
    if (!live || busy) return
    const seq = revision.current
    let polling = false
    const timer = window.setInterval(async () => {
      setNow(Date.now())
      if (polling || seq !== revision.current) return
      polling = true
      try {
        const next = await bridge.status()
        if (seq !== revision.current) return
        update(next)
        if (!active(next)) void run()
      } catch {
        if (seq === revision.current) { setProblem(true); setStatus(undefined); setTicket(undefined) }
      } finally { polling = false }
    }, 700)
    return () => clearInterval(timer)
  }, [live, busy])

  async function stopExchange() {
    setExchangeStop('busy')
    try { await bridge.stopExchange(); setExchangeStop('ok') } catch { setExchangeStop('failed') }
  }

  return <div className="lp-workspace">
    <header className="lp-bar">
      <h2><MonitorUp size={18} />电脑互传</h2>
      <div role="group" aria-label="电脑互传分区">
        <Button size="sm" variant="ghost" aria-pressed={!exchange} onClick={() => setExchange(false)}>配对与设备</Button>
        <Button size="sm" variant="ghost" aria-pressed={exchange} disabled={disabled || live || !devices.length || !status}
          onClick={() => { setExchangeStop(undefined); setExchange(true) }}><ArrowLeftRight size={14} />收发工作区</Button>
      </div>
    </header>
    {exchange ? <Exchange network={network} networks={networks} devices={devices} onNetwork={setNetwork} /> :
      <div className="lp-page">
        <div className="lp-actions lp-spread">
          <p>仅限同一可信局域网。离开此工具会结束配对，收发需单独停止。</p>
          <Button size="sm" variant="outline" disabled={exchangeStop === 'busy'} onClick={stopExchange}>
            <Square size={12} />停止收发
          </Button>
        </div>
        {exchangeStop === 'ok' && <p role="status">收发已停止。</p>}
        {exchangeStop === 'failed' && <p role="alert">无法确认收发已停止，请重试。</p>}
        {problem && <div className="lp-actions">
          <p role="alert">无法确认操作结果，请检查网卡并刷新，或停止配对。</p>
          <Button size="sm" variant="outline" disabled={disabled} onClick={() => run(undefined, true)}>重试</Button>
        </div>}
        {busy && !status && <Loading />}
        {(live || (!status && problem)) && <div className="lp-actions lp-spread">
          <h3 role="status">{!status ? '配对状态未知' : !seconds ? '邀请已过期' : status.state === 'listening' ? '等待对方加入' :
            status.state === 'connecting' ? '正在连接对方电脑…' : status.state === 'approved' ? '已批准，等待对方确认…' : '核对两台电脑'}</h3>
          <div className="lp-actions">
            {live && <time role="timer"><Timer size={15} />{time}</time>}
            <Button size="sm" variant="danger" disabled={busy} onClick={() => run(bridge.stop)}><Square size={12} />停止配对</Button>
          </div>
        </div>}
        {live && status && seconds > 0 && <div className="lp-session">
          {status.state === 'listening' && (ticket ? <Listening key={status.id} invitation={ticket} busy={busy} /> :
            <p role="alert">邀请不可恢复。请停止配对后重新创建。</p>)}
          {status.state === 'connecting' && <code>{status.address}</code>}
          {status.state === 'pending' && <Decision key={status.id} status={status} busy={busy}
            decide={sas => run(() => sas ? bridge.approve(status.id!, sas) : bridge.reject(status.id!))} />}
          {status.state === 'approved' && <Identity name={status.name ?? ''} fingerprint={status.fingerprint ?? ''} />}
        </div>}
        {!live && status && <>
          {status.state === 'paired' && !!devices.length && <p role="status">配对成功。请逐项授权后进入收发工作区。</p>}
          {status.state === 'expired' && <p role="alert">邀请已过期，请重新创建或粘贴新邀请。</p>}
          {status.state === 'rejected' && <p role="alert">配对被拒绝或核对码不符，本次邀请已失效。</p>}
          {status.state === 'failed' && <p role="alert">配对失败。请确认双方在同一网段且未重复配对，再使用新邀请重试。</p>}
          <div className="lp-network">
            <label htmlFor="lp-nic"><Wifi size={15} />私网网卡</label>
            <Select id="lp-nic" value={network} disabled={disabled || !networks.length} onValueChange={setNetwork}
              placeholder="选择与对方同网段的网卡" options={networks.map(n => ({ value: n.id, label: `${n.name} · ${n.address}` }))} />
            <IconButton label="刷新网卡" disabled={disabled} onClick={() => run(undefined, true)}><RefreshCw size={15} /></IconButton>
          </div>
          {!networks.length && !busy && <p>未找到可用的私网 IPv4，请连接局域网后刷新。</p>}
          <div className="lp-panes">
            <div className="lp-stack">
              <svg aria-hidden className="lp-pair-art" viewBox="0 0 118 38" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round" fill="none">
                <rect x="4" y="7" width="34" height="22" rx="3" fill="var(--selected-row)" />
                <path d="M1 29h40l-3 3H4zM10 13h8m-8 5h13" />
                <path d="M43 18h32" strokeDasharray="1 4" />
                <circle cx="59" cy="18" r="9" fill="var(--background)" />
                <path d="M55 16h8l-2-2m2 6h-8l2 2" />
                <rect x="80" y="4" width="36" height="24" rx="3" fill="var(--selected-row)" />
                <path d="M80 23h36m-18 5v5m-6 0h12" />
              </svg>
              <h3>邀请另一台电脑</h3>
              <p>仅在所选网卡监听两分钟，不自动播报。对方加入后，在两台电脑上核对并批准。</p>
              <Button size="sm" disabled={disabled || !network} onClick={() => {
                pairing.current = true; void run(() => bridge.start(network))
              }}>创建一次性邀请</Button>
            </div>
            <Join key={network} network={network} busy={busy} searching={searching} onSearching={setSearching}
              onPair={inv => { pairing.current = true; void run(() => bridge.pair(network, inv)) }} />
          </div>
        </>}
        <div className="lp-actions">
          <h3><ShieldCheck size={16} />已配对电脑</h3>
          <IconButton label="刷新设备" size="xs" disabled={disabled || live} onClick={() => run()}><RefreshCw size={14} /></IconButton>
        </div>
        <p>初次配对不授予任何权限。仅勾选允许对方执行的操作并保存，双方独立授权。</p>
        {!devices.length && !busy && status && <p>暂无已配对电脑。</p>}
        {devices.map(device => <DeviceRow key={device.fingerprint + JSON.stringify(device.grants)} device={device} busy={disabled}
          save={grants => run(() => bridge.setGrants(device.fingerprint, grants))}
          revoke={() => run(() => bridge.revoke(device.fingerprint))} />)}
      </div>}
  </div>
}
