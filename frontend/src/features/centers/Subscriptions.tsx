import { useMemo, useState, type FormEvent } from 'react'
import { CircleAlert, CircleCheck, Clock3, Plus, RefreshCw, Rss, Trash2 } from 'lucide-react'
import { Button, IconButton } from '@/components/ui/button'
import { parseDownloadURL } from '@/lib/utils'
import { useLocale } from '@/i18n'
import { centers, type Subscription } from '@/services/centers'
import { Confirm, Empty, Failure, Toolbar, useCollection } from './shared'

export function Subscriptions() {
  const locale = useLocale()
  const date = useMemo(() => new Intl.DateTimeFormat(locale, {
    dateStyle: 'medium', timeStyle: 'short',
  }), [locale])
  const { items, ready, busy, change, refreshButton, status } = useCollection(centers.Subscriptions)
  const [url, setURL] = useState('')
  const [invalid, setInvalid] = useState('')
  const [removing, setRemoving] = useState<Subscription>()

  function add(event: FormEvent) {
    event.preventDefault()
    if (busy) return
    const value = url.trim()
    const parsed = parseDownloadURL(value)
    if (!parsed || !['https:', 'http:'].includes(parsed.protocol) || parsed.username || parsed.password || value.includes('#')) {
      setInvalid('请填写公开的 HTTP 或 HTTPS 订阅地址，不要包含账号和密码。')
      return
    }
    void change(async () => {
      await centers.Subscribe(value)
      setURL('')
    })
  }

  return <>
    <Toolbar title="订阅管理" count={ready ? items.length : undefined}>{refreshButton}</Toolbar>
    <div className="center-scroll">
      <form className="subscription-form" onSubmit={add} noValidate>
        <div className="flex items-end gap-2">
          <label className="field min-w-0 flex-1">订阅地址
            <input value={url} placeholder="https://example.org/feed.xml" type="url" autoComplete="off" spellCheck={false}
              aria-invalid={!!invalid} aria-describedby="subscription-hint" disabled={busy}
              onChange={e => { setURL(e.target.value); setInvalid('') }} />
          </label>
          <Button type="submit" disabled={busy || !url.trim()}><Plus size={16} />添加订阅</Button>
        </div>
        <p id="subscription-hint">支持 RSS 与 Atom。添加后将定期检查并自动下载新增的同源文件，请仅订阅可信来源。</p>
      </form>
      <Failure message={invalid} />
      {status}
      {ready && !items.length && <Empty Icon={Rss} title="还没有订阅">添加订阅地址后，可在这里查看检查时间和下载来源。</Empty>}
      {items.length > 0 && <>
        <div className="center-caption">订阅源<span>每 30 分钟自动检查</span></div>
        <ul>{items.map(feed => {
          const name = feed.title || feed.url
          const Icon = feed.error ? CircleAlert : feed.lastCheck ? CircleCheck : Clock3
          return <li className="center-item subscription-item" key={feed.id}>
            <div className="file-icon"><Rss size={18} /></div>
            <div className="min-w-0 flex-1">
              <h2>{name}</h2>
              <p className="subscription-url">{feed.url}</p>
              <div className="subscription-state" data-failed={!!feed.error}>
                <Icon size={13} />{feed.lastCheck ? `上次检查：${date.format(feed.lastCheck)}` : '等待首次检查'}
              </div>
              {feed.error && <p className="mt-1 text-xs text-danger">{feed.error}</p>}
            </div>
            <div className="center-actions">
              <Button variant="outline" size="sm" disabled={busy} onClick={() => void change(() => centers.Poll(feed.id))}>
                <RefreshCw size={14} />立即检查
              </Button>
              <IconButton label={`取消订阅 ${name}`} disabled={busy} onClick={() => setRemoving(feed)}><Trash2 size={16} /></IconButton>
            </div>
          </li>
        })}</ul>
      </>}
    </div>
    {removing && <Confirm title="取消订阅" description="将停止检查此订阅源。已创建的任务和已下载的文件会保留。"
      submit="确认取消订阅" danger onCancel={() => setRemoving(undefined)}
      onConfirm={() => { setRemoving(undefined); void change(() => centers.Unsubscribe(removing.id)) }}>
      <b>{removing.title}</b><p>{removing.url}</p>
    </Confirm>}
  </>
}
