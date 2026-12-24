import { useLayoutEffect, useRef } from 'react'
import { ChevronDown, PanelRightOpen, Share2 } from 'lucide-react'
import { actionsFor, menuActionsFor } from '@/lib/tasks'
import { useTaskStore } from '@/stores/tasks'
import { setView, useView } from '@/stores/view'
import { act, actions, taskActionLabel } from './actions'

const dismiss = () => setView({ menu: null })

export function TaskMenu() {
  const menu = useView(state => state.menu)
  const busy = useView(state => state.batchBusy || (menu && state.busy[menu.id]))
  const task = useTaskStore(state => menu && state.tasks[menu.id])
  const ref = useRef<HTMLDivElement>(null)
  const choices = task ? menu?.expanded ? menuActionsFor(task) : actionsFor(task) : []
  useLayoutEffect(() => {
    const element = ref.current
    if (!menu || !element) return
    const focus = document.activeElement
    const { width, height } = element.getBoundingClientRect()
    element.style.left = `${Math.max(6, Math.min(menu.x, innerWidth - width - 6))}px`
    element.style.top = `${Math.max(6, Math.min(menu.y, innerHeight - height - 6))}px`
    const items = Array.from(element.querySelectorAll<HTMLButtonElement>('button:enabled'))
    items[0]?.focus({ preventScroll: true })
    function outside(event: PointerEvent) {
      if (!ref.current?.contains(event.target as Node)) dismiss()
    }
    function keys(event: KeyboardEvent) {
      const index = items.indexOf(document.activeElement as HTMLButtonElement)
      switch (event.key) {
        case 'Escape': case 'Tab':
          dismiss()
          if (focus instanceof HTMLElement) focus.focus({ preventScroll: true })
          break
        case 'ArrowUp': items[(index + items.length - 1) % items.length]?.focus(); break
        case 'ArrowDown': items[(index + 1) % items.length]?.focus(); break
        case 'Home': items[0]?.focus(); break
        case 'End': items.at(-1)?.focus(); break
        default: return
      }
      event.preventDefault()
    }
    window.addEventListener('pointerdown', outside)
    window.addEventListener('keydown', keys, true)
    window.addEventListener('blur', dismiss)
    window.addEventListener('resize', dismiss)
    return () => {
      window.removeEventListener('pointerdown', outside)
      window.removeEventListener('keydown', keys, true)
      window.removeEventListener('blur', dismiss)
      window.removeEventListener('resize', dismiss)
    }
  }, [menu, choices.length, busy])
  if (!menu || !task) return null
  return <div className="task-menu" ref={ref} onContextMenu={event => event.preventDefault()}>
    <div role="menu" id="task-options" aria-label="任务操作">
      <button type="button" role="menuitem" onClick={() => setView({ menu: null, detail: task.id })}>
        <PanelRightOpen size={16} />查看详情
      </button>
      <button type="button" role="menuitem" onClick={() => setView({ menu: null, page: 'toolbox', shareRequest: [task.id] })}>
        <Share2 size={16} />生成分享口令
      </button>
      {choices.map(action => {
        const { Icon } = actions[action]
        return <button key={action} type="button" role="menuitem" data-action={action} disabled={!!busy}
          onClick={() => void act(task.id, action)}><Icon size={16} />{taskActionLabel(task, action)}</button>
      })}
    </div>
    {!menu.expanded && <button type="button" className="expand-actions" aria-controls="task-options" onClick={() => setView({ menu: { ...menu, expanded: true } })}>
      <ChevronDown size={16} />展开全部操作
    </button>}
  </div>
}
