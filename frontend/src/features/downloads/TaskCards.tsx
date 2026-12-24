import { useEffect, useLayoutEffect, useRef, useState, type PointerEvent } from 'react'
import { useVirtualizer } from '@tanstack/react-virtual'
import { Images } from 'lucide-react'
import { clearSelection, setView, useView } from '@/stores/view'
import { useTaskStore } from '@/stores/tasks'
import { SelectAll } from './SelectionBar'
import { TaskRow } from './TaskRow'
import { cardBox, cardLayout, cardsInBox, gap, saveCards, thumbnail, useCards, type Point } from './cards'
import './cards.css'

export function CardControls({ ids }: { ids: string[] }) {
  const size = useCards(state => state.size)
  return <div className="card-controls">
    {!!ids.length && <label><SelectAll ids={ids} />全选</label>}
    <span className="card-hint truncate">拖动框选，按住 Ctrl 可追加选择</span>
    <label className="ml-auto"><Images size={15} aria-hidden /><span>缩略图大小</span>
      <input type="range" aria-label="缩略图大小" min={thumbnail.min} max={thumbnail.max} step={thumbnail.step}
        value={size} onChange={event => saveCards({ size: event.currentTarget.valueAsNumber })} />
      <span className="tabular-nums">{size} px</span>
    </label>
  </div>
}

interface Marquee {
  id: number
  origin: Point
  pointer: Point
  additive: boolean
  box?: ReturnType<typeof cardBox>
}

export function TaskCards({ ids, queued, onEdit }: { ids: string[]; queued: boolean; onEdit: (id: string) => void }) {
  const scroll = useRef<HTMLDivElement>(null)
  const surface = useRef<HTMLDivElement>(null)
  const drag = useRef<string | null>(null)
  const hasQueue = useTaskStore(state => queued && state.queue.length > 0)
  const [width, setWidth] = useState(0)
  const size = useCards(state => state.size)
  const grid = cardLayout(width, size)
  const { columns, stride, row } = grid
  const virtual = useVirtualizer({
    count: width ? Math.ceil(ids.length / columns) : 0, getScrollElement: () => scroll.current,
    estimateSize: () => row, overscan: 2,
  })
  useLayoutEffect(() => {
    const node = surface.current!
    const measure = () => setWidth(node.clientWidth)
    measure()
    const observer = new ResizeObserver(measure)
    observer.observe(node)
    return () => observer.disconnect()
  }, [])
  // Keep the first visible task in view when the window, detail panel or slider changes the grid.
  const first = useRef(0)
  useLayoutEffect(() => {
    if (!width) return
    virtual.measure()
    scroll.current!.scrollTop = Math.floor(first.current / columns) * row
  }, [columns, row, virtual, !!width])

  const gesture = useRef<Marquee | null>(null)
  const frame = useRef(0)
  const [box, setBox] = useState<Marquee['box']>()
  function cancel() {
    gesture.current = null
    cancelAnimationFrame(frame.current)
    setBox(undefined)
  }
  useEffect(() => {
    function escape(event: KeyboardEvent) {
      if (event.key !== 'Escape' || !gesture.current) return
      event.preventDefault()
      cancel()
    }
    window.addEventListener('keydown', escape, true)
    window.addEventListener('blur', cancel)
    return () => {
      window.removeEventListener('keydown', escape, true)
      window.removeEventListener('blur', cancel)
      cancelAnimationFrame(frame.current)
    }
  }, [])
  function point(pointer: Point) {
    const bounds = surface.current!.getBoundingClientRect()
    return { x: Math.max(0, Math.min(bounds.width, pointer.x - bounds.left)),
      y: Math.max(0, Math.min(bounds.height, pointer.y - bounds.top)) }
  }
  function start(event: PointerEvent) {
    if (!event.isPrimary || event.button !== 0 || event.pointerType === 'touch' || useView.getState().batchBusy ||
      (event.target as Element).closest('button:not(.task-file),input,.selection-cell,.row-actions,.personal-tools')) return
    const pointer = { x: event.clientX, y: event.clientY }
    gesture.current = { id: event.pointerId, origin: point(pointer), pointer,
      additive: event.ctrlKey || event.metaKey || event.shiftKey }
  }
  function paint() {
    const session = gesture.current
    if (!session) return
    const node = scroll.current!
    const { top, bottom } = node.getBoundingClientRect()
    const y = session.pointer.y
    const edge = y < top + 24 ? y - top - 24 : Math.max(0, y - bottom + 24)
    const before = node.scrollTop
    node.scrollTop += Math.max(-25, Math.min(25, edge / 2))
    session.box = cardBox(session.origin, point(session.pointer))
    setBox(session.box)
    if (before !== node.scrollTop) frame.current = requestAnimationFrame(paint)
  }
  function move(event: PointerEvent) {
    const session = gesture.current
    if (session?.id !== event.pointerId || !(event.buttons & 1)) return
    if (!session.box) {
      if (Math.hypot(event.clientX - session.pointer.x, event.clientY - session.pointer.y) < 4) return
      event.currentTarget.setPointerCapture(event.pointerId)
    }
    session.pointer = { x: event.clientX, y: event.clientY }
    cancelAnimationFrame(frame.current)
    paint()
  }
  function finish(event: PointerEvent) {
    const session = gesture.current
    if (session?.id !== event.pointerId) return
    cancel()
    const view = useView.getState()
    if (view.batchBusy) return
    if (session.box) {
      const selected = cardsInBox(ids, grid, session.box, session.additive ? view.selected : undefined)
      setView({ selected, anchor: selected.values().next().value ?? null, detail: null })
    } else if (!session.additive && !(event.target as Element).closest('.task-card')) clearSelection()
  }

  return <div className="task-scroller card-scroller min-h-0 flex-1 overflow-auto" ref={scroll}
    onScroll={event => { first.current = Math.floor(event.currentTarget.scrollTop / row) * columns }}>
    <div ref={surface} role="list" aria-label="任务列表" className="card-surface" data-columns={columns}
      style={{ height: virtual.getTotalSize() + gap }} onPointerDown={start} onPointerMove={move}
      onPointerUp={finish} onPointerCancel={cancel} onLostPointerCapture={cancel}
      onPointerLeave={() => { if (!gesture.current?.box) cancel() }}>
      {virtual.getVirtualItems().flatMap(item => {
        const start = item.index * columns
        return ids.slice(start, start + columns).map((id, col) => {
          const left = gap + col * stride, top = item.start + gap
          const inside = box && left < box.left + box.width && left + stride - gap > box.left &&
            top < box.top + box.height && top + row - gap > box.top
          return <div key={id} role="listitem" aria-posinset={start + col + 1} aria-setsize={ids.length}
            className="absolute top-0" style={{ width: stride - gap, height: row - gap, left, transform: `translateY(${top}px)` }}>
            <TaskRow id={id} ids={ids} onEdit={onEdit} drag={hasQueue ? drag : undefined} card
              previewSelected={inside ? true : box && !gesture.current?.additive ? false : undefined} />
          </div>
        })
      })}
      {box && <div className="card-marquee" style={box} aria-hidden />}
    </div>
  </div>
}
