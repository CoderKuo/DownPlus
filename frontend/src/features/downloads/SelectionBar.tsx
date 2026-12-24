import { useEffect, useRef } from 'react'
import { FileDown, Share2, TextCursorInput, X } from 'lucide-react'
import { Button, IconButton } from '@/components/ui/button'
import { toggleSelection } from '@/lib/tasks-list'
import { clearSelection, setView, useView, type BatchAction } from '@/stores/view'
import { actions, batchAction } from './actions'

export function selectRow(id: string, ids: string[], shift: boolean) {
  const { selected, anchor, batchBusy } = useView.getState()
  if (batchBusy) return
  const start = shift && anchor && ids.includes(anchor) ? anchor : null
  setView({ selected: toggleSelection(selected, ids, id, start), anchor: start ?? id, detail: null })
}

export function useSelection(ids: string[]) {
  const selected = useView(state => state.selected)
  useEffect(() => {
    const { selected, anchor } = useView.getState()
    if (!selected.size && !anchor) return
    const visible = new Set(ids)
    const next = new Set([...selected].filter(id => visible.has(id)))
    if (next.size !== selected.size || (anchor && !visible.has(anchor))) {
      setView({ selected: next, anchor: anchor && visible.has(anchor) ? anchor : null })
    }
  }, [ids])
  useEffect(() => {
    function keys(event: KeyboardEvent) {
      const view = useView.getState()
      if (event.defaultPrevented || view.modal || view.menu || view.batchBusy || !ids.length ||
        (event.target instanceof Element && event.target.closest('input:not([type=checkbox]),textarea,[role=combobox],[contenteditable=true],.detail,.column-settings'))) return
      if ((event.ctrlKey || event.metaKey) && event.key.toLowerCase() === 'a') {
        event.preventDefault()
        setView({ selected: new Set(ids), anchor: ids[0]!, detail: null })
      } else if (event.key === 'Escape' && view.selected.size) clearSelection()
    }
    window.addEventListener('keydown', keys)
    return () => window.removeEventListener('keydown', keys)
  }, [ids])
  return selected
}

export function SelectAll({ ids }: { ids: string[] }) {
  const count = useView(state => state.selected.size)
  const busy = useView(state => state.batchBusy)
  const input = useRef<HTMLInputElement>(null)
  useEffect(() => {
    if (input.current) input.current.indeterminate = count > 0 && count < ids.length
  }, [count, ids])
  return <input type="checkbox" ref={input} aria-label="全选当前列表" title="全选当前列表 (Ctrl A)" disabled={busy}
    checked={count === ids.length} onChange={event => {
      if (!event.target.checked) clearSelection()
      else setView({ selected: new Set(ids), anchor: ids[0]!, detail: null })
    }} />
}

export function SelectionBar({ ids, trash }: { ids: string[]; trash: boolean }) {
  const selected = useView(state => state.selected)
  const busy = useView(state => state.batchBusy)
  const choices: BatchAction[] = trash ? ['Restore', 'Remove', 'RemoveWithFile']
    : ['Resume', 'Pause', 'Retry', 'SetPriority', 'Cancel', 'Trash']
  const selection = () => ids.filter(id => selected.has(id))
  return <div className="selection-bar" role="group" aria-label="批量操作">
    <IconButton size="xs" label="取消选择" onClick={clearSelection} disabled={busy}><X size={15} /></IconButton>
    <strong>{busy ? '处理中' : '已选择'} {selected.size} 项</strong>
    <div className="ml-auto flex items-center gap-1">
      {choices.map(action => {
        const { Icon, label } = actions[action]
        return <Button key={action} size="sm" variant="ghost" title={label} aria-label={`批量${label}`}
          data-action={action} disabled={busy} onClick={() => batchAction(action, selection())}>
          <Icon size={16} /><span>{label}</span>
        </Button>
      })}
      {!trash && <Button title="生成分享口令" aria-label="生成分享口令" variant="ghost" size="sm" disabled={busy}
        onClick={() => setView({ menu: null, page: 'toolbox', shareRequest: selection() })}>
        <Share2 size={16} /><span>分享</span>
      </Button>}
      {!trash && <Button title="批量重命名" aria-label="批量重命名" variant="ghost" size="sm" disabled={busy} aria-haspopup="dialog"
        onClick={() => setView({ menu: null, modal: { kind: 'BatchRename', ids: selection() } })}>
        <TextCursorInput size={16} /><span>重命名</span>
      </Button>}
      {!trash && <IconButton label="导出所选任务" size="xs" disabled={busy} onClick={() => setView({ modal: { kind: 'Export', ids: selection() } })}>
        <FileDown size={16} />
      </IconButton>}
    </div>
  </div>
}
