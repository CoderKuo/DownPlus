import { PictureInPicture2 } from 'lucide-react'
import { floating, type FloatingStyle } from './compact'

type Changes = Partial<Pick<FloatingStyle, 'opacity' | 'snap' | 'clickThrough'>>
const key = 'downplus.floating.v1'

// Only non-locking preferences survive a panel close. In particular, never
// restore click-through, even if storage was edited or the app crashed.
export function preferences(style: FloatingStyle): Changes {
  try {
    const raw = JSON.parse(localStorage.getItem(key) ?? 'null')
    const changes: Changes = {}
    if (style.canOpacity && Number.isInteger(raw?.opacity) && raw.opacity >= 40 && raw.opacity <= 100 && raw.opacity % 5 === 0) {
      changes.opacity = raw.opacity
    }
    if (style.canSnap && typeof raw?.snap === 'boolean') changes.snap = raw.snap
    return changes
  } catch { return {} }
}

// Serialize native changes and coalesce the slider while an IPC call is in
// flight. Old polls must not undo a successful save or a main-window recovery.
export function styleEditor(display: (style: FloatingStyle) => void, failed: () => void) {
  let current: FloatingStyle | undefined
  let queued: Changes | undefined
  let saving = false

  function preview(saved: FloatingStyle) {
    display({ ...saved, opacity: queued?.opacity ?? saved.opacity })
  }

  function sync(next: FloatingStyle) {
    if (current && current.revision >= next.revision) return
    const first = !current
    current = next
    display(next)
    if (first && !next.clickThrough) void change(preferences(next))
  }

  async function change(patch: Changes) {
    if (!current || current.clickThrough) return
    queued = { ...queued, ...patch }
    if (queued.opacity !== undefined) display({ ...current, opacity: queued.opacity })
    if (saving) return
    saving = true
    try {
      while (queued && !current.clickThrough) {
        const next: FloatingStyle = { ...current, ...queued }
        queued = undefined
        if (next.opacity === current.opacity && next.snap === current.snap && next.clickThrough === current.clickThrough) continue
        const saved = await floating.configure(next)
        if (saved.revision < current.revision) break
        current = saved
        preview(saved)
        if (saved.canOpacity || saved.canSnap) {
          try { localStorage.setItem(key, JSON.stringify({ opacity: saved.opacity, snap: saved.snap })) }
          catch { /* native settings remain active in this session */ }
        }
      }
    } catch {
      display(current)
      failed()
    } finally {
      queued = undefined
      saving = false
    }
  }
  return { sync, change }
}

export function FloatingSettings({ style, change }: { style?: FloatingStyle; change: (value: Changes) => void }) {
  const opacity = style?.opacity ?? 100
  return <section className="floating-settings" aria-label="悬浮窗设置">
    <label className="floating-opacity">
      <span>不透明度</span>
      <input type="range" min={40} max={100} step={5} aria-label="不透明度" aria-valuetext={`${opacity}%`}
        value={opacity} disabled={!style?.canOpacity} onChange={e => change({ opacity: e.currentTarget.valueAsNumber })} />
      <b>{opacity}%</b>
    </label>
    <div className="floating-switches">
      <label title="拖到屏幕边缘松手即可吸附">
        <input type="checkbox" role="switch" checked={style?.snap ?? false}
          disabled={!style?.canSnap} onChange={e => change({ snap: e.currentTarget.checked })} />
        自动吸附
      </label>
      <label>
        <input type="checkbox" role="switch" checked={style?.clickThrough ?? false}
          aria-describedby={style?.canClickThrough ? 'floating-recovery' : undefined}
          disabled={!style?.canClickThrough} onChange={e => change({ clickThrough: e.currentTarget.checked })} />
        鼠标穿透
      </label>
    </div>
    {!style?.canOpacity || !style.canSnap || !style.canClickThrough
      ? <p>当前平台不支持灰色选项</p> : null}
    {style?.canClickThrough && <p id="floating-recovery">点击主窗的<PictureInPicture2 size={14} />关闭鼠标穿透</p>}
  </section>
}
