import { useEffect, useLayoutEffect, useState, type DragEvent } from 'react'
import { Window } from '@wailsio/runtime'
import { ArrowDown, ArrowUp, AppWindow, Link2, MousePointer2Off, PictureInPicture2, Pin, PinOff, SlidersHorizontal, X } from 'lucide-react'
import { AppMark } from '@/components/ui/AppMark'
import { IconButton } from '@/components/ui/button'
import { setLocale } from '@/i18n'
import { formatBytes } from '@/lib/utils'
import { droppedLinks, floating, percentOf, watchFloating, type FloatingStyle, type FloatingSummary } from './compact'
import { FloatingSettings, styleEditor } from './FloatingSettings'
import { SpeedCurve, recordRate, type RatePoint } from './SpeedCurve'

// A separate WebView must not mount the main sidebar (which writes preferences)
// or the task connection. Read the shared preference and follow system changes.
function followTheme() {
  const media = matchMedia('(prefers-color-scheme: dark)')
  function update() {
    let theme
    try { theme = localStorage.getItem('theme') } catch { /* system fallback */ }
    document.documentElement.dataset.theme = theme === 'dark' || theme === 'light' ? theme : media.matches ? 'dark' : 'light'
  }
  update()
  media.addEventListener('change', update)
  window.addEventListener('storage', update)
  return () => {
    media.removeEventListener('change', update)
    window.removeEventListener('storage', update)
  }
}

export function Meters({ summary, history = [], clickThrough = false }: {
  summary: FloatingSummary; history?: RatePoint[]; clickThrough?: boolean
}) {
  const pct = percentOf(summary)
  const size = `${formatBytes(summary.downloaded)} / ${formatBytes(summary.total)}`
  return <>
    <div className="floating-rates">
      <strong title="下载速度"><ArrowDown size={17} />{formatBytes(summary.speed)}/s</strong>
      <strong title="上传速度"><ArrowUp size={15} />{formatBytes(summary.upload)}/s</strong>
    </div>
    <SpeedCurve history={history} />
    {summary.active > 0 ? <div className="floating-progress" data-group="downloading">
      <div className="flex items-center justify-between gap-2">
        <span className="truncate" title={size}>{size}</span>
        <b>{pct === null ? '—' : `${pct}%`}</b>
      </div>
      <div role="progressbar" aria-label="活动下载总进度" className="track" aria-valuenow={pct ?? undefined}
        aria-valuetext={pct === null ? size : `${pct}% · ${size}`}>
        {pct === null ? <div className="indeterminate" /> : <div style={{ width: `${pct}%` }} />}
      </div>
    </div> : <div className="floating-hint">{clickThrough
      ? <><MousePointer2Off size={14} />鼠标穿透中</>
      : <><Link2 size={14} />拖入链接，在主窗确认</>}</div>}
  </>
}

export function FloatingWindow() {
  const [summary, setSummary] = useState<FloatingSummary | null>()
  const [pinned, setPinned] = useState(true)
  const [pinning, setPinning] = useState(false)
  const [dragging, setDragging] = useState(false)
  const [feedback, setFeedback] = useState<'invalid' | 'sent' | 'error' | null>(null)
  const [history, setHistory] = useState<RatePoint[]>([])
  const [settings, setSettings] = useState(false)
  const [style, setStyle] = useState<FloatingStyle>()
  const [editor] = useState(() => styleEditor(next => {
    setStyle(next)
    if (next.clickThrough) setSettings(false)
  }, () => setFeedback('error')))
  const clickThrough = !!style?.clickThrough
  useLayoutEffect(followTheme, [])
  useEffect(() => watchFloating(value => {
    if (value) {
      setLocale(value.locale)
      const now = performance.now()
      setHistory(previous => recordRate(previous, value, now))
      if (value.style) editor.sync(value.style)
    }
    setSummary(value)
  }), [editor])
  useEffect(() => {
    if (!feedback) return
    const timer = setTimeout(() => setFeedback(null), 3500)
    return () => clearTimeout(timer)
  }, [feedback])

  async function pin() {
    setPinning(true)
    try {
      await Window.SetAlwaysOnTop(!pinned)
      setPinned(!pinned)
      setFeedback(null)
    } catch { setFeedback('error') }
    finally { setPinning(false) }
  }
  async function drop(event: DragEvent) {
    event.preventDefault()
    setDragging(false)
    const links = droppedLinks(event.dataTransfer)
    if (!links) {
      setFeedback('invalid')
      return
    }
    try {
      await floating.prefill(links)
      setFeedback('sent')
    } catch { setFeedback('error') }
  }
  return <main className="floating-window" aria-label="桌面悬浮窗" data-pass={clickThrough}
    title={clickThrough || settings ? undefined : '拖入链接，在主窗确认'}
    onKeyDown={event => { if (event.key === 'Escape') setSettings(false) }}
    onDragOver={event => {
      event.preventDefault()
      const { types, effectAllowed } = event.dataTransfer
      const supported = !types.includes('Files') && (types.includes('text/uri-list') || types.includes('text/plain'))
      event.dataTransfer.dropEffect = !supported ? 'none' : effectAllowed === 'link' || effectAllowed === 'linkMove' ? 'link' : 'copy'
      setDragging(supported)
    }}
    onDragLeave={event => {
      if (!(event.relatedTarget instanceof Node) || !event.currentTarget.contains(event.relatedTarget)) setDragging(false)
    }} onDrop={drop}>
    <header className="flex items-center">
      <AppMark size={18} />
      <strong>Down<b>+</b></strong>
      {!clickThrough && summary && <span className="flex items-center gap-2">
        <span>活动 {summary.active + summary.seeding}</span>
        {summary.seeding > 0 && <span>做种 {summary.seeding}</span>}
      </span>}
      {clickThrough ? <div className="floating-recovery" role="status">
        <MousePointer2Off size={15} aria-label="鼠标穿透中" />点击主窗的<PictureInPicture2 size={15} />恢复操作
      </div> : <div className="ml-auto flex">
        <IconButton label="悬浮窗设置" size="xs" aria-expanded={settings} onClick={() => {
          setFeedback(null)
          setSettings(open => !open)
        }}><SlidersHorizontal size={15} /></IconButton>
        <IconButton label="悬浮窗置顶" size="xs" aria-pressed={pinned} disabled={pinning} onClick={pin}>
          {pinned ? <Pin size={15} /> : <PinOff size={15} />}
        </IconButton>
        <IconButton label="返回主窗" size="xs" onClick={() => void floating.showMain().catch(() => setFeedback('error'))}>
          <AppWindow size={16} />
        </IconButton>
        <IconButton label="关闭悬浮窗" size="xs" onClick={() => void Window.Close().catch(() => setFeedback('error'))}>
          <X size={16} />
        </IconButton>
      </div>}
    </header>
    {settings ? <FloatingSettings style={style} change={editor.change} />
      : summary ? <Meters summary={summary} history={history} clickThrough={clickThrough} />
      : <div className="floating-hint" role="status">{summary === null ? '同步中断，正在重试…' : '同步中'}</div>}
    {(dragging || feedback) && <div className="floating-message" role="status" data-invalid={!dragging && feedback !== 'sent'}>
      {dragging ? '拖入链接，在主窗确认' : feedback === 'sent' ? '已发送，请在主窗确认' : feedback === 'invalid'
        ? '请拖入有效的下载链接' : '操作失败，请稍后重试。'}
    </div>}
  </main>
}
