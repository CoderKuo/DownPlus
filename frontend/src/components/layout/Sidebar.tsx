import { useLayoutEffect, useState } from 'react'
import { Fragment } from 'react'
import { SlidersHorizontal } from 'lucide-react'
import { showPanel, useDesktop, type NavKey } from '@/app/desktop'
import { t } from '@/i18n'
import { useShallow } from 'zustand/react/shallow'
import { ArrowDownToLine, ArrowUpFromLine, Ban, ChevronDown, CircleAlert, CircleCheck, CirclePause, Clock3,
  Cloud, File, FileArchive, FileAudio, FileImage, FileText, Film, FolderOpen, Layers, Monitor,
  Moon, Plus, Puzzle, Rss, Wrench, Settings, Star, Sun, Trash2, TriangleAlert, type LucideIcon } from 'lucide-react'
import { Button } from '@/components/ui/button'
import { useSelectionMark } from '@/components/ui/selection-mark'
import { emptyMark } from '@/features/personal/library'
import { connectOrganizer, setPersonalFilter, useFavoriteCount, useOrganizer } from '@/features/personal/library-store'
import { type Filter, filters, categories, taskFilters } from '@/lib/tasks'
import { useTaskStore } from '@/stores/tasks'
import { newTask, setView, useView, type Page } from '@/stores/view'

const icons: Record<Filter, LucideIcon> = {
  all: Layers, downloading: ArrowDownToLine, queued: Clock3, paused: CirclePause,
  needs_action: TriangleAlert, failed: CircleAlert, completed: CircleCheck, seeding: ArrowUpFromLine,
  cancelled: Ban, trash: Trash2, video: Film, audio: FileAudio, image: FileImage,
  archive: FileArchive, document: FileText, other: File,
}
const themes = [
  { id: 'light', label: '浅色', Icon: Sun }, { id: 'dark', label: '深色', Icon: Moon },
  { id: 'system', label: '跟随系统', Icon: Monitor },
]

function ThemeSwitch({ collapsed }: { collapsed: boolean }) {
  const mark = useSelectionMark('plate')
  const [theme, setTheme] = useState(() => {
    try {
      const value = localStorage.getItem('theme')
      if (value === 'dark' || value === 'light') return value
    } catch { /* 存储不可用时使用系统主题。 */ }
    return 'system'
  })
  useLayoutEffect(() => {
    const media = matchMedia('(prefers-color-scheme: dark)')
    const update = () => {
      document.documentElement.dataset.theme = theme === 'system' ? (media.matches ? 'dark' : 'light') : theme
    }
    update()
    media.addEventListener('change', update)
    try { localStorage.setItem('theme', theme) } catch { /* 仍可在本次会话切换主题。 */ }
    return () => media.removeEventListener('change', update)
  }, [theme])
  return <div className="theme-switch segmented" role="group" aria-label="主题">
    {themes.map(({ id, label, Icon }) => <button key={id} type="button" title={label} aria-label={label}
      aria-pressed={id === theme} onClick={() => setTheme(id)}>
      {mark(id === theme)}<Icon size={15} />{!collapsed && (id === 'system' ? '系统' : label)}
    </button>)}
  </div>
}

export function Sidebar({ collapsed }: { collapsed: boolean }) {
  const filter = useView(state => state.filter)
  const page = useView(state => state.page)
  const [expanded, setExpanded] = useState(false)
  const { hidden, pinned, order, keys } = useDesktop(state => state.prefs)
  const counts = useTaskStore(useShallow(state => state.summary.counts))
  const ready = useTaskStore(state => state.sequence >= 0)
  const favorites = useFavoriteCount()
  const onlyFavorites = useOrganizer(state => state.filter.favorite)
  const showFavorites = page === 'tasks' && filter === 'all' && onlyFavorites
  useLayoutEffect(connectOrganizer, [])

  function filterButton(key: Filter) {
    const Icon = icons[key]
    return <button type="button" key={key} className={`nav-item nav-${key}`}
      aria-current={page === 'tasks' && filter === key && !showFavorites ? 'page' : undefined} aria-label={filters[key]}
      title={collapsed ? `${filters[key]} ${ready ? counts[key] : ''}` : undefined}
      onClick={() => {
        if (key === 'all') setPersonalFilter(emptyMark)
        setView({ page: 'tasks', filter: key, detail: null, menu: null })
      }}>
      <Icon size={17} />
      {!collapsed && <>{filters[key]}<span>{ready ? counts[key] : '—'}</span></>}
    </button>
  }
  function pageButton(key: Page, label: string, Icon: LucideIcon) {
    return <button type="button" className="nav-item" title={collapsed ? label : undefined} aria-label={label}
      aria-current={page === key ? 'page' : undefined} onClick={() => setView({ page: key, detail: null, menu: null })}>
      <Icon size={17} />{!collapsed && label}
    </button>
  }
  function entry(key: NavKey) {
    switch (key) {
      case 'tasks': return null
      case 'toolbox': return pageButton(key, t('工具箱'), Wrench)
      case 'subscriptions': return pageButton(key, t('订阅管理'), Rss)
      case 'plugins': return pageButton(key, t('插件中心'), Puzzle)
      case 'cloud': return pageButton(key, t('云服务'), Cloud)
      case 'settings': return pageButton(key, t('设置'), Settings)
      case 'favorites': return (
        <button type="button" className="nav-item nav-favorites" aria-current={showFavorites ? 'page' : undefined}
          aria-label="收藏夹" title={collapsed ? `收藏夹 ${ready ? favorites : ''}` : undefined} onClick={() => {
            setPersonalFilter({ ...emptyMark, favorite: true })
            setView({ page: 'tasks', filter: 'all', query: '', detail: null, menu: null })
          }}>
          <Star size={17} fill={showFavorites ? 'currentColor' : 'none'} />
          {!collapsed && <>收藏夹<span>{ready ? favorites : '—'}</span></>}
        </button>)
      case 'categories': return <>
        <button type="button" className="nav-item category-toggle" aria-controls="resource-categories" aria-expanded={expanded} aria-label="资源分类"
          title={collapsed ? '资源分类' : undefined} onClick={() => setExpanded(!expanded)}>
          <FolderOpen size={17} />{!collapsed && <>资源分类<ChevronDown className="ml-auto" size={14} /></>}
        </button>
        <div id="resource-categories" className="category-items" inert={!expanded}>
          <div>{(Object.keys(categories) as Filter[]).map(filterButton)}</div>
        </div>
      </>
      default: return filterButton(key)
    }
  }
  const visible = order.filter(key => !hidden.includes(key))
  const regular = visible.filter(key => !pinned.includes(key))
  const custom = regular.some((key, i) => {
    const group = (item: NavKey) => item in taskFilters || item === 'categories' || item === 'favorites' ? 0 : item === 'trash' || item === 'settings' ? 2 : 1
    return i > 0 && group(key) < group(regular[i - 1]!)
  })
  const list = (items: NavKey[]) => items.map(key => <Fragment key={key}>{entry(key)}</Fragment>)
  const other = regular.filter(key => ['toolbox', 'subscriptions', 'plugins', 'cloud'].includes(key))
  return <aside className="sidebar flex flex-col">
    <Button className="create-button" onClick={newTask} title={keys.create} aria-label="新建任务">
      <Plus size={18} />{!collapsed && <><span>新建任务</span><kbd>{keys.create.replaceAll('+', ' ')}</kbd></>}
    </Button>
    <nav aria-label="下载管理" className="min-h-0 flex-1 overflow-y-auto">
      {!collapsed && <h2 className="desk-sidebar-title">下载管理<button type="button" aria-label="自定义侧栏" title="自定义侧栏" onClick={() => showPanel('navigation')}><SlidersHorizontal size={13} /></button></h2>}
      {!!pinned.length && <div className="desk-pins">{list(visible.filter(key => pinned.includes(key)))}</div>}
      {custom ? list(regular) : <>
        {list(regular.filter(key => key in taskFilters || key === 'categories' || key === 'favorites'))}
        {!!other.length && <div className="nav-section">
          {!collapsed && <h2>扩展功能</h2>}
          {list(other)}
        </div>}
        <div className="nav-section">{list(regular.filter(key => key === 'trash' || key === 'settings'))}</div>
      </>}
    </nav>
    <ThemeSwitch collapsed={collapsed} />
  </aside>
}
