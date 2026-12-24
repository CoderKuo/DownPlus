import { useEffect, useRef, useState, type MouseEvent } from 'react'
import { ArrowDown, ArrowUp, Columns3 } from 'lucide-react'
import { Button } from '@/components/ui/button'
import { clampWidth, columnKeys, columns, defaultColumns, maxColumnWidth, type Column, type Order, type Widths } from '@/lib/tasks-list'

export interface Layout { visible: Column[]; widths: Widths }
const defaults: Layout = { visible: defaultColumns, widths: {} }
const preference = 'task-columns'

function readLayout(): Layout {
  try {
    const data = JSON.parse(localStorage.getItem(preference) ?? 'null') as Layout | null
    if (!data || !Array.isArray(data.visible)) return defaults
    const visible = columnKeys.filter(key => key === 'name' || data.visible.includes(key))
    const widths: Widths = {}
    for (const key of columnKeys) {
      const width = data.widths?.[key]
      if (typeof width === 'number' && Number.isFinite(width)) widths[key] = clampWidth(key, width)
    }
    return { visible, widths }
  } catch { return defaults }
}

export function useColumnLayout() {
  const [layout, setLayout] = useState(readLayout)
  useEffect(() => {
    const timer = window.setTimeout(() => {
      try { localStorage.setItem(preference, JSON.stringify(layout)) } catch { /* 保留本次会话的列设置。 */ }
    }, 180)
    return () => window.clearTimeout(timer)
  }, [layout])
  return [layout, setLayout] as const
}

export function ColumnSettings({ layout, setLayout }: { layout: Layout; setLayout: (value: Layout) => void }) {
  const ref = useRef<HTMLDetailsElement>(null)
  useEffect(() => {
    function outside(event: Event) {
      if (ref.current && !ref.current.contains(event.target as Node)) ref.current.open = false
    }
    window.addEventListener('pointerdown', outside)
    window.addEventListener('focusin', outside)
    return () => {
      window.removeEventListener('pointerdown', outside)
      window.removeEventListener('focusin', outside)
    }
  }, [])
  return <details className="column-settings" ref={ref} onKeyDown={event => {
    if (event.key === 'Escape') {
      event.stopPropagation()
      event.currentTarget.open = false
      event.currentTarget.querySelector('summary')?.focus()
    }
  }}>
    <summary aria-label="自定义列" title="自定义列"><Columns3 size={16} /></summary>
    <div className="column-picker">
      {columnKeys.map(key => <label key={key}>
        <input type="checkbox" disabled={key === 'name'} checked={layout.visible.includes(key)}
          onChange={event => setLayout({ ...layout, visible: columnKeys.filter(item =>
            item === key ? event.target.checked : layout.visible.includes(item)) })} />{columns[key].title}
      </label>)}
      <Button size="sm" variant="ghost" onClick={() => setLayout(defaults)}>恢复默认列宽与列</Button>
    </div>
  </details>
}

export function ColumnHeader({ column, width, setWidth, order, onSort }: {
  column: Column; width: number; setWidth: (width: number) => void; order: Order; onSort: (order: Order) => void
}) {
  const { title, min } = columns[column]
  const active = order.key === column
  const SortIcon = order.desc ? ArrowDown : ArrowUp
  const drag = useRef({ x: 0, width: 0 })
  function sort(event: MouseEvent) {
    event.stopPropagation()
    onSort({ key: column, desc: active ? !order.desc : column !== 'name' && column !== 'status' })
  }
  return <div className="column-header" data-sorted={active}>
    <button type="button" aria-label={`按${title}排序`} title={active ? (order.desc ? '当前降序' : '当前升序') : title} onClick={sort}>
      {title}{active && <SortIcon size={12} />}
    </button>
    <div className="column-handle" role="separator" tabIndex={0} aria-label={`调整${title}列宽`} aria-orientation="vertical"
      aria-valuemin={min} aria-valuemax={maxColumnWidth} aria-valuenow={width}
      onPointerDown={event => {
        event.currentTarget.setPointerCapture(event.pointerId)
        drag.current = { x: event.clientX, width }
      }}
      onPointerMove={event => {
        if (event.currentTarget.hasPointerCapture(event.pointerId)) setWidth(drag.current.width + event.clientX - drag.current.x)
      }}
      onKeyDown={event => {
        if (event.key !== 'ArrowLeft' && event.key !== 'ArrowRight') return
        event.preventDefault()
        setWidth(width + (event.key === 'ArrowLeft' ? -10 : 10))
      }} />
  </div>
}
