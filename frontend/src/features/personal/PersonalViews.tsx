import { useState } from 'react'
import * as Dialog from '@radix-ui/react-dialog'
import { CalendarDays, FolderSearch, Pencil, Plus, Star, Trash2, X } from 'lucide-react'
import { Button, IconButton } from '@/components/ui/button'
import { Select } from '@/components/ui/select'
import { categories, taskFilters } from '@/lib/tasks'
import { maxName } from './library'
import { useOrganizer } from './library-store'
import { blankFolder, maxFolders, periods, textLimit, validFolder, type SmartFolder } from './smart'
import { saveFolder, selectView, useSmart } from './smart-store'
import './views.css'

function FolderEditor({ initial, close }: { initial: SmartFolder; close: () => void }) {
  const [draft, setDraft] = useState(initial)
  const [confirm, setConfirm] = useState(false)
  const [opener] = useState(() => document.activeElement)
  const { folders, period } = useSmart()
  const { tags, categories: custom } = useOrganizer(state => state.library)
  const missing = (draft.tag && !tags.some(tag => tag.id === draft.tag)) || (draft.category && !custom.some(c => c.id === draft.category))
  const valid = !missing && validFolder(draft, folders)
  return <Dialog.Root open onOpenChange={open => { if (!open) close() }}>
    <Dialog.Portal>
      <Dialog.Overlay className="dialog-overlay" />
      <Dialog.Content className="dialog smart-editor" data-wide onKeyDown={event => event.stopPropagation()}
        onPointerDownOutside={event => event.preventDefault()}
        onCloseAutoFocus={event => { if (opener instanceof HTMLElement && opener.isConnected) { event.preventDefault(); opener.focus() } }}>
        <form onSubmit={event => { event.preventDefault(); if (!confirm && valid && saveFolder(draft)) close() }}>
          <div className="dialog-header flex items-center gap-2.5">
            <FolderSearch size={18} className="text-brand" />
            <Dialog.Title>{initial.id ? '编辑智能文件夹' : '新建智能文件夹'}</Dialog.Title>
            <IconButton size="xs" className="ml-auto" label="关闭对话框" onClick={close}><X size={16} /></IconButton>
          </div>
          {confirm ? <>
            <Dialog.Description className="dialog-body break-words">移除「{initial.name}」的筛选规则？任务和文件将保留。</Dialog.Description>
            <div className="dialog-footer flex justify-end gap-2">
              <Button variant="outline" onClick={() => setConfirm(false)}>取消</Button>
              <Button variant="danger" onClick={() => { selectView('', period, folders.filter(item => item.id !== initial.id)); close() }}>确认移除文件夹</Button>
            </div>
          </> : <>
            <div className="dialog-body">
              <Dialog.Description className="personal-context">设置至少一个条件。任务符合全部条件时自动加入，文件位置不变。</Dialog.Description>
              <label className="field">文件夹名称<input value={draft.name} required maxLength={maxName} onChange={e => setDraft({ ...draft, name: e.target.value })} /></label>
              <div className="smart-rules">
                <label className="field">文件名包含<input value={draft.keyword} maxLength={textLimit} onChange={e => setDraft({ ...draft, keyword: e.target.value })} /></label>
                <label className="field">来源域名<input value={draft.domain} placeholder="example.org" maxLength={textLimit} onChange={e => setDraft({ ...draft, domain: e.target.value.trim() })} /></label>
                <div className="field">任务状态<Select aria-label="任务状态" value={draft.status}
                  options={Object.entries(taskFilters).map(([value, label]) => ({ value, label }))}
                  onValueChange={status => setDraft({ ...draft, status: status as SmartFolder['status'] })} /></div>
                <div className="field">文件类型<Select aria-label="文件类型" value={draft.type}
                  options={[{ value: '', label: '不限' }, ...Object.entries(categories).map(([value, label]) => ({ value, label }))]}
                  onValueChange={type => setDraft({ ...draft, type: type as SmartFolder['type'] })} /></div>
                <label className="field">最小大小 (MiB)<input inputMode="decimal" value={draft.min} maxLength={17} onChange={e => setDraft({ ...draft, min: e.target.value })} /></label>
                <label className="field">最大大小 (MiB)<input inputMode="decimal" value={draft.max} maxLength={17} onChange={e => setDraft({ ...draft, max: e.target.value })} /></label>
                <div className="field">彩色标签<Select aria-label="彩色标签" value={draft.tag} placeholder="标记已移除"
                  options={[{ value: '', label: '不限' }, ...tags.map(tag => ({ value: tag.id, label: tag.name }))]}
                  onValueChange={tag => setDraft({ ...draft, tag })} /></div>
                <div className="field">自定义分类<Select aria-label="自定义分类" value={draft.category} placeholder="标记已移除"
                  options={[{ value: '', label: '不限' }, ...custom.map(item => ({ value: item.id, label: item.name }))]}
                  onValueChange={category => setDraft({ ...draft, category })} /></div>
                <label className="field">备注包含<input value={draft.note} maxLength={textLimit} onChange={e => setDraft({ ...draft, note: e.target.value })} /></label>
                <div className="field">创建时间<Select aria-label="创建时间" value={draft.period}
                  options={[{ value: '', label: '不限' }, { value: 'today', label: '今天' }, { value: 'yesterday', label: '昨天' },
                    { value: 'lastWeek', label: '上周' }, { value: 'lastMonth', label: '上月' }]}
                  onValueChange={period => setDraft({ ...draft, period })} /></div>
              </div>
              <Button className="personal-favorite" variant="outline" size="sm" aria-pressed={draft.favorite} onClick={() => setDraft({ ...draft, favorite: !draft.favorite })}>
                <Star size={14} fill={draft.favorite ? 'currentColor' : 'none'} />仅看收藏
              </Button>
              {draft.name && !valid && <p className="mt-2 text-xs text-danger" role="alert">
                {missing ? '原标记已移除，请重新选择。' : '请使用唯一名称，检查域名、大小范围并至少设置一个条件。'}
              </p>}
            </div>
            <div className="dialog-footer flex items-center gap-2">
              {initial.id && <Button size="sm" variant="ghost" className="text-danger" onClick={() => setConfirm(true)}><Trash2 size={14} />移除文件夹</Button>}
              <Button className="ml-auto" variant="outline" onClick={close}>取消</Button>
              <Button type="submit" disabled={!valid}>保存并查看</Button>
            </div>
          </>}
        </form>
      </Dialog.Content>
    </Dialog.Portal>
  </Dialog.Root>
}

export function PersonalViews() {
  const { folders, current, period } = useSmart()
  const folder = folders.find(item => item.id === current)
  const [editing, setEditing] = useState<SmartFolder>()
  return <div className="personal-views">
    <div role="group" aria-label="智能文件夹" className="smart-folders" data-active={!!folder}>
      {folders.length ? <Select variant="compact" aria-label="智能文件夹" value={current} icon={<FolderSearch size={15} />}
        options={[{ value: '', label: '智能文件夹' }, ...folders.map(item => ({ value: item.id, label: item.name }))]}
        onValueChange={id => selectView(id, period)} /> : null}
      {folder && <IconButton size="xs" label="编辑智能文件夹" aria-haspopup="dialog" onClick={() => setEditing(folder)}><Pencil size={13} /></IconButton>}
      {folders.length < maxFolders && <Button variant="ghost" size="sm" aria-label="新建智能文件夹" title="新建智能文件夹" aria-haspopup="dialog" onClick={() => setEditing(blankFolder)}>
        {!folders.length && <><FolderSearch size={15} />智能文件夹</>}<Plus size={14} />
      </Button>}
    </div>
    <div className="personal-timeline" role="group" aria-label="历史时间轴" title="按本地创建时间筛选，上周从周一开始。再次点击可取消。">
      <CalendarDays size={14} /><span>历史时间轴</span>
      {periods.map((p, i) => <button key={p} type="button" aria-pressed={period === p} onClick={() => selectView(current, period === p ? '' : p)}>
        {['今天', '昨天', '上周', '上月'][i]}
      </button>)}
    </div>
    {(folder || period) && <IconButton size="xs" label="清除文件夹和时间筛选" onClick={() => selectView('', '')}><X size={14} /></IconButton>}
    {editing && <FolderEditor initial={editing} close={() => setEditing(undefined)} />}
  </div>
}
