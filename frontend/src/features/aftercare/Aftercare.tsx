import { useEffect, useState } from 'react'
import * as Dialog from '@radix-ui/react-dialog'
import { ArchiveRestore, Check, CircleAlert, FolderOpen, LogOut, Moon, Power, Timer, TriangleAlert } from 'lucide-react'
import { Button } from '@/components/ui/button'
import { Confirm, Loading, Switch } from '@/features/centers/shared'
import { arm, cancel, refresh, setExtract, useAftercare, type Action, type AftercareView } from './bridge'
import './aftercare.css'

const icons = { folder: FolderOpen, quit: LogOut, hibernate: Moon, shutdown: Power }
const actions = Object.keys(icons) as Action[]

function ActionName({ action }: { action: Action }) {
  switch (action) {
    case 'folder': return <>打开文件夹</>
    case 'quit': return <>退出 DownPlus</>
    case 'hibernate': return <>休眠</>
    case 'shutdown': return <>关机</>
  }
}

function ArchiveResult({ view }: { view: AftercareView }) {
  const { archive, result } = view
  if (!result) return null
  const bad = result !== 'extracted' && result !== 'extracting' && result !== 'cancelled'
  return <p role="status" className="aftercare-report" data-warning={bad}>
    <bdi>{result === 'extracted' ? `${archive}.extracted` : archive}</bdi>
    {result === 'extracting' && '正在解压…'}
    {result === 'extracted' && '解压完成'}
    {result === 'cancelled' && '已停止解压'}
    {result === 'missing' && '未找到 7-Zip，已跳过此压缩包。'}
    {result === 'conflict' && '名称冲突，未覆盖已有内容。'}
    {result === 'unsafe' && '已拒绝不安全的路径、链接或不支持的条目。'}
    {result === 'limit' && '已超出解压配额。'}
    {result === 'failed' && '解压失败，请检查压缩包、可用空间和写入权限。'}
  </p>
}

function RequestError() {
  const error = useAftercare(state => state.error)
  if (!error) return null
  return <div className="aftercare-error" role="alert">
    <CircleAlert size={15} />
    {error === 'read' && '无法读取完成后操作。'}
    {error === 'save' && '无法应用更改，请检查设置后重试。'}
    {error === 'cancel' && '尚未确认取消，请重试。'}
    {error === 'read' && <Button size="sm" variant="outline" onClick={() => void refresh()}>重试</Button>}
  </div>
}

export function Aftercare() {
  const { view, busy, error } = useAftercare()
  const [pending, setPending] = useState<Action>()
  useEffect(() => { void refresh() }, [])
  useEffect(() => {
    if (view?.action || (!view?.autoExtract && view?.outcome !== 'running')) return
    const interval = window.setInterval(() => void refresh(), 2000)
    return () => window.clearInterval(interval)
  }, [view?.autoExtract, view?.action, view?.outcome])

  if (!view) return error ? <RequestError /> : <Loading />
  return <div className="aftercare-panel">
    <RequestError />
    <section className="aftercare-stage" aria-labelledby="aftercare-extract">
      <ArchiveRestore className="aftercare-stage-icon" size={20} />
      <header>
        <h2 id="aftercare-extract">下载完成后自动解压</h2>
        <Switch label="下载完成后自动解压" checked={view.autoExtract} disabled={busy} onChange={setExtract} />
      </header>
      <p>只处理启用后完成的压缩包。保留原文件，在同一位置新建独立文件夹。</p>
      <div className="aftercare-formats">
        <strong>ZIP</strong><span>内置解压</span>
        <strong>RAR · 7z</strong>
        {view.sevenZip ? <span>已检测到 7-Zip</span> : <span className="aftercare-warning">未检测到 7-Zip。安装并重启 DownPlus 后可用。</span>}
      </div>
      <details>
        <summary>解压位置与安全限制</summary>
        <p><code>photos.zip → photos.zip.extracted/</code></p>
        <p>拒绝越界路径、链接和重名条目，不覆盖已有文件夹。仅解压可信来源的文件。</p>
        <p>压缩包最大 2 GiB，单文件最大 1 GiB，解压总量最大 4 GiB。ZIP 最多 10,000 条，RAR 和 7z 最多 256 条。另有限时与压缩率限制。</p>
      </details>
      <ArchiveResult view={view} />
    </section>
    <section className="aftercare-stage" aria-labelledby="aftercare-action">
      <Timer className="aftercare-stage-icon" size={20} />
      <header>
        <h2 id="aftercare-action">全部任务完成后</h2>
        <span className="aftercare-scope">仅本次启动 · 执行一次</span>
      </header>
      <p>下次有下载完成且回收站外的任务全部完成时，开始 30 秒倒计时。期间可随时取消。</p>
      <div role="group" aria-labelledby="aftercare-action" className="aftercare-actions">
        {actions.map(action => {
          const Icon = icons[action]
          return <button key={action} type="button" aria-pressed={action === view.action} disabled={busy || !!view.action || view.outcome === 'running'}
            onClick={() => action === 'folder' ? void arm(action, false) : setPending(action)}>
            <Icon size={18} /><ActionName action={action} />
            {action === view.action && <Check className="aftercare-selected" size={14} />}
          </button>
        })}
      </div>
      {view.action ? <div className="aftercare-waiting">
        <span role="status">等待全部任务完成</span>
        <Button variant="outline" size="sm" disabled={busy} onClick={cancel}>取消完成动作</Button>
      </div> : <p role="status" className="aftercare-outcome" data-warning={view.outcome === 'failed'}>
        {!view.outcome && '未设置完成动作'}
        {view.outcome === 'cancelled' && '已取消完成动作'}
        {view.outcome === 'interrupted' && '任务状态变化、解压失败或倒计时不可见，已取消完成动作。'}
        {view.outcome === 'running' && '正在执行完成动作…'}
        {view.outcome === 'submitted' && '已提交完成动作'}
        {view.outcome === 'failed' && '操作失败，请检查系统支持和权限。'}
      </p>}
    </section>
    {pending && <Confirm title="授权本次完成动作" submit="仅授权这一次" danger
      description="请先保存工作。全部下载完成后将自动倒计时 30 秒，若不取消，将执行以下操作："
      onCancel={() => setPending(undefined)} onConfirm={() => { void arm(pending, true); setPending(undefined) }}>
      <strong><ActionName action={pending} /></strong>
      {pending === 'hibernate' && <div>需要系统支持休眠；macOS 将进入睡眠。</div>}
      {pending === 'shutdown' && <div>关机会影响其他应用，未保存的内容可能丢失。</div>}
      <div>退出或重新启动 DownPlus 后授权失效。</div>
    </Confirm>}
  </div>
}

// Keep the cancel control available on every page, above other dialogs. A
// hidden window or an unmounted notice cannot acknowledge a visible timer.
export function AftercareNotice() {
  const action = useAftercare(state => state.view?.action)
  const deadline = useAftercare(state => state.view?.deadline ?? 0)
  const busy = useAftercare(state => state.busy)
  const [now, setNow] = useState(Date.now)
  useEffect(() => { void refresh() }, [])
  useEffect(() => {
    if (!action) return
    const update = () => {
      if (deadline) setNow(Date.now())
      void refresh(document.hidden ? 0 : deadline)
    }
    const visibilityChanged = () => {
      if (deadline && document.hidden) void cancel()
      else update()
    }
    if (deadline) update()
    const timer = window.setInterval(update, 1000)
    document.addEventListener('visibilitychange', visibilityChanged)
    return () => {
      window.clearInterval(timer)
      document.removeEventListener('visibilitychange', visibilityChanged)
    }
  }, [action, deadline])
  if (!action || !deadline) return null
  const seconds = Math.min(30, Math.max(0, Math.ceil((deadline - now) / 1000)))
  return <Dialog.Root open onOpenChange={open => { if (!open) void cancel() }}>
    <Dialog.Portal>
      <Dialog.Overlay className="dialog-overlay aftercare-scrim" />
      <Dialog.Content className="dialog aftercare-countdown" onKeyDown={event => event.stopPropagation()}>
        <div className="dialog-header flex items-center gap-2.5">
          <TriangleAlert size={18} className="text-warning" />
          <Dialog.Title>全部下载已完成</Dialog.Title>
        </div>
        <div className="dialog-body">
          <div className="aftercare-dial" aria-hidden="true">
            <svg viewBox="0 0 76 76" fill="none" strokeWidth="4">
              <circle cx="38" cy="38" r="34" stroke="var(--rule)" />
              <circle cx="38" cy="38" r="34" stroke="currentColor" strokeLinecap="round" pathLength="30" strokeDasharray={`${seconds} 30`} />
            </svg>
            <strong>{seconds}</strong>
          </div>
          <div>
            <Dialog.Description>将在 {seconds} 秒后执行</Dialog.Description>
            <h3><ActionName action={action} /></h3>
          </div>
        </div>
        <RequestError />
        <div className="dialog-footer"><Button className="w-full" disabled={busy} onClick={cancel}>取消完成动作</Button></div>
      </Dialog.Content>
    </Dialog.Portal>
  </Dialog.Root>
}
