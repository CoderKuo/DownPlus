import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { Call } from '@wailsio/runtime'
import { ArrowDown, ArrowUp, Check, FolderPlus, Layers2, Pencil, Trash2, X } from 'lucide-react'
import { Button, IconButton } from '@/components/ui/button'
import { Confirm } from '@/features/centers/shared'
import { useTaskStore } from '@/stores/tasks'
import { notify, useView } from '@/stores/view'
import type { QueueGroup } from '@/types/task'

function call<T>(method: string, ...args: unknown[]): Promise<T> {
  return Call.ByName(`main.TaskService.${method}`, ...args)
}

export function useQueueGroups(enabled: boolean) {
  const [saved, setGroups] = useState<QueueGroup[]>([])
  const [filterGroup, setFilterGroup] = useState<string | null>(null)
  const [loading, setLoading] = useState(true)
  const revision = useView(state => state.allRevision)
  useEffect(() => { setFilterGroup(null) }, [revision])
  // Only membership changes matter here. Do not subscribe the virtual list to transfer samples.
  const ids = useTaskStore(state => state.ids)
  useEffect(() => {
    let live = true
    call<QueueGroup[]>('QueueGroups').then(data => {
      if (live) setGroups(data ?? [])
    }).catch(() => { if (live) notify('无法加载队列分组。', true) })
      .finally(() => { if (live) setLoading(false) })
    return () => { live = false }
  }, [])
  const groups = useMemo(() => {
    if (!saved.length) return saved
    const known = new Set(ids)
    return saved.map(group => ({ ...group, members: group.members.filter(id => known.has(id)) }))
  }, [saved, ids])
  const current = enabled ? groups.find(group => group.id === filterGroup) : undefined
  const filterIds = useCallback((all: string[]) => {
    if (!current) return all
    const visible = new Set(all)
    return current.members.filter(id => visible.has(id))
  }, [current])
  return { groups, setGroups, current, setFilterGroup, filterIds, loading }
}

function MemberName({ id }: { id: string }) {
  const name = useTaskStore(state => state.tasks[id]?.name)
  return <span className="min-w-0 flex-1 truncate" title={name}>{name}</span>
}

type Props = ReturnType<typeof useQueueGroups> & { selected: ReadonlySet<string> }

export function QueueGroupsBar({ groups, setGroups, current, setFilterGroup, selected, loading }: Props) {
  const [editing, setEditing] = useState<QueueGroup | 'new'>()
  const [deleting, setDeleting] = useState<QueueGroup>()
  const [name, setName] = useState('')
  const [pending, setPending] = useState(false)
  const active = useRef(false)
  const busy = pending || loading
  async function change(operation: () => Promise<void>) {
    if (active.current || loading) return
    active.current = true
    setPending(true)
    try { await operation() }
    catch { notify('分组更新失败，请检查名称是否重复或任务是否已移除。', true) }
    finally { active.current = false; setPending(false) }
  }
  async function save() {
    const value = name.trim()
    if (!editing || !value) return
    if (editing === 'new') {
      const group = await call<QueueGroup>('CreateQueueGroup', value)
      if (!group?.id) throw new Error('Invalid group')
      setGroups([...groups, group])
    } else {
      await call('RenameQueueGroup', editing.id, value)
      setGroups(groups.map(item => item.id === editing.id ? { ...item, name: value } : item))
    }
    setEditing(undefined)
  }
  async function remove(group: QueueGroup) {
    await call('DeleteQueueGroup', group.id)
    setGroups(groups.filter(item => item.id !== group.id))
    if (current?.id === group.id) setFilterGroup(null)
    setDeleting(undefined)
  }
  async function changeMembers(target: QueueGroup, adding: boolean) {
    const members = new Set(target.members)
    const ids = [...selected].filter(id => members.has(id) !== adding)
    if (!ids.length) return
    await call('SetQueueGroupMembers', target.id, adding ? ids : [], adding ? [] : ids)
    const changed = new Set(ids)
    setGroups(groups.map(group => ({ ...group, members: adding && group.id === target.id
      ? [...group.members, ...ids] : group.members.filter(id => !changed.has(id)) })))
  }
  async function move(group: QueueGroup, index: number, offset: -1 | 1) {
    const members = [...group.members]
    const id = members[index]
    if (!id || !members[index + offset]) return
    members.splice(index, 1)
    members.splice(index + offset, 0, id)
    await call('MoveQueueGroupMember', group.id, id, members[index + offset + 1] ?? '')
    setGroups(groups.map(item => item.id === group.id ? { ...item, members } : item))
  }

  return <div className="queue-groups relative flex min-w-0 shrink-0 items-center gap-1 border-b border-border px-3 py-1 text-xs" role="group" aria-label="队列分组">
    <Layers2 size={15} className="shrink-0 text-muted" aria-hidden />
    <div className="flex min-w-0 items-center gap-1 overflow-x-auto">
      <button type="button" className="shrink-0 rounded-md px-2 py-1 text-muted hover:bg-hover aria-pressed:bg-[var(--selected)] aria-pressed:text-brand" aria-pressed={!current}
        onClick={() => setFilterGroup(null)}>全部分组</button>
      {groups.map(group => <span key={group.id} className="inline-flex shrink-0 items-center rounded-md bg-[var(--rail)]">
        <button type="button" className="inline-flex items-center rounded-md px-2 py-1 hover:bg-hover aria-pressed:bg-[var(--selected)] aria-pressed:text-brand"
          aria-pressed={current?.id === group.id} title={group.name} onClick={() => setFilterGroup(current?.id === group.id ? null : group.id)}>
          <span className="max-w-36 truncate">{group.name}</span><span className="ml-1.5 text-muted tabular-nums">{group.members.length}</span>
        </button>
        {!!selected.size && current?.id !== group.id && <IconButton label={`将所选任务加入：${group.name}`} size="xs" disabled={busy}
          onClick={() => void change(() => changeMembers(group, true))}><FolderPlus size={13} /></IconButton>}
      </span>)}
    </div>
    {editing ? <form className="flex shrink-0 items-center gap-1" onSubmit={event => { event.preventDefault(); void change(save) }}
      onKeyDown={event => { if (event.key === 'Escape' && !busy) setEditing(undefined) }}>
      <input autoFocus aria-label="分组名称" maxLength={80} disabled={busy} value={name} onChange={event => setName(event.target.value)} className="w-32 rounded border border-border bg-background px-2 py-1" />
      <Button variant="ghost" size="sm" type="submit" disabled={busy || !name.trim()}><Check size={13} />{editing === 'new' ? '创建' : '保存'}</Button>
      <IconButton label="取消" size="xs" disabled={busy} onClick={() => setEditing(undefined)}><X size={13} /></IconButton>
    </form> : <>
      <IconButton label="新建分组" size="xs" disabled={busy} onClick={() => { setName(''); setEditing('new') }}><FolderPlus size={15} /></IconButton>
      {current && <>
        <IconButton label="重命名分组" size="xs" disabled={busy} onClick={() => { setName(current.name); setEditing(current) }}><Pencil size={13} /></IconButton>
        <IconButton label="删除分组" size="xs" disabled={busy} onClick={() => setDeleting(current)}><Trash2 size={13} /></IconButton>
        {!!selected.size && <Button size="sm" variant="ghost" disabled={busy} onClick={() => void change(() => changeMembers(current, false))}>移出分组</Button>}
        {current.members.length > 0 ? <details key={current.id} className="ml-auto shrink-0">
          <summary className="cursor-pointer list-none rounded px-2 py-1 text-muted hover:bg-hover">组内顺序</summary>
          <ol className="absolute right-2 top-full z-20 mt-1 max-h-64 w-72 overflow-auto rounded-lg border border-border bg-background p-1 shadow-xl">
            {current.members.map((id, index) => <li key={id} className="flex items-center gap-1 px-1 py-0.5">
              <MemberName id={id} />
              <IconButton label="上移" size="xs" disabled={busy || index === 0} onClick={() => void change(() => move(current, index, -1))}><ArrowUp size={13} /></IconButton>
              <IconButton label="下移" size="xs" disabled={busy || index === current.members.length - 1} onClick={() => void change(() => move(current, index, 1))}><ArrowDown size={13} /></IconButton>
            </li>)}
          </ol>
        </details> : <span className="shrink-0 text-muted">分组为空</span>}
      </>}
    </>}
    {deleting && <Confirm danger title="删除分组" submit="删除分组" description="只删除分组，不删除任务和文件。"
      onCancel={() => { if (!busy) setDeleting(undefined) }} onConfirm={() => void change(() => remove(deleting))}>
      <bdi>{deleting.name}</bdi>
    </Confirm>}
  </div>
}
