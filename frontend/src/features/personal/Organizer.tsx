import { useLayoutEffect, useRef, useState, type FormEvent } from 'react'
import * as Dialog from '@radix-ui/react-dialog'
import { Check, FolderClosed, Pencil, Plus, SearchX, Star, Tags, Trash2, X } from 'lucide-react'
import { Button, IconButton } from '@/components/ui/button'
import { useTaskStore } from '@/stores/tasks'
import { allTasks } from '@/stores/view'
import { colors, duplicateName, emptyMark, maxLabels, maxName, maxNote, toggleTag, validName,
  type Catalog, type Color, type Kind, type Label, type Mark } from './library'
import { saveOrganizer, useOrganizer } from './library-store'
import { tint } from './TaskMarks'

export function NoMatches() {
  return <div className="empty-state flex flex-1 flex-col items-center justify-center text-center">
    <SearchX size={42} className="mb-3 text-muted" />
    <h2>未找到匹配的任务</h2>
    <p>移除部分筛选条件，或在任务行点击星标和标签。</p>
    <Button variant="outline" onClick={allTasks}>查看全部任务</Button>
  </div>
}

interface Editing { kind: Kind; item?: Label }

function LabelEditor({ kind, item, labels, onDone, onClose }: Editing & {
  labels: Label[]; onDone: (item: Label | null) => void; onClose: () => void
}) {
  const input = useRef<HTMLInputElement>(null)
  useLayoutEffect(() => {
    input.current?.focus()
    const end = input.current?.value.length ?? 0
    input.current?.setSelectionRange(end, end)
  }, [item?.id])
  const [name, setName] = useState(item?.name ?? '')
  const [color, setColor] = useState<Color>(item?.color ?? colors[labels.length % colors.length]!)
  const [confirm, setConfirm] = useState(false)
  const duplicate = duplicateName(labels, name, item?.id)
  const valid = validName(name) && !duplicate
  function save(event: FormEvent) {
    event.preventDefault()
    if (!valid || confirm) return
    const id = item?.id ?? Array.from(crypto.getRandomValues(new Uint32Array(3))).join('-')
    onDone({ id, color, name: name.trim() })
  }
  const tag = kind === 'tags'
  return <form className="personal-edit" onSubmit={save}>
    {confirm && item ? <>
      <p>保存后将从所有任务移除「{item.name}」，不会删除任务或文件。</p>
      <div className="flex justify-end gap-2">
        <Button size="sm" variant="outline" onClick={() => setConfirm(false)}>取消</Button>
        <Button size="sm" variant="danger" onClick={() => onDone(null)}>确认移除标记</Button>
      </div>
    </> : <>
      <label className="field">{tag ? '标签名称' : '分类名称'}
        <input ref={input} value={name} onChange={e => setName(e.target.value)} maxLength={maxName} aria-invalid={duplicate}
          placeholder={tag ? '例如：待阅读' : '例如：课程资料'} />
      </label>
      {duplicate && <p className="text-danger" role="alert">此名称已使用。</p>}
      <div className="personal-swatches" role="group" aria-label="标记颜色">
        {colors.map((tone, i) => <button type="button" key={tone} style={{ background: tone }}
          aria-pressed={tone === color} onClick={() => setColor(tone)}
          aria-label={['蓝色', '松绿', '草绿', '琥珀', '朱红', '玫红', '紫罗兰', '石灰色'][i]}>
          {tone === color && <Check size={14} />}
        </button>)}
      </div>
      <div className="flex items-center justify-end gap-2">
        {item && <Button className="mr-auto text-danger" size="sm" variant="ghost" onClick={() => setConfirm(true)}>
          <Trash2 size={14} />{tag ? '移除标签' : '移除分类'}
        </Button>}
        <Button size="sm" variant="outline" onClick={onClose}>取消</Button>
        <Button type="submit" size="sm" disabled={!valid}>{item ? '更新标记' : tag ? '添加标签' : '添加分类'}</Button>
      </div>
    </>}
  </form>
}

interface OrganizerProps { taskId?: string; onClose: () => void }

export function Organizer({ taskId, onClose }: OrganizerProps) {
  const [opener] = useState(() => document.activeElement)
  const [editing, setEditing] = useState<Editing>()
  const favorite = useRef<HTMLButtonElement>(null)
  useLayoutEffect(() => {
    // The inline editor unmounts its focused input on submit or cancel.
    if (!editing && document.activeElement === document.body) favorite.current?.focus({ preventScroll: true })
  }, [editing])
  const { library, filter } = useOrganizer.getState()
  const [catalog, setCatalog] = useState<Catalog>(() => ({ tags: library.tags, categories: library.categories }))
  const [value, setValue] = useState<Mark>(() => taskId ? library.marks.get(taskId) ?? emptyMark : filter)
  const name = useTaskStore(state => taskId ? state.tasks[taskId]?.name : undefined)

  function finishLabel(next: Label | null) {
    if (!editing) return
    const { kind, item } = editing
    const labels = catalog[kind]
    if (!next && item) {
      setCatalog({ ...catalog, [kind]: labels.filter(label => label !== item) })
      setValue({ ...value, ...(kind === 'tags' ? { tags: value.tags.filter(id => id !== item.id) }
        : { category: value.category === item.id ? '' : value.category }) })
      setEditing(undefined)
    } else if (next) {
      setCatalog({ ...catalog, [kind]: item ? labels.map(label => label === item ? next : label) : [...labels, next] })
      if (!item) {
        if (taskId) setValue({ ...value, ...(kind === 'tags' ? { tags: [...value.tags, next.id] } : { category: next.id }) })
        setEditing({ kind, item: next })
      } else setEditing(undefined)
    }
  }

  function section(kind: Kind) {
    const tag = kind === 'tags'
    const labels = catalog[kind]
    return <div className="personal-section">
      <div className="flex items-center gap-2">
        {tag ? <Tags size={15} /> : <FolderClosed size={15} />}<h3>{tag ? '彩色标签' : '自定义分类'}</h3>
        {!editing && <Button size="sm" className="ml-auto" variant="ghost" disabled={labels.length >= maxLabels}
          onClick={() => setEditing({ kind })}><Plus size={14} />{tag ? '新建标签' : '新建分类'}</Button>}
      </div>
      {editing?.kind === kind ? <LabelEditor key={editing.item?.id ?? editing.kind} {...editing} labels={labels}
        onClose={() => setEditing(undefined)} onDone={finishLabel} />
        : !labels.length ? <p>{tag ? '可为一个任务添加多个标签。' : '按项目归类，不改变文件位置。'}</p>
        : <div className="personal-labels">
          {labels.map(item => {
            const active = tag ? value.tags.includes(item.id) : value.category === item.id
            return <div key={item.id} style={tint(item)} data-on={active}>
              <button type="button" aria-pressed={active} title={item.name} disabled={!!editing}
                onClick={() => setValue(tag ? { ...value, tags: toggleTag(value.tags, item.id) }
                  : { ...value, category: active ? '' : item.id })}>
                {active ? <Check size={13} /> : <i />}<span className="truncate">{item.name}</span>
              </button>
              <button type="button" aria-label={tag ? `编辑标签：${item.name}` : `编辑分类：${item.name}`}
                disabled={!!editing} onClick={() => setEditing({ kind, item })}><Pencil size={12} /></button>
            </div>
          })}
        </div>}
      {labels.length >= maxLabels && <p>最多 {maxLabels} 个，请先移除不需要的标记。</p>}
    </div>
  }

  return <Dialog.Root open onOpenChange={open => { if (!open) onClose() }}>
    <Dialog.Portal>
      <Dialog.Overlay className="dialog-overlay" />
      <Dialog.Content className="dialog personal-organizer" data-wide onKeyDown={e => e.stopPropagation()}
        onPointerDownOutside={event => event.preventDefault()}
        onEscapeKeyDown={event => { if (editing) { event.preventDefault(); setEditing(undefined) } }}
        onCloseAutoFocus={event => { event.preventDefault(); if (opener instanceof HTMLElement) opener.focus() }}>
        <div className="dialog-header flex items-center gap-2.5">
          <Tags size={18} className="text-brand" />
          <Dialog.Title>{taskId ? '标签与分类' : '组合筛选'}</Dialog.Title>
          <IconButton className="ml-auto" size="xs" label="关闭对话框" onClick={onClose}><X size={16} /></IconButton>
        </div>
        <div className="dialog-body">
          <Dialog.Description title={name} className="personal-context">{taskId ? name ?? '任务已移除' : '匹配所选全部条件，可叠加当前列表与搜索。'}</Dialog.Description>
          <Button ref={favorite} size="sm" variant="outline" className="personal-favorite" aria-pressed={value.favorite} disabled={!!editing}
            onClick={() => setValue({ ...value, favorite: !value.favorite })}>
            <Star size={15} fill={value.favorite ? 'currentColor' : 'none'} />{taskId ? '加入收藏夹' : '仅看收藏'}
          </Button>
          {section('tags')}
          {section('categories')}
          {taskId && !editing && <label className="field personal-section">
            <span className="flex items-center justify-between">任务备注<small className="text-muted">{value.note?.length ?? 0} / {maxNote}</small></span>
            <textarea aria-label="任务备注" rows={3} maxLength={maxNote} placeholder="记录用途或后续操作，仅保存在本机。"
              value={value.note ?? ''} onChange={event => setValue({ ...value, note: event.target.value })} />
          </label>}
        </div>
        {!editing && <div className="dialog-footer flex items-center gap-2.5">
          {!taskId && <Button size="sm" className="mr-auto" variant="ghost" onClick={() => setValue(emptyMark)}>清除筛选</Button>}
          <Button className="ml-auto" variant="outline" onClick={onClose}>取消</Button>
          <Button disabled={!!taskId && name === undefined} onClick={() => {
            saveOrganizer(catalog, value, taskId)
            onClose()
          }}>{taskId ? '保存标记' : '应用筛选'}</Button>
        </div>}
      </Dialog.Content>
    </Dialog.Portal>
  </Dialog.Root>
}
