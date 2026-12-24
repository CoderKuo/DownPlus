import { useEffect, useRef } from 'react'
import { Bell, Command, PanelsTopLeft } from 'lucide-react'
import { actions, go, savePreferences, shortcut as chord, showPanel, useDesktop } from '@/app/desktop'
import { Minus, PanelLeftClose, PanelLeftOpen, Search, Square, X } from 'lucide-react'
import { AppMark } from '@/components/ui/AppMark'
import { IconButton } from '@/components/ui/button'
import { CompactControls, MiniFilter } from '@/features/compact/Controls'
import { useMiniMode } from '@/features/compact/mini'
import { newTask, notify, setView, useView } from '@/stores/view'
import { desktop } from '@/services/desktop'
import { errorText } from '@/lib/utils'

function Brand() {
  return <div className="brand flex items-center gap-2" role="img" aria-label="Down+">
    <AppMark size={29} />
    <span>Down<b>+</b></span>
  </div>
}

function windowAction(action: 'Minimise' | 'ToggleMaximise' | 'Close') {
  void desktop[action]().catch(error => notify(errorText(error), true))
}

export function TitleBar({ collapsed, onToggle }: { collapsed: boolean; onToggle: () => void }) {
  const input = useRef<HTMLInputElement>(null)
  const query = useView(state => state.query)
  const { mini } = useMiniMode()
  const { keys, tabs } = useDesktop(state => state.prefs)
  const unread = useDesktop(state => state.log.some(item => !item.read))
  useEffect(() => {
    function shortcut(event: KeyboardEvent) {
      const view = useView.getState()
      if (view.modal || view.menu || event.defaultPrevented || event.isComposing || document.querySelector('[role=dialog],[role=alertdialog]')) return
      if (event.key === 'Escape') {
        if (document.activeElement === input.current) {
          if (view.query) setView({ query: '' })
          else input.current?.blur()
        } else setView({ detail: null })
        return
      }
      const pressed = chord(event)
      const action = actions.find(key => keys[key] === pressed)
      if (!action || event.repeat) return
      event.preventDefault()
      switch (action) {
        case 'search': input.current?.select(); break
        case 'create': newTask(); break
        case 'command': showPanel('command'); break
        case 'activity': showPanel('activity'); break
        case 'settings': go('settings'); break
        case 'tabs': savePreferences({ tabs: !tabs }); break
        case 'sidebar': onToggle(); break
      }
    }
    window.addEventListener('keydown', shortcut)
    return () => window.removeEventListener('keydown', shortcut)
  }, [keys, tabs, onToggle])

  return <header className="titlebar flex items-center" data-mini={mini} onDoubleClick={event => {
    if (!(event.target as HTMLElement).closest('button, .search, .mini-filter')) windowAction('ToggleMaximise')
  }}>
    <Brand />
    {mini ? <MiniFilter /> : <IconButton label={collapsed ? '展开侧栏' : '折叠侧栏'} onClick={onToggle}>
      {collapsed ? <PanelLeftOpen size={17} /> : <PanelLeftClose size={17} />}
    </IconButton>}
    <div className="search flex items-center gap-2">
      <Search size={15} />
      <input aria-label="搜索任务" placeholder="搜索文件名或下载地址" ref={input} value={query}
        onChange={event => setView({ page: 'tasks', query: event.target.value, detail: null })} />
      {query ? <IconButton label="清空搜索" size="xs" onClick={() => { setView({ query: '' }); input.current?.focus() }}><X size={14} /></IconButton> : <kbd>{keys.search.replaceAll('+', ' ')}</kbd>}
    </div>
    {!mini && <div className="desk-actions">
      <IconButton size="xs" label="命令面板" title={keys.command} onClick={() => showPanel('command')}><Command size={16} /></IconButton>
      <IconButton size="xs" label="多标签页" aria-pressed={tabs} onClick={() => savePreferences({ tabs: !tabs })}><PanelsTopLeft size={16} /></IconButton>
      <IconButton size="xs" label="通知中心" data-unread={unread} onClick={() => showPanel('activity')}><Bell size={16} /></IconButton>
    </div>}
    <CompactControls />
    <div className="window-buttons flex">
      <IconButton label="最小化" onClick={() => windowAction('Minimise')}><Minus size={15} /></IconButton>
      <IconButton label="最大化或还原" onClick={() => windowAction('ToggleMaximise')}><Square size={12} /></IconButton>
      <IconButton label="关闭窗口" onClick={() => windowAction('Close')}><X size={16} /></IconButton>
    </div>
  </header>
}
