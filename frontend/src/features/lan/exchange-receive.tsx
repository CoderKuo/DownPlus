import { useState } from 'react'
import { Call } from '@wailsio/runtime'
import { ArrowDownLeft, ArrowUpRight, Check, ChevronLeft, ChevronRight, ClipboardCopy, FolderOpen, Inbox } from 'lucide-react'
import { Button, IconButton } from '@/components/ui/button'
import { useLocale } from '@/i18n'
import { formatBytes } from '@/lib/utils'
import { allowed, basename, plan, relativePath, type Device, type Item, type Preview, type Run, type Snapshot } from './exchange-model'

const pageSize = 8
function Pager({ page, count, move }: { page: number; count: number; move: (index: number) => void }) {
  if (count <= pageSize) return null
  return <div className="lx-line lx-pages">
    <IconButton label="上一页" disabled={!page} onClick={() => move(page - 1)}><ChevronLeft size={14} /></IconButton>
    <span>{page + 1} / {Math.ceil(count / pageSize)}</span>
    <IconButton label="下一页" disabled={(page + 1) * pageSize >= count} onClick={() => move(page + 1)}><ChevronRight size={14} /></IconButton>
  </div>
}

type Controls = { busy: boolean; run: Run }
function Receive({ item, busy, run }: Controls & { item: Item }) {
  const [preview, setPreview] = useState<Preview>()
  const [selected, setSelected] = useState(new Map<string, string>())
  const [reply, setReply] = useState(false)
  const [page, setPage] = useState(0)
  const result = preview && plan(item, preview, selected, reply)
  function select(id: string, name?: string) {
    const next = new Map(selected)
    if (name === undefined) next.delete(id)
    else next.set(id, name)
    setSelected(next)
  }
  const inspect = () => run(async () => {
    setPreview(undefined); setSelected(new Map()); setReply(false); setPage(0)
    const next: Preview | null = await Call.ByName('main.TaskService.LANPreview', item.id)
    if (next) setPreview(next)
  })
  return <div className="lx-stack">
    {item.kind === 'sync' && <p>选择目标父目录。仅接收勾选项，不覆盖文件，也不传播删除。</p>}
    {item.kind === 'task' && <p>选择保存目录并接收后，将校验接力包并显示内部任务名，仍需确认导入。</p>}
    <div className="lx-line">
      <Button size="sm" variant="outline" disabled={busy} onClick={inspect}><FolderOpen size={14} />
        {preview ? '重新选择目录' : '选择保存目录并预览'}</Button>
      {preview && <span>保存到：{basename(preview.folder)}</span>}
    </div>
    {result && <div className="lx-sheet lx-stack">
      <p>逐项勾选，未选即跳过。重名文件请改名或跳过，目录和接力包不可改名。</p>
      <div>{result.rows.slice(page * pageSize, (page + 1) * pageSize).map(row => {
        const { entry, name, checked, blocked } = row
        const path = relativePath(entry.path)
        return <div className="lx-entry" key={entry.id}>
          <label className="lx-check lx-fill">
            <input type="checkbox" disabled={busy || blocked} checked={checked} aria-label={path}
              onChange={e => select(entry.id, e.currentTarget.checked ? name : undefined)} />
            <bdi>{path}</bdi>
          </label>
          <span>{entry.directory ? '文件夹' : formatBytes(entry.size)}</span>
          {row.unchanged ? <span>内容相同</span> : row.conflict && <strong className="lx-warning">{blocked ? '冲突，已跳过' : '重名'}</strong>}
          {checked && row.rename && <input type="text" disabled={busy} aria-label={`另存为：${path}`}
            value={name} placeholder={row.conflict ? '需改名' : '留空保留原名'} aria-invalid={result.invalid.has(entry.id)}
            onChange={e => select(entry.id, e.currentTarget.value)} />}
        </div>
      })}</div>
      <Pager page={page} count={result.rows.length} move={setPage} />
      {!!result.invalid.size && <p role="alert">请检查所选文件名，不得重名或包含路径。</p>}
      {item.kind === 'sync' && item.bidirectional && <>
        <label className="lx-check"><input type="checkbox" disabled={busy} checked={reply} onChange={e => setReply(e.currentTarget.checked)} />
          同时向对方发送本机同名目录的差异预览</label>
        {reply && <p>接下来请再次选择目标父目录下已有的同名子目录。对方仍须逐项确认，不覆盖文件。</p>}
      </>}
      <div className="lx-line lx-between">
        <span aria-live="polite">已选 {result.choices.length} / {result.rows.length} · {formatBytes(result.bytes)}</span>
        <Button size="sm" disabled={busy || !result.ready} onClick={() => run(() =>
          Call.ByName('main.TaskService.LANAccept', item.id, result.choices, result.reply))}>
          <Check size={14} />{result.noChange ? '确认无变化' : '接收所选项'}</Button>
      </div>
    </div>}
  </div>
}

function Transfer({ item, device, connected, history, busy, run, now }: Controls & {
  item: Item; device?: Device; connected: boolean; history: boolean; now: number
}) {
  const locale = useLocale()
  const { id, incoming, kind, state } = item
  const expired = item.expiresAt > 0 && item.expiresAt <= now && !history
  const enabled = !expired && device && allowed(device.grants, kind, incoming)
  const live = enabled && connected
  const pending = incoming && state === 'pending'
  const review = incoming && state === 'review' && kind === 'task'
  const active = !history && (state === 'pending' || state === 'running' || state === 'paused' || review)
  const action = (verb: 'pause' | 'resume' | 'cancel' | 'reject') => run(() => Call.ByName('main.TaskService.LANAction', id, verb))
  const decide = (copy: boolean) => run(() => Call.ByName('main.TaskService.LANDecideText', id, copy))
  const kinds = { files: <>文件</>, sync: <>目录同步</>, task: <>任务接力</>, text: <>文本</>, library: <>只读库</> }
  const states = { pending: incoming ? <>待本机确认</> : <>待对方确认</>, running: <>传输中</>, paused: <>已暂停</>,
    done: <>已完成</>, failed: <>传输失败</>, expired: <>已过期</>, cancelled: <>已取消</>, rejected: <>已拒绝</>, review: <>待确认导入</> }
  return <article className="lx-stack lx-transfer" data-review={active && (pending || review)}>
    <div className="lx-line">
      <span className="lx-direction">{incoming ? <><ArrowDownLeft size={15} />接收</> : <><ArrowUpRight size={15} />发送</>}</span>
      <span>{kinds[kind]}</span>
      <strong className="lx-fill"><bdi>{kind !== 'text' && !review && item.label && basename(item.label)}</bdi></strong>
      <span className={state === 'failed' || expired ? 'lx-warning' : undefined}>{expired ? states.expired : states[state]}</span>
    </div>
    <div className="lx-line lx-meta">
      <span>{device ? basename(device.name) : '已撤销设备'} · {item.fingerprint.slice(0, 10)}</span>
      {item.folder && <span>{basename(item.folder)}</span>}
      {kind !== 'text' && <span>{formatBytes(item.done)} / {formatBytes(item.total)}</span>}
      {active && item.expiresAt > now && <span>有效至 {new Date(item.expiresAt).toLocaleString(locale)}</span>}
      {item.updatedAt > 0 && <time>{new Date(item.updatedAt).toLocaleString(locale)}</time>}
    </div>
    {state === 'running' && item.total > 0 && <progress aria-label="收发进度" value={item.done} max={item.total} />}
    {active && <>
      {!expired && !enabled && <p className="lx-warning">设备已撤销或本机未授权此操作。</p>}
      {state === 'paused' && <p>断线后请重新连接同一设备，由发送方先恢复，再由接收方继续。</p>}
      {live && pending && kind === 'text' && <>
        <pre dir="auto">{item.text}</pre><p>确认复制将覆盖本机剪贴板。</p>
      </>}
      {enabled && review && <p>已核验的任务名：<strong><bdi>{basename(item.label)}</bdi></strong></p>}
      {pending && !connected && <p>请重新连接此设备，等待对方恢复发送。</p>}
      {live && pending && kind !== 'text' &&
        <Receive item={item} busy={busy} run={run} />}
      <div className="lx-line">
        {pending || review ? <Button size="sm" variant="outline" disabled={busy}
          onClick={() => kind === 'text' ? decide(false) : action('reject')}>拒绝</Button> :
          <Button size="sm" variant="outline" disabled={busy} onClick={() => action('cancel')}>取消传输</Button>}
        {live && pending && kind === 'text' && <Button size="sm" disabled={busy || !item.text} onClick={() => decide(true)}>
          <ClipboardCopy size={14} />复制到本机</Button>}
        {review && <Button size="sm" disabled={busy || !enabled || !item.label} onClick={() => run(() =>
          Call.ByName('main.TaskService.LANImportTask', id))}>确认导入并保持暂停</Button>}
        {state === 'running' && <Button size="sm" variant="outline" disabled={busy || !live} onClick={() => action('pause')}>暂停传输</Button>}
        {state === 'paused' && <Button size="sm" disabled={busy || !live} onClick={() => action('resume')}>
          {incoming ? '恢复接收' : '恢复发送'}</Button>}
      </div>
    </>}
  </article>
}

export function Transfers({ data, devices, busy, run, now }: Controls & { data: Snapshot; devices: Device[]; now: number }) {
  const [history, setHistory] = useState(false)
  const [index, setIndex] = useState(0)
  const items = (history ? data.history : data.items) ?? []
  const page = Math.min(index, Math.max(0, Math.ceil(items.length / pageSize) - 1))
  const receipt = data.history?.[0]
  return <section className="lx-stack" aria-label="收发记录">
    <div className="lx-line lx-between">
      <div className="lx-line" role="group" aria-label="收发记录视图">
        <Button size="sm" variant="ghost" aria-pressed={!history} onClick={() => { setHistory(false); setIndex(0) }}>
          <Inbox size={15} />当前收发 <span>{data.items?.length ?? 0}</span></Button>
        <Button size="sm" variant="ghost" aria-pressed={history} onClick={() => { setHistory(true); setIndex(0) }}>收发历史</Button>
      </div>
      <Pager page={page} count={items.length} move={setIndex} />
    </div>
    {history && <p>仅保留最近 24 小时内的 16 条记录，不保存文本正文。</p>}
    {!items.length && <p className="lx-empty">{history ? '暂无收发历史。' : '暂无收发项。收到请求后，请在这里逐项确认。'}</p>}
    {!history && receipt && <div role="status" aria-label="最近结果">
      <p>最近结果</p>
      <Transfer item={receipt} device={devices.find(d => d.fingerprint === receipt.fingerprint)} history
        now={now} connected={false} busy={busy} run={run} />
    </div>}
    {items.slice(page * pageSize, (page + 1) * pageSize).map(item => <Transfer key={`${history}:${item.id}:${item.state}`}
      item={item} device={devices.find(d => d.fingerprint === item.fingerprint)} history={history} now={now}
      connected={data.active && data.expiresAt > now && !!data.peer && data.fingerprint === item.fingerprint} busy={busy} run={run} />)}
  </section>
}
