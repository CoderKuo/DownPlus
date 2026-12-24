import { useState } from 'react'
import { Maximize2, Minimize2, PictureInPicture2, Plus } from 'lucide-react'
import { Button, IconButton } from '@/components/ui/button'
import { Select } from '@/components/ui/select'
import { filters, type Filter } from '@/lib/tasks'
import { newTask, notify, setView, useView } from '@/stores/view'
import { floating } from './compact'
import { useMiniMode } from './mini'

export function MiniFilter() {
  const filter = useView(state => state.filter)
  return <div className="mini-filter flex items-center gap-1">
    <Select<Filter> variant="compact" className="order" aria-label="筛选任务" value={filter}
      onValueChange={filter => setView({ filter, detail: null, menu: null })}
      options={(Object.keys(filters) as Filter[]).map(key => ({ value: key, label: filters[key] }))} />
    <IconButton label="新建任务" size="xs" onClick={newTask}><Plus size={17} /></IconButton>
  </div>
}

export function CompactControls() {
  const { mini, toggle } = useMiniMode()
  const tasks = useView(state => state.page === 'tasks')
  const [opening, setOpening] = useState(false)
  async function open() {
    setOpening(true)
    try { await floating.open() } catch { notify('无法打开悬浮窗，请稍后重试。', true) }
    finally { setOpening(false) }
  }
  return <div className="compact-controls ml-auto flex items-center gap-1">
    <IconButton label="打开悬浮窗" title="打开悬浮窗或关闭鼠标穿透" disabled={opening} onClick={open}>
      <PictureInPicture2 size={17} />
    </IconButton>
    {tasks && <Button variant="ghost" size={mini ? 'sm' : 'icon'} onClick={toggle}
      aria-label={mini ? '返回完整界面' : '迷你模式'} title={mini ? '返回完整界面' : '迷你模式'}>
      {mini ? <><Maximize2 size={15} />完整界面</> : <Minimize2 size={17} />}
    </Button>}
  </div>
}
