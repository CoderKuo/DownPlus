import { useEffect, useRef, useState } from 'react'
import { ArrowDownToLine, Clipboard, Clock3, CloudUpload, Link2Off, LoaderCircle, Server } from 'lucide-react'
import { Button } from '@/components/ui/button'
import { Select } from '@/components/ui/select'
import { Confirm } from '@/features/centers/shared'
import { notify } from '@/stores/view'
import { getLocale } from '@/i18n'
import { online, shareOrigin, shortID, type PublishedShare } from './online'

type Action = 'fetch' | 'publish' | 'revoke'
type Props = {
  source?: { title: string; code: string }
  receive: (code: string) => void
  create: () => void
}

// No auto-connect or persistence. Switching away releases the credentials;
// the sender can also paste a saved short code to revoke it later.
export function OnlineShare({ source, receive, create }: Props) {
  const [endpoint, setEndpoint] = useState('')
  const [token, setToken] = useState('')
  const [short, setShort] = useState('')
  const [ttl, setTTL] = useState(3600)
  const [reads, setReads] = useState(1)
  const [receipt, setReceipt] = useState<PublishedShare>()
  const [confirm, setConfirm] = useState<'publish' | 'revoke'>()
  const [pending, setPending] = useState<Action>()
  const [error, setError] = useState('')
  const [status, setStatus] = useState('')
  const active = useRef<string | null>(null)
  const origin = shareOrigin(endpoint)
  const id = shortID(short)
  const canManage = !!origin && /^[a-fA-F\d]{64}$/.test(token)
  const encrypted = source?.code.startsWith('DP1.e.')

  useEffect(() => () => {
    const op = active.current
    active.current = null
    if (op) void online.cancel(op).catch(() => {})
  }, [])

  function cancel() {
    const op = active.current
    if (!op) return
    active.current = null
    setPending(undefined)
    setStatus('已取消等待。服务若已处理请求，读取次数或发布状态可能已改变。')
    void online.cancel(op).catch(() => {})
  }

  async function run(action: Action) {
    setConfirm(undefined)
    if (active.current || !origin || (action !== 'fetch' && !canManage) || (action === 'publish' ? !source : !id)) return
    const op = crypto.randomUUID()
    active.current = op
    setError('')
    setStatus('')
    setPending(action)
    try {
      if (action === 'publish') {
        const out = await online.publish(op, origin, token, source!.code, ttl, reads)
        if (op !== active.current) return
        if (!shortID(`DPS1.${out.id}`) || out.maxReads !== reads || !(out.expiresAt > Date.now())) throw new Error()
        setShort(`DPS1.${out.id}`)
        setReceipt(out)
        setStatus('短口令已发布。请将服务地址和短口令发给接收方，不要发送管理令牌。')
      } else if (action === 'revoke') {
        await online.revoke(op, origin, token, id)
        if (op !== active.current) return
        setShort('')
        setReceipt(undefined)
        setStatus('短口令已撤销。已取回的副本不受影响。')
      } else {
        const out = await online.fetch(op, origin, id)
        if (op !== active.current) return
        if (!(out.expiresAt > Date.now()) || out.code.length > 65_536 || !/^DP1\.[ep]\./.test(out.code)) throw new Error()
        receive(out.code)
      }
    } catch {
      if (op !== active.current) return
      if (action === 'fetch') setError('取回失败。请检查服务和短口令，或确认它未过期、未撤销且仍有读取次数。')
      else if (action === 'revoke') setError('无法确认撤销。请核对服务、管理令牌和短口令。')
      else setError('无法确认发布。请检查服务地址、管理令牌和服务容量。')
    } finally {
      if (op === active.current) {
        active.current = null
        setPending(undefined)
      }
    }
  }

  async function copyShort() {
    try {
      await navigator.clipboard.writeText(`DPS1.${id}`)
      notify('短口令已复制。')
    } catch { setError('无法写入剪贴板，请手动选择并复制口令。') }
  }

  return <div className="sharing-content online-share">
    <p className="sharing-safety">仅使用自己信任的 DownPlus 服务。守护进程需加 -shares 启动。短口令仅存于服务内存，重启后失效。</p>
    <div className="sharing-form">
      <label><span><Server size={14} />分享服务地址</span>
        <input type="url" autoComplete="off" spellCheck={false} maxLength={512} placeholder="https://share.example.org" disabled={!!pending}
          value={endpoint} aria-invalid={!!endpoint && !origin} onChange={event => {
            setEndpoint(event.target.value); setToken(''); setReceipt(undefined); setError(''); setStatus('')
          }} />
      </label>
      <label>管理令牌（仅发布和撤销需要）<input type="password" autoComplete="off" spellCheck={false} maxLength={64} disabled={!origin || !!pending}
        value={token} placeholder="64 位十六进制，仅当前页面使用" onChange={event => setToken(event.target.value)} /></label>
    </div>
    <p className="sharing-muted">请填写公网 HTTPS 源或数字回环 HTTP 源，不含路径和参数。本机示例：http://127.0.0.1:17890</p>
    <section className="online-receipt" aria-label="取回或撤销">
      <label className="sharing-paste">在线短口令<input autoComplete="off" spellCheck={false} maxLength={40} disabled={!!pending}
        value={short} placeholder="DPS1.…" aria-invalid={!!short && !id} onChange={event => {
          setShort(event.target.value); setReceipt(undefined); setStatus(''); setError('')
        }} /></label>
      <div className="sharing-actions">
        <Button disabled={!id || !origin || !!pending} onClick={() => void run('fetch')}><ArrowDownToLine size={15} />取回口令</Button>
        <Button size="sm" variant="outline" disabled={!id || !!pending} onClick={() => void copyShort()}><Clipboard size={14} />复制短口令</Button>
        <Button size="sm" variant="ghost" className="ml-auto text-danger" disabled={!id || !canManage || !!pending} onClick={() => setConfirm('revoke')}><Link2Off size={14} />撤销短口令</Button>
      </div>
      {receipt && <p className="online-expiry"><Clock3 size={14} /><span>有效至 {new Date(receipt.expiresAt).toLocaleString(getLocale())} · 最多读取 {receipt.maxReads} 次</span></p>}
      <p className="sharing-muted">每次取回消耗一次读取机会。取回后仍需在本机解析、选择并确认，不会自动下载。</p>
    </section>
    {pending && <div className="sharing-actions" role="status"><LoaderCircle className="animate-spin" size={15} />正在联系分享服务…<Button size="sm" variant="outline" onClick={cancel}>取消请求</Button></div>}
    {status && <p role="status" className="sharing-safety">{status}</p>}
    {error && <p role="alert" className="sharing-problem">{error}</p>}
    <section className="online-publish">
      <h3><CloudUpload size={16} />发布离线口令</h3>
      {source ? <>
        <p className="sharing-muted"><bdi>{source.title}</bdi> · {encrypted ? '已在本机加密，解锁密码请另行告知。' : '未加密，服务方和持码人均可读取合集内容。'}</p>
        <div className="online-limits">
          <div className="field"><label htmlFor="share-ttl">有效期</label>
            <Select id="share-ttl" value={ttl} onValueChange={setTTL} disabled={!!pending} options={[
              { value: 60, label: '1 分钟' }, { value: 600, label: '10 分钟' }, { value: 3600, label: '1 小时' },
              { value: 86400, label: '1 天' }, { value: 604800, label: '7 天' },
            ]} /></div>
          <div className="field"><label htmlFor="share-reads">读取上限</label>
            <Select id="share-reads" value={reads} onValueChange={setReads} disabled={!!pending}
              options={[1, 3, 5, 10, 50, 100].map(n => ({ value: n, label: `${n} 次` }))} /></div>
          <Button variant="outline" disabled={!canManage || !!pending} onClick={() => setConfirm('publish')}>发布短口令</Button>
        </div>
      </> : <div className="sharing-actions"><p className="sharing-muted">请先生成离线口令，或从历史记录中打开已发送的口令。</p>
        <Button variant="outline" size="sm" disabled={!!pending} onClick={create}>去创建</Button></div>}
    </section>
    {confirm === 'publish' && source && <Confirm title="确认发布短口令" submit="确认发布"
      description="仅向下方服务发送当前离线口令和管理授权，不传送文件或解锁密码。" onCancel={() => setConfirm(undefined)} onConfirm={() => void run('publish')}>
      <bdi>{origin}</bdi><p>{source.title}</p><p>有效 {ttl / 60} 分钟 · 读取上限 {reads} 次</p>
      {!encrypted && <p className="text-warning">未加密，服务方和持码人均可读取合集内容。</p>}
    </Confirm>}
    {confirm === 'revoke' && <Confirm title="确认撤销短口令" submit="确认撤销" danger
      description="撤销后无法再次取回，但已取回的副本仍可使用。" onCancel={() => setConfirm(undefined)} onConfirm={() => void run('revoke')}>
      <bdi>{origin}</bdi><p>DPS1.{id}</p>
    </Confirm>}
  </div>
}
