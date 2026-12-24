import { useEffect, useRef, useState } from 'react'
import { Call } from '@wailsio/runtime'
import { ArrowLeftRight, Clock3, Library, Monitor, Radio, Square, Wifi } from 'lucide-react'
import { Button } from '@/components/ui/button'
import { Select } from '@/components/ui/select'
import { validCandidate } from './invitation'
import { basename, type Device, type Run, type Snapshot } from './exchange-model'
import { Composer } from './exchange-send'
import { Transfers } from './exchange-receive'
import './exchange.css'

type Props = {
  network: string; devices: Device[]; networks: { id: string; address: string; name: string }[]; onNetwork: (id: string) => void
}

function Connect({ network, networks, devices, onNetwork, busy, run }: Props & { busy: boolean; run: Run }) {
  const [fingerprint, setFingerprint] = useState('')
  const [address, setAddress] = useState('')
  const [quota, setQuota] = useState('4096')
  const validQuota = /^\d{1,5}$/.test(quota) && Number(quota) >= 1 && Number(quota) <= 65536
  const ready = !busy && validQuota && networks.some(n => n.id === network) && devices.some(d => d.fingerprint === fingerprint)
  const valid = validCandidate({ address: address.trim(), fingerprint })
  const start = (target: string) => run(() => Call.ByName('main.TaskService.LANExchangeStart', network, fingerprint, target, Number(quota)))
  return <section className="lx-stack lx-connect" aria-label="建立收发会话">
    <p>一台电脑开启接收，另一台输入地址连接。连接后可双向收发，会话有效期 30 分钟。</p>
    <div className="lx-fields">
      <div className="lx-stack"><label htmlFor="lx-net">本机网卡</label>
        <Select id="lx-net" icon={<Wifi size={14} />} value={network} onValueChange={id => { onNetwork(id); setAddress('') }}
          disabled={busy || !networks.length} placeholder="选择与对方同网段的网卡"
          options={networks.map(n => ({ value: n.id, label: `${n.name} · ${n.address}` }))} /></div>
      <div className="lx-stack"><label htmlFor="lx-device">对方设备</label>
        <Select id="lx-device" icon={<Monitor size={14} />} value={fingerprint} onValueChange={id => { setFingerprint(id); setAddress('') }}
          disabled={busy || !devices.length} placeholder="选择已配对设备"
          options={devices.map(d => ({ value: d.fingerprint, label: `${basename(d.name)} · ${d.fingerprint.slice(0, 10)}` }))} /></div>
      <div className="lx-stack"><label htmlFor="lx-quota">本次接收额度</label>
        <div className="lx-line"><input id="lx-quota" className="lx-fill" type="text" inputMode="numeric" value={quota} disabled={busy}
          aria-invalid={!validQuota} onChange={e => setQuota(e.currentTarget.value)} />MiB</div></div>
    </div>
    {!validQuota && <p role="alert">请输入 1 至 65536 之间的整数。</p>}
    {!networks.length && <p>请回到「配对与设备」刷新网卡。</p>}
    <div className="lx-line lx-handshake">
      <Button size="sm" disabled={!ready} onClick={() => start('')}><Radio size={15} />开启接收</Button>
      <span>或</span>
      <input type="text" value={address} disabled={!ready} spellCheck={false} maxLength={32} autoComplete="off"
        aria-label="对方收发地址" placeholder="对方 IPv4:端口" aria-invalid={!!address && !valid} onChange={e => setAddress(e.currentTarget.value)} />
      <Button size="sm" variant="outline" disabled={!ready || !valid} onClick={() => start(address.trim())}>
        <ArrowLeftRight size={15} />连接设备</Button>
    </div>
    {address && !valid && <p role="alert">请填写私网地址和端口，例如 192.168.1.2:4567。</p>}
  </section>
}

const status = (): Promise<Snapshot> => Call.ByName('main.TaskService.LANExchangeStatus')
const stop = () => Call.ByName('main.TaskService.LANExchangeStop')
type Session = { data?: Snapshot; now: number; ended?: 'expired' | 'disconnected' | 'stopped'; unavailable?: boolean }

function transition(prev: Session, data: Snapshot, now: number): Session {
  const last = prev.data
  let ended = prev.ended
  if (data.active && data.peer) ended = undefined
  else if (last?.active && !data.active) ended = now >= last.expiresAt ? 'expired' : 'stopped'
  else if (last?.peer && !data.peer) ended = 'disconnected'
  else if (data.active && !last?.active) ended = undefined
  return { data, now, ended }
}

export function Exchange(props: Props) {
  const [{ data, now, ended, unavailable }, setSession] = useState<Session>({ now: Date.now() })
  const [busy, setBusy] = useState(true)
  const [stopping, setStopping] = useState(false)
  const [problem, setProblem] = useState(false)
  const revision = useRef(0)
  const active = data?.active

  // Serialise actions and snapshots. A late poll must not reopen a preview, text or library.
  async function refresh(seq: number) {
    try {
      const next = await status()
      if (revision.current !== seq) return
      if (typeof next?.active !== 'boolean') {
        setSession(prev => ({ ...prev, unavailable: true }))
        return
      }
      const at = Date.now()
      setSession(prev => transition(prev, next, at))
    } catch {
      if (revision.current === seq) setSession(prev => ({ ...prev, unavailable: true }))
    }
  }
  async function run(operation?: () => Promise<unknown>) {
    const seq = ++revision.current
    setBusy(true); setProblem(false)
    try { await operation?.() } catch { if (revision.current === seq) setProblem(true) }
    if (revision.current !== seq) return
    await refresh(seq)
    if (revision.current === seq) setBusy(false)
  }
  useEffect(() => {
    const seq = revision.current
    queueMicrotask(() => { if (seq === revision.current) void run() })
    return () => { revision.current++ }
  }, [])
  useEffect(() => {
    if (busy || !active) return
    const seq = revision.current
    let polling = false
    const timer = window.setInterval(async () => {
      if (polling || seq !== revision.current) return
      polling = true
      await refresh(seq)
      polling = false
    }, 1000)
    return () => clearInterval(timer)
  }, [busy, active])

  const device = props.devices.find(d => d.fingerprint === data?.fingerprint)
  const left = Math.max(0, Math.ceil(((data?.expiresAt ?? 0) - now) / 1000))
  const clock = [Math.floor(left / 60), left % 60].map(n => String(n).padStart(2, '0')).join(':')
  // Stop supersedes an in-flight picker, scan or export. Its response is
  // authoritative even if an earlier bridge promise settles much later.
  const end = <Button size="sm" variant="outline" disabled={stopping} onClick={async () => {
    setStopping(true)
    try { await run(stop) } finally { setStopping(false) }
  }}><Square size={13} />{stopping ? '正在停止…' : '停止收发'}</Button>
  return <div className="lx lx-stack">
    {unavailable ? <div className="lx-line">
      <p role="alert">无法确认会话状态，请重试或停止收发。</p>
      <Button size="sm" variant="outline" disabled={busy} onClick={() => run()}>重试</Button>{end}
    </div> : !data ? <p role="status">正在加载…</p> : <>
      {problem && <p role="alert">操作未完成。请检查连接、双方权限、额度和文件状态后重试。</p>}
      {ended && <p role="status" className="lx-warning">{ended === 'expired' ? '会话已过期，请重新连接。' : ended === 'disconnected'
        ? '对方已断开，请重新连接同一设备。' : '收发已停止。若未主动停止，请检查设备授权或重新连接。'}</p>}
      {!data.active ? <Connect {...props} run={run} busy={busy} /> : <>
        <section className="lx-stack lx-session" aria-label="当前会话">
          <div className="lx-line">
            <strong role="status" className="lx-line"><Radio size={16} />{!device ? '设备已撤销' : !left ? '会话已过期' :
              data.peer ? '已双向连接' : '等待对方连接'}</strong>
            <span className="lx-fill">{device && basename(device.name)} · {data.fingerprint.slice(0, 10)}</span>
            <time className="lx-line" aria-label={`会话剩余 ${clock}`}><Clock3 size={14} />{clock}</time>{end}
          </div>
          {busy && !stopping && <p role="status">正在处理本次操作，可随时停止收发。</p>}
          <div className="lx-line lx-meta">
            {data.address && <span>本机收发地址 <code>{data.address}</code></span>}
            {data.peer && <span>对方地址 <code>{data.peer}</code></span>}
            <span>{props.networks.find(n => n.id === data.networkID)?.name}</span>
            <span>接收额度 {data.quotaMiB} MiB</span>
          </div>
          {data.library && <div className="lx-line"><Library size={14} /><span>只读共享：{basename(data.library)}</span>
            <Button size="sm" variant="outline" disabled={busy} onClick={() => run(() => Call.ByName('main.TaskService.LANShareLibrary', false))}>
              停止共享</Button></div>}
        </section>
        {device && !!left && data.peer && <Composer key={`${device.fingerprint}:${data.expiresAt}`} device={device}
          shared={!!data.library} run={run} busy={busy} />}
      </>}
      <Transfers data={data} devices={props.devices} run={run} busy={busy} now={now} />
    </>}
  </div>
}
