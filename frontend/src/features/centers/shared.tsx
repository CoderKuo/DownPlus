import * as Dialog from '@radix-ui/react-dialog'
import { useCallback, useEffect, useRef, useState, type ReactNode } from 'react'
import { CircleAlert, LoaderCircle, RefreshCw, ShieldCheck, TriangleAlert, type LucideIcon } from 'lucide-react'
import { Button, IconButton } from '@/components/ui/button'
import { errorText } from '@/lib/utils'

export function Toolbar({ title, count, children }: { title: string; count?: number; children?: ReactNode }) {
  return <div className="list-toolbar center-toolbar flex items-center gap-2">
    <h1 id="center-title" className="mr-auto flex items-center gap-2">{title}
      {count !== undefined && <span>{count}</span>}
    </h1>
    {children}
  </div>
}

export function Switch({ label, checked, disabled, onChange }: {
  label: string; checked: boolean; disabled?: boolean; onChange: (next: boolean) => void
}) {
  return <button type="button" className="center-switch" role="switch" aria-label={label}
    aria-checked={checked} disabled={disabled} onClick={() => onChange(!checked)} />
}

export function Failure({ message, retry }: { message: string; retry?: () => void }) {
  if (!message) return null
  return <div role="alert" className="center-error flex items-center gap-2">
    <CircleAlert size={16} /><span>{message}</span>
    {retry && <Button size="sm" variant="outline" className="ml-auto" onClick={retry}>重试</Button>}
  </div>
}

export function Loading() {
  return <div className="center-loading" role="status"><LoaderCircle size={18} className="animate-spin" />正在加载…</div>
}

export function Empty({ Icon, title, children }: { Icon: LucideIcon; title: string; children: ReactNode }) {
  return <div className="empty-state center-empty flex flex-1 flex-col items-center justify-center text-center">
    <svg className="illustration" width="144" height="106" viewBox="0 0 144 106" fill="none" aria-hidden="true">
      <ellipse cx="72" cy="94" rx="48" ry="4" fill="var(--selected)" />
      <g stroke="currentColor" strokeWidth="1.5" strokeLinecap="round">
        <path d="M15 60h6m-3-3v6m90-44h10m-5-5v10m5 46h8m-4-4v8" />
        <circle cx="34" cy="20" r="2" /><circle cx="128" cy="45" r="2" />
        <rect x="30" y="33" width="63" height="53" rx="8" fill="var(--illustration)" transform="rotate(-12 30 33)" />
        <rect x="41" y="28" width="65" height="60" rx="8" fill="var(--selected)" />
        <rect x="41" y="22" width="65" height="60" rx="8" fill="var(--background)" />
        <path d="M41 36h65m-57-7h1m5 0h1m5 0h1" />
      </g>
      <Icon x="59" y="44" size={29} color="var(--brand)" />
    </svg>
    <h2>{title}</h2><p>{children}</p>
  </div>
}

// 与任务弹框使用相同的 Radix 布局，确认内容由当前页面持有，不更改任务弹框状态。
export function Confirm({ title, description, children, submit, danger, busy = false, onCancel, onConfirm }: {
  title: string; description: string; children: ReactNode; submit: string; danger?: boolean; busy?: boolean
  onCancel: () => void; onConfirm: () => void
}) {
  const Icon = danger ? TriangleAlert : ShieldCheck
  const [opener] = useState(() => document.activeElement)
  return <Dialog.Root open onOpenChange={open => { if (!open && !busy) onCancel() }}>
    <Dialog.Portal>
      <Dialog.Overlay className="dialog-overlay" />
      <Dialog.Content className="dialog center-confirm" onPointerDownOutside={e => e.preventDefault()}
        onKeyDown={e => e.stopPropagation()}
        onCloseAutoFocus={e => { e.preventDefault(); if (opener instanceof HTMLElement) opener.focus() }}>
        <div className="dialog-header flex items-center gap-2.5">
          <Icon size={19} className={danger ? 'text-danger' : 'text-brand'} />
          <Dialog.Title>{title}</Dialog.Title>
        </div>
        <div className="dialog-body">
          <Dialog.Description className="description">{description}</Dialog.Description>
          <div className="confirm-file">{children}</div>
        </div>
        <div className="dialog-footer flex justify-end gap-2.5">
          <Button disabled={busy} variant="outline" onClick={onCancel}>取消</Button>
          <Button disabled={busy} variant={danger ? 'danger' : 'default'} onClick={onConfirm}>{submit}</Button>
        </div>
      </Dialog.Content>
    </Dialog.Portal>
  </Dialog.Root>
}

// 切页、StrictMode 重挂载或刷新后，不让旧请求覆盖新的列表。
export function useResource<T>(load: () => Promise<T>) {
  const [data, setData] = useState<T>()
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState('')
  const version = useRef(0)
  const refresh = useCallback(async () => {
    const request = ++version.current
    setLoading(true)
    setError('')
    try {
      const result = await load()
      if (request === version.current) setData(result)
    } catch (e) {
      if (request === version.current) setError(errorText(e))
    } finally {
      if (request === version.current) setLoading(false)
    }
  }, [load])
  useEffect(() => {
    // 开发模式首次挂载会立即清理，无需重复打开桌面服务。
    const mounted = version.current
    queueMicrotask(() => { if (mounted === version.current) void refresh() })
    return () => { ++version.current }
  }, [refresh])
  return { data, loading, error, refresh }
}

export function useCollection<T>(load: () => Promise<T[]>) {
  const { data, loading, error, refresh } = useResource(load)
  const [pending, setPending] = useState(false)
  const [problem, setProblem] = useState('')
  const busy = pending || loading
  async function change(operation: () => Promise<void>) {
    if (busy) return
    setPending(true)
    setProblem('')
    try {
      await operation()
    } catch (e) {
      setProblem(errorText(e))
    } finally {
      // 手动检查失败时，服务端仍可能已记录最近检查时间和错误。
      await refresh()
      setPending(false)
    }
  }
  const reload = () => { setProblem(''); void refresh() }
  const refreshButton = <IconButton label="刷新列表" disabled={busy} onClick={reload}>
    <RefreshCw size={16} className={busy ? 'animate-spin' : ''} />
  </IconButton>
  const status = <>
    <Failure message={error || problem} retry={error ? reload : undefined} />
    {!data && loading && <Loading />}
  </>
  return { items: data ?? [], ready: !!data, busy, change, refreshButton, status }
}
