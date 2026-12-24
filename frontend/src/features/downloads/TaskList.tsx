import { PersonalViews } from '../personal/PersonalViews'
import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState, type CSSProperties } from 'react'
import { useVirtualizer } from '@tanstack/react-virtual'
import { ArrowDownWideNarrow, FileDown, FileUp, LayoutGrid, ListFilter, LoaderCircle, Rows2, Rows3 } from 'lucide-react'
import { CardControls, TaskCards } from './TaskCards'
import { saveCards, useCards } from './cards'
import { miniLayout, useMiniMode } from '@/features/compact/mini'
import { Organizer, NoMatches } from '../personal/Organizer'
import { AppliedFilters } from '../personal/TaskMarks'
import { usePersonalFilter } from '../personal/library-store'
import { setCompact, useAppearance } from '../personal/appearance-store'
import '@/styles/personal.css'
import { filters } from '@/lib/tasks'
import { clampWidth, columns, compactColumns, createListSelector, latest, queueOrder, type Order } from '@/lib/tasks-list'
import { Button, IconButton } from '@/components/ui/button'
import { Select } from '@/components/ui/select'
import { useSelectionMark } from '@/components/ui/selection-mark'
import { setView, useView } from '@/stores/view'
import { useTaskStore } from '@/stores/tasks'
import { WorkspaceConfirmation } from '../task-detail/ConfirmTask'
import { EmptyState } from './EmptyState'
import { ColumnHeader, ColumnSettings, useColumnLayout, type Layout } from './TaskColumns'
import { SelectAll, SelectionBar, useSelection } from './SelectionBar'
import { TaskRow } from './TaskRow'
import { QueueGroupsBar, useQueueGroups } from './QueueGroups'

const orders: Record<string, { title: string; order: Order }> = {
  latest: { title: '最新创建', order: latest }, earliest: { title: '最早创建', order: { key: 'created', desc: false } },
  name: { title: '文件名称', order: { key: 'name', desc: false } }, size: { title: '文件大小', order: { key: 'size', desc: true } },
  priority: { title: '优先级', order: { key: 'priority', desc: true } }, queue: { title: '队列顺序', order: queueOrder },
}

function SortControl({ order, onSort }: { order: Order; onSort: (value: Order) => void }) {
  const value = Object.keys(orders).find(key => {
    const { order: target } = orders[key]!
    return order.key === target.key && order.desc === target.desc
  })
  const label = value ? orders[value]!.title : order.key === 'queue' ? '队列顺序' : columns[order.key].title + (order.desc ? '降序' : '升序')
  return <Select variant="compact" className="order" icon={<ArrowDownWideNarrow size={15} aria-hidden />}
    aria-label="任务排序" value={value ?? ''} onValueChange={key => onSort(orders[key]!.order)} options={[
      ...(!value ? [{ value: '', label, disabled: true }] : []),
      ...Object.entries(orders).map(([key, item]) => ({ value: key, label: item.title })),
    ]} />
}

interface RowsProps {
  ids: string[]
  onEdit: (id: string) => void
  order: Order
  onSort: (order: Order) => void
  compact: boolean
  maxWidth: number
  layout: Layout
  setLayout: (layout: Layout) => void
}

function Rows({ ids, compact, maxWidth, layout, setLayout, order, onSort, onEdit }: RowsProps) {
  const scroll = useRef<HTMLDivElement>(null)
  const drag = useRef<string | null>(null)
  const queued = useTaskStore(state => order.key === 'queue' && state.queue.length > 0)
  const getKey = useCallback((index: number) => ids[index]!, [ids])
  const virtual = useVirtualizer({
    count: ids.length, getScrollElement: () => scroll.current, getItemKey: getKey,
    estimateSize: () => compact ? 40 : 64, overscan: 5,
  })
  useEffect(() => { virtual.measure() }, [compact, virtual])
  // Measure the scrollport, not the table: a manual minimum can be wider
  // than the available area, and must not keep it wide after a resize.
  const [available, setAvailable] = useState(0)
  useLayoutEffect(() => {
    if (!compact) return
    const node = scroll.current!
    const measure = () => setAvailable(Math.min(node.clientWidth, maxWidth))
    measure()
    const observer = new ResizeObserver(measure)
    observer.observe(node)
    return () => observer.disconnect()
  }, [compact, maxWidth])
  const grid = useMemo(() => compact ? compactColumns(layout.visible, layout.widths, queued, available) : null,
    [compact, layout, queued, available])
  return <div className="task-scroller min-h-0 flex-1 overflow-auto" ref={scroll} data-queue={queued}>
    <div style={grid?.style}>
      <div className="task-grid task-header">
        <div className="selection-cell"><SelectAll ids={ids} /></div>
        {grid ? grid.tracks.map(({ key, width }) => <ColumnHeader key={key} column={key} order={order} onSort={onSort}
          width={width} setWidth={value => setLayout({ ...layout, widths: { ...layout.widths, [key]: clampWidth(key, value) } })} />)
          : <><span>文件名</span><span>下载进度</span><span>状态</span><span className="task-speed">下载速度</span></>}
        <span className="text-right pr-2">操作</span>
      </div>
      <div role="list" aria-label="任务列表" className="relative" style={{ height: virtual.getTotalSize() }}>
        {virtual.getVirtualItems().map(item => <div role="listitem" key={item.key} className="absolute inset-x-0 top-0"
          aria-posinset={item.index + 1} aria-setsize={ids.length}
          style={{ height: item.size, transform: `translateY(${item.start}px)` }}>
          <TaskRow id={ids[item.index]!} ids={ids} onEdit={onEdit} columns={compact ? layout.visible : undefined} drag={queued ? drag : undefined} />
        </div>)}
      </div>
    </div>
  </div>
}

export function TaskList() {
  const filter = useView(state => state.filter)
  const query = useView(state => state.query.trim().toLowerCase())
  const [preferred, setPreferred] = useState<{ filter: string; order: Order } | null>(null)
  const order = preferred?.filter === filter ? preferred.order : filter === 'queued' ? queueOrder : latest
  const onSort = (order: Order) => setPreferred({ filter, order })
  const mark = useSelectionMark('plate')
  const { mini } = useMiniMode()
  const cardsEnabled = useCards(state => state.enabled)
  const cards = !mini && cardsEnabled
  const density = useAppearance(state => state.compact)
  const compact = !cards && density
  function showRows(dense: boolean) {
    if (cardsEnabled) saveCards({ enabled: false })
    setCompact(dense)
  }
  const [layout, setLayout] = useColumnLayout()
  const ready = useTaskStore(state => state.sequence >= 0)
  const error = useTaskStore(state => state.syncError)
  const [editor, setEditor] = useState<string | null>(null)
  const { filter: personal, include, viewKey } = usePersonalFilter()
  const selector = useMemo(() => createListSelector(filter, query, order, include), [filter, query, order, include])
  const allIds = useTaskStore(selector)
  const showGroups = !mini && filter !== 'trash'
  const queueGroups = useQueueGroups(showGroups)
  const ids = useMemo(() => queueGroups.filterIds(allIds), [allIds, queueGroups.filterIds])
  const selected = useSelection(ids)
  const maxWidth = mini ? 1080 : 1600
  const listKey = `${viewKey}:${filter}:${queueGroups.current?.id ?? ''}:${query}:${order.key}:${order.desc}:${personal.favorite}:${personal.category}:${personal.tags.join(',')}`
  return <section className="tasks flex min-w-0 flex-1 flex-col" data-compact={mini || compact}
    style={{ '--list-width': `${maxWidth}px` } as CSSProperties}>
    <div className="list-toolbar flex items-center gap-2">
      <h1 className="mr-auto flex items-center gap-2">{filter === 'all' && personal.favorite ? '收藏夹' : filters[filter]}
        {ready && <span>{query || include ? `${ids.length} 个结果` : ids.length}</span>}
      </h1>
      {filter !== 'trash' && <Button size="sm" variant="ghost" className="personal-filter" data-active={!!include}
        aria-label="标签与筛选" title="组合筛选" aria-haspopup="dialog" onClick={() => setEditor('')}>
        <ListFilter size={16} /><span>标签与筛选</span>
      </Button>}
      <div className="transfer-actions flex items-center">
        <IconButton label="导入任务" size="xs" disabled={!ready || !!error} aria-haspopup="dialog"
          onClick={() => setView({ modal: { kind: 'Import' } })}><FileUp size={16} /></IconButton>
        <IconButton label="导出任务" size="xs" disabled={!ids.length || !!error || filter === 'trash'} aria-haspopup="dialog"
          onClick={() => setView({ modal: { kind: 'Export', ids: selected.size ? ids.filter(id => selected.has(id)) : ids } })}>
          <FileDown size={16} />
        </IconButton>
      </div>
      {!queueGroups.current && <SortControl order={order} onSort={onSort} />}
      {compact && <ColumnSettings layout={layout} setLayout={setLayout} />}
      <div className="density segmented" role="group" aria-label="列表密度">
        <IconButton label="标准视图" size="xs" aria-pressed={!compact && !cards} onClick={() => showRows(false)}>{mark(!compact && !cards)}<Rows2 size={15} /></IconButton>
        <IconButton label="紧凑视图" size="xs" aria-pressed={compact} onClick={() => showRows(true)}>{mark(compact)}<Rows3 size={15} /></IconButton>
        <IconButton label="卡片视图" size="xs" aria-pressed={cards} onClick={() => saveCards({ enabled: true })}>{mark(cards)}<LayoutGrid size={15} /></IconButton>
      </div>
    </div>
    {showGroups && <PersonalViews />}
    {showGroups && <QueueGroupsBar {...queueGroups} selected={selected} />}
    {include && <AppliedFilters filter={personal} />}
    {cards && <CardControls ids={ids} />}
    {!!selected.size && <SelectionBar ids={ids} trash={filter === 'trash'} />}
    {!ready ? !error && <div role="status" className="m-auto flex items-center gap-2 text-muted"><LoaderCircle className="animate-spin" size={16} />正在获取任务…</div>
      : cards && ids.length ? <TaskCards key={listKey} ids={ids} queued={!queueGroups.current && order.key === 'queue'} onEdit={setEditor} />
      : ids.length ? <Rows key={listKey}
          ids={ids} maxWidth={maxWidth} compact={mini || compact} order={queueGroups.current ? latest : order} onEdit={setEditor}
          onSort={onSort} layout={mini ? miniLayout : layout} setLayout={setLayout} />
      : queueGroups.current ? <div role="status" className="m-auto text-sm text-muted">此分组没有匹配的任务。</div>
        : include ? <NoMatches /> : <EmptyState filtered={filter !== 'all'} searching={!!query} />}
    {editor !== null && <Organizer taskId={editor || undefined} onClose={() => setEditor(null)} />}
    <WorkspaceConfirmation />
  </section>
}
