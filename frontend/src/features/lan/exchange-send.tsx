import { useState } from 'react'
import { Call } from '@wailsio/runtime'
import { ArrowDownToLine, FileUp, FolderSync, FolderUp, Library, MessageSquare, Send, StepForward } from 'lucide-react'
import { Button } from '@/components/ui/button'
import { Select } from '@/components/ui/select'
import { formatBytes } from '@/lib/utils'
import { useTaskStore } from '@/stores/tasks'
import { allowed, basename, byteSize, relativePath, type Device, type Entry, type Item, type Run } from './exchange-model'

type Controls = { run: Run; busy: boolean }

function TaskSender({ run, busy }: Controls) {
  const tasks = useTaskStore(state => state.tasks)
  const [id, setId] = useState('')
  const paused = Object.values(tasks).filter(task => task.status === 'paused' && !task.trashed)
  const valid = !!id && paused.some(task => task.id === id)
  return <>
    <p>仅发送暂停任务的 DPPART 接力包，可能包含下载链接与部分数据。对方确认导入后仍保持暂停。</p>
    <div className="lx-line">
      <Select className="lx-fill" aria-label="选择已暂停任务" placeholder={paused.length ? '选择已暂停任务' : '没有可用的暂停任务'}
        value={id} onValueChange={setId} disabled={busy || !paused.length}
        options={paused.map(task => ({ value: task.id, label: `${basename(task.name)} · ${formatBytes(task.downloaded)}` }))} />
      <Button size="sm" disabled={busy || !valid} onClick={() => run(() => Call.ByName('main.TaskService.LANSendTask', id))}>
        发送接力包</Button>
    </div>
  </>
}

function LibraryBrowser({ run, busy, share }: Controls & { share: boolean }) {
  const [listing, setListing] = useState<{ page: number; root: string; entries: Entry[]; more: boolean }>()
  const browse = (page: number) => run(async () => {
    setListing(undefined)
    const next = await Call.ByName('main.TaskService.LANBrowseLibrary', page)
    setListing({ ...next, page })
  })
  return <>
    <p>本机只共享所选目录，限本次会话、此设备只读。浏览需对方开放，拉取后仍须在当前收发中确认。</p>
    <div className="lx-line">
      <Button size="sm" variant="outline" disabled={busy || !share}
        onClick={() => run(() => Call.ByName('main.TaskService.LANShareLibrary', true))}>选择共享目录</Button>
      <Button size="sm" disabled={busy} onClick={() => browse(0)}>浏览对方只读库</Button>
    </div>
    {listing && <div className="lx-sheet">
      <div className="lx-line lx-between"><strong>{basename(listing.root)}</strong>
        <div className="lx-line">
          <Button size="sm" variant="ghost" disabled={busy || !listing.page} onClick={() => browse(listing.page - 1)}>上一页</Button>
          {listing.page + 1}
          <Button size="sm" variant="ghost" disabled={busy || !listing.more} onClick={() => browse(listing.page + 1)}>下一页</Button>
        </div>
      </div>
      {!listing.entries?.length && <p>此页没有可用条目。</p>}
      {listing.entries?.map(entry => <div key={entry.id} className="lx-entry">
        <bdi className="lx-fill">{relativePath(entry.path)}</bdi>
        {entry.directory ? <span>文件夹</span> : <><span>{formatBytes(entry.size)}</span>
          <Button size="sm" variant="outline" disabled={busy} aria-label={`拉取：${relativePath(entry.path)}`}
            onClick={() => run(() => Call.ByName('main.TaskService.LANPull', entry.id))}>
            <ArrowDownToLine size={14} />拉取</Button></>}
      </div>)}
    </div>}
  </>
}

export function Composer({ device, shared, run, busy }: Controls & { device: Device; shared: boolean }) {
  const [preferred, setMode] = useState<Item['kind']>('files')
  const [text, setText] = useState('')
  const [both, setBoth] = useState(false)
  const bytes = byteSize(text)
  const choices = [
    { id: 'files', icon: FileUp, title: <>文件</> }, { id: 'text', icon: MessageSquare, title: <>文本</> },
    { id: 'sync', icon: FolderSync, title: <>目录同步</> }, { id: 'task', icon: StepForward, title: <>任务接力</> },
    { id: 'library', icon: Library, title: <>只读库</> },
  ] as const
  const available = (id: Item['kind']) => id === 'library' || allowed(device.grants, id, false)
  const mode = available(preferred) ? preferred : choices.find(({ id }) => available(id))?.id ?? 'library'
  return <section className="lx-stack lx-compose" aria-label="发送与共享">
    <div className="lx-line" role="group" aria-label="发送方式">
      {choices.map(({ id, icon: Icon, title }) => <Button key={id} size="sm" variant="ghost" aria-pressed={mode === id}
        disabled={busy || !available(id)}
        onClick={() => { setMode(id); setBoth(false) }}><Icon size={15} />{title}</Button>)}
    </div>
    {mode === 'library' ? <LibraryBrowser run={run} busy={busy} share={!shared && device.grants.readLibrary} /> : <>
        {mode === 'files' && <>
          <p>选择后立即发送清单，由对方逐项确认。</p>
          <div className="lx-line">
            <Button size="sm" disabled={busy} onClick={() => run(() => Call.ByName('main.TaskService.LANSendFiles', false))}>
              <FileUp size={14} />选择文件发送</Button>
            <Button size="sm" variant="outline" disabled={busy} onClick={() => run(() => Call.ByName('main.TaskService.LANSendFiles', true))}>
              <FolderUp size={14} />选择目录发送</Button>
          </div>
        </>}
        {mode === 'task' && <TaskSender busy={busy} run={run} />}
        {mode === 'sync' && <>
          <p>仅发送一次差异预览，不覆盖文件、不传播删除。回传也须逐项确认。</p>
          <div className="lx-line lx-between">
            <label className="lx-check"><input type="checkbox" disabled={busy} checked={both}
              onChange={e => setBoth(e.currentTarget.checked)} />双向同步，邀请对方回传差异</label>
            <Button size="sm" disabled={busy} onClick={() => run(async () => {
              await Call.ByName('main.TaskService.LANSendSync', both); setBoth(false)
            })}>选择目录发送预览</Button>
          </div>
        </>}
        {mode === 'text' && <>
          <textarea rows={3} value={text} disabled={busy} aria-label="待发送文本" placeholder="手动粘贴或输入文本，不自动读取剪贴板"
            aria-invalid={bytes > 4096} onChange={e => setText(e.currentTarget.value)} />
          <div className="lx-line lx-between">
            <span className={bytes > 4096 ? 'lx-warning' : undefined}>{bytes} / 4096 B</span>
            <Button size="sm" disabled={busy || !text.trim() || bytes > 4096} onClick={() => run(async () => {
              await Call.ByName('main.TaskService.LANSendText', text); setText('')
            })}><Send size={14} />发送文本</Button>
          </div>
        </>}
      </>}
    <p>文本、同步和接力需双方授权。灰色选项可在「配对与设备」中检查权限。</p>
  </section>
}
