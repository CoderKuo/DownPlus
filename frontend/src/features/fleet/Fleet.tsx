import * as Dialog from '@radix-ui/react-dialog'
import { useEffect, useRef, useState, type FormEvent } from 'react'
import { Cable, HardDrive, KeyRound, LoaderCircle, LockKeyhole, Monitor, Plus, Search, SendHorizontal, Server, Trash2, Unplug } from 'lucide-react'
import { Button, IconButton } from '@/components/ui/button'
import { Select } from '@/components/ui/select'
import { Confirm, Loading } from '@/features/centers/shared'
import { fleet, problemCode, type FleetNode } from './bridge'
import { Problem } from './Problem'
import { RemoteTasks } from './RemoteTasks'
import { FleetSearch } from './Search'
import { Relay } from './Relay'
import './fleet.css'

const devices = { computer: Monitor, server: Server, nas: HardDrive }

function Device({ kind }: Pick<FleetNode, 'kind'>) {
  const Icon = devices[kind]
  return <span className="fleet-device"><Icon size={19} aria-hidden /></span>
}

function AddNode({ close, added }: { close: () => void; added: (node: FleetNode) => void }) {
  const [opener] = useState(() => document.activeElement)
  const [pending, setPending] = useState(false)
  const [kind, setKind] = useState<FleetNode['kind']>('computer')
  const [error, setError] = useState('')
  const secret = useRef<HTMLInputElement>(null)
  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (pending || !secret.current) return
    const fields = new FormData(event.currentTarget)
    const token = secret.current.value.trim()
    secret.current.value = ''
    setError('')
    setPending(true)
    try {
      added(await fleet.add(String(fields.get('deviceLabel')).trim(), String(fields.get('kind')), String(fields.get('origin')).trim(), token))
    } catch (e) {
      setError(problemCode(e))
      setPending(false)
    }
  }
  return <Dialog.Root open onOpenChange={open => { if (!open && !pending) close() }}>
    <Dialog.Portal>
      <Dialog.Overlay className="dialog-overlay" />
      <Dialog.Content className="dialog fleet-dialog" data-wide onPointerDownOutside={e => e.preventDefault()}
        onKeyDown={e => e.stopPropagation()}
        onCloseAutoFocus={e => { e.preventDefault(); if (opener instanceof HTMLElement) opener.focus() }}>
        <form autoComplete="off" onSubmit={submit}>
          <div className="dialog-header flex items-center gap-2.5">
            <Cable size={19} className="text-brand" /><Dialog.Title>添加节点</Dialog.Title>
          </div>
          <div className="dialog-body">
            <Dialog.Description>请确认目标设备已运行 DownPlus Daemon。</Dialog.Description>
            <fieldset disabled={pending}>
              <div className="fleet-pair">
                <label className="field">节点名称<input required name="deviceLabel" maxLength={48} /></label>
                <label className="field">设备类型
                  <Select<FleetNode['kind']> name="kind" value={kind} onValueChange={setKind} options={[
                    { value: 'computer', label: '电脑' }, { value: 'server', label: '服务器' }, { value: 'nas', label: 'NAS' },
                  ]} />
                </label>
              </div>
              <label className="field">服务地址<input required name="origin" dir="ltr" maxLength={512} spellCheck={false}
                placeholder="http://127.0.0.1:17890" aria-describedby="fleet-address-note" /></label>
              <p id="fleet-address-note">远程须用 HTTPS，本机可用数字回环 HTTP 地址。不含路径、账号或参数。</p>
              <label className="field">管理令牌（可选）<input ref={secret} type="password" autoComplete="off" spellCheck={false}
                aria-describedby="fleet-session-note" /></label>
              <p id="fleet-session-note">填写后立即连接，留空仅保存节点。令牌仅在本次会话中使用，退出后清除。</p>
            </fieldset>
            <Problem code={error} />
          </div>
          <div className="dialog-footer flex justify-end gap-2.5">
            <Button variant="outline" disabled={pending} onClick={close}>取消</Button>
            <Button type="submit" disabled={pending}>{pending && <LoaderCircle className="animate-spin" size={15} />}保存节点</Button>
          </div>
        </form>
      </Dialog.Content>
    </Dialog.Portal>
  </Dialog.Root>
}

function NodePanel({ node, focus, create, changed, removed }: {
  node: FleetNode; focus?: string; create: () => void; changed: (next: FleetNode) => void; removed: () => void
}) {
  const [confirm, setConfirm] = useState(false)
  const [pending, setPending] = useState(false)
  const [error, setError] = useState('')
  const secret = useRef<HTMLInputElement>(null)
  async function change(token?: string) {
    if (pending) return
    setConfirm(false)
    setPending(true)
    setError('')
    try {
      if (token !== undefined) changed(await fleet.token(node.id, token))
      else { await fleet.remove(node.id); removed() }
    } catch (e) {
      setError(problemCode(e))
      setPending(false)
    }
  }
  function connect(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (!secret.current) return
    const token = secret.current.value.trim()
    secret.current.value = ''
    if (!token) { setError('fleet.token'); return }
    void change(token)
  }
  return <section className="fleet-panel" aria-label={`当前节点：${node.name}`}>
    <header className="fleet-target">
      <div className="min-w-0 flex-1">
        <h3><bdi>{node.name}</bdi></h3>
        <code dir="ltr">{node.origin}</code>
      </div>
      {node.hasToken && <Button size="sm" variant="ghost" disabled={pending} onClick={() => void change('')}>
        <Unplug size={15} />断开连接</Button>}
      <IconButton label="移除节点" disabled={pending} onClick={() => setConfirm(true)}><Trash2 size={16} /></IconButton>
    </header>
    <Problem code={error} />
    {node.hasToken ? <RemoteTasks node={node} focus={focus} create={create} /> : <form className="fleet-unlock" autoComplete="off" onSubmit={connect}>
      <KeyRound size={22} aria-hidden className="text-brand" />
      <h4>等待连接</h4>
      <p>请输入此节点的管理令牌。断开连接或退出后需要重新输入。</p>
      <div className="flex items-end gap-2">
        <label className="field min-w-0 flex-1">管理令牌<input required type="password" ref={secret}
          autoComplete="off" spellCheck={false} disabled={pending} /></label>
        <Button type="submit" disabled={pending}>连接节点</Button>
      </div>
    </form>}
    {confirm && <Confirm danger title="移除节点" submit="确认移除节点" onCancel={() => setConfirm(false)} onConfirm={() => void change()}
      description="只删除此设备的连接配置和会话令牌，不会停止下载或删除节点上的任务。">
      <bdi>{node.name}</bdi><p dir="ltr">{node.origin}</p>
    </Confirm>}
  </section>
}

function FirstNode({ add }: { add: () => void }) {
  return <div className="fleet-start">
    <div className="fleet-wiring" aria-hidden>
      <svg viewBox="0 0 222 110" fill="none" stroke="currentColor" strokeWidth="1.6">
        <path d="M35 36v17q0 7 7 7h138q7 0 7-7V36M111 36v48" />
        <g fill="var(--background)"><circle cx="111" cy="60" r="4" /><circle cx="111" cy="88" r="6" /></g>
        <circle cx="111" cy="88" r="2" fill="currentColor" />
      </svg>
      <Device kind="computer" /><Device kind="server" /><Device kind="nas" />
    </div>
    <h2>连接第一台设备</h2>
    <p>添加电脑、服务器或 NAS 上已有的 DownPlus Daemon。连接后即可跨节点搜索，或把下载交给其他设备。</p>
    <Button onClick={add}><Plus size={16} />添加节点</Button>
  </div>
}

export function Fleet() {
  const [nodes, setNodes] = useState<FleetNode[]>()
  const [view, show] = useState<{ kind: 'node' | 'search' | 'relay'; id?: string; task?: string }>({ kind: 'node' })
  const select = (id: string, task?: string) => show({ kind: 'node', id, task })
  const [adding, setAdding] = useState(false)
  const [error, setError] = useState('')
  const [attempt, retry] = useState(0)
  useEffect(() => {
    let active = true
    queueMicrotask(async () => {
      if (!active) return
      try {
        const entries = await fleet.nodes()
        if (!Array.isArray(entries)) throw new Error()
        if (active) setNodes(entries)
      } catch (e) { if (active) setError(problemCode(e)) }
    })
    return () => { active = false }
  }, [attempt])
  if (error) return <div className="fleet flex items-center gap-2">
    <Problem code={error} /><Button size="sm" variant="outline" onClick={() => { setError(''); retry(attempt + 1) }}>重试</Button>
  </div>
  if (!nodes) return <Loading />
  const current = nodes.find(n => n.id === view.id) ?? nodes[0]
  const authorized = nodes.filter(n => n.hasToken)
  const sessionKey = authorized.map(n => n.id).join(':')
  return <div className="fleet">
    {!current ? <FirstNode add={() => setAdding(true)} /> : <div className="fleet-workspace">
      <div className="fleet-directory">
        <header><h2>设备节点</h2><span>{nodes.length}</span>
          <IconButton className="ml-auto" label="添加节点" onClick={() => setAdding(true)}><Plus size={17} /></IconButton>
        </header>
        <nav aria-label="多设备任务" className="fleet-shortcuts">
          <button type="button" onClick={() => show({ kind: 'search' })} aria-current={view.kind === 'search' || undefined}>
            <Search size={17} aria-hidden />统一搜索
          </button>
          <button type="button" onClick={() => show({ kind: 'relay' })} aria-current={view.kind === 'relay' || undefined}>
            <SendHorizontal size={17} aria-hidden />任务接力
          </button>
        </nav>
        <nav aria-label="切换节点">
          {nodes.map(n => <button type="button" key={n.id} onClick={() => select(n.id)}
            title={n.origin} aria-label={n.name} aria-current={view.kind === 'node' && current.id === n.id || undefined}>
            <Device kind={n.kind} />
            <span className="min-w-0"><bdi className="block truncate">{n.name}</bdi>
              <small>{n.kind === 'computer' ? '电脑' : n.kind === 'server' ? '服务器' : 'NAS'}</small>
            </span>
            {!n.hasToken && <LockKeyhole aria-label="等待连接" size={13} className="ml-auto text-muted" />}
          </button>)}
        </nav>
      </div>
      {/* A new component owns each session. Never reuse tasks, errors, pending actions or drafts across nodes. */}
      {view.kind === 'search' ? <FleetSearch key={sessionKey} nodes={authorized} open={select} />
        : view.kind === 'relay' ? <Relay key={`${sessionKey}:${view.id ?? ''}`} nodes={authorized} initialNode={view.id} open={select} />
          : <NodePanel key={`${current.id}:${current.hasToken}`} node={current} focus={view.id === current.id ? view.task : undefined}
            create={() => show({ kind: 'relay', id: current.id })}
            changed={next => setNodes(list => list?.map(n => n.id === next.id ? next : n))}
            removed={() => setNodes(list => list?.filter(n => n.id !== current.id))} />}
    </div>}
    {adding && <AddNode close={() => setAdding(false)} added={node => {
      setNodes(list => [...(list ?? []), node]); select(node.id); setAdding(false)
    }} />}
  </div>
}
