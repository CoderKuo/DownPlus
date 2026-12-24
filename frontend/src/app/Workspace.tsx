import { Activity, useEffect, useLayoutEffect, useState, type ReactNode } from 'react'
import { Columns2, Plus, X } from 'lucide-react'
import { Center } from '@/features/centers/Center'
import { useMiniMode } from '@/features/compact/mini'
import { IconButton } from '@/components/ui/button'
import { t } from '@/i18n'
import { filters } from '@/lib/tasks'
import { useView, type Page } from '@/stores/view'
import { go, showPanel, useDesktop, type NavKey } from './desktop'

export function caption(key: NavKey) {
  switch (key) {
    case 'tasks': return t('下载管理')
    case 'settings': return t('设置')
    case 'cloud': return t('云服务')
    case 'toolbox': return t('工具箱')
    case 'subscriptions': return t('订阅管理')
    case 'plugins': return t('插件中心')
    case 'favorites': return t('收藏夹')
    case 'categories': return t('资源分类')
    default: return filters[key]
  }
}

export function Workspace({ children }: { children: ReactNode }) {
  const active = useView(state => state.page)
  const enabled = useDesktop(state => state.prefs.tabs)
  const { mini } = useMiniMode()
  const [open, setOpen] = useState<Page[]>(['tasks'])
  const pages = !enabled ? [active] : open.includes(active) ? open : [...open, active]
  useLayoutEffect(() => {
    if (!enabled) setOpen(['tasks'])
    else if (!open.includes(active)) setOpen([...open, active])
  }, [enabled, active])
  useEffect(() => {
    if (!enabled || mini) return
    function cycle(e: KeyboardEvent) {
      if (!e.ctrlKey || e.key !== 'Tab' || e.defaultPrevented || document.querySelector('[role=dialog]')) return
      e.preventDefault()
      go(pages[(pages.indexOf(active) + (e.shiftKey ? -1 : 1) + pages.length) % pages.length]!)
    }
    window.addEventListener('keydown', cycle)
    return () => window.removeEventListener('keydown', cycle)
  }, [active, pages, enabled, mini])
  return <>
    {enabled && !mini && <div className="desk-tabs" role="group" aria-label="工作区标签页">
      <Columns2 size={14} />
      {pages.map((page, i) => <div key={page} data-active={active === page}>
        <button type="button" aria-pressed={active === page} onClick={() => go(page)}>{caption(page)}</button>
        {page !== 'tasks' && <IconButton size="xs" label={t('关闭标签页 {0}', caption(page))} onClick={() => {
          if (active === page) go(pages[i - 1] ?? 'tasks')
          setOpen(pages.filter(item => item !== page))
        }}><X size={12} /></IconButton>}
      </div>)}
      <IconButton size="xs" label="打开页面" onClick={() => showPanel('command')}><Plus size={15} /></IconButton>
    </div>}
    {pages.map(page => <Activity key={page} mode={active === page ? 'visible' : 'hidden'}>
      {page === 'tasks' ? children : <Center page={page} />}
    </Activity>)}
  </>
}
