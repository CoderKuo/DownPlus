import { useState } from 'react'
import { FileDown, FileUp, FolderTree, LoaderCircle } from 'lucide-react'
import { Button } from '@/components/ui/button'
import { Select } from '@/components/ui/select'
import { DateTimePicker } from '@/components/ui/time-picker'
import { localMinute, nextMinute, validDateTime } from '@/lib/local-time'
import { centers } from '@/services/centers'
import { useResource } from '@/features/centers/shared'
import { FormDialog } from '@/components/ui/dialog'
import { menuActionsFor, priorityName, reasons } from '@/lib/tasks'
import { errorText, formatBytes, validateURL } from '@/lib/utils'
import { desktop } from '@/services/desktop'
import { useTaskStore } from '@/stores/tasks'
import { allTasks, notify, setView, useView, type Confirmation } from '@/stores/view'
import type { Task } from '@/types/task'
import { actions, runBatch } from '../downloads/actions'
import { PolicySelect } from '../new-task/PolicySelect'
import { MirrorSuggestions } from './MirrorSuggestions'

const prompts: Record<Confirmation, [string, string]> = {
  UpdateURL: ['更新后将校验资源并尝试续传，不会主动清空已有进度。请使用指向同一文件的新地址。', '更新并续传'],
  SetPolicy: ['此设置仅应用于当前任务。', '保存模式'],
  TryResume: ['无法确定文件一致。继续可能混入不同版本的数据，造成文件损坏。请核对文件来源，完成后验证校验值。', '我了解风险，尝试继续'],
  Restart: ['将新建另一个任务，从头下载此文件。原任务、已有进度和本地文件都会保留。', '新建任务并重新下载'],
  Remove: ['仅移除任务记录，保留本地文件。移除后无法再通过此任务继续下载。', '确认移除'],
  RemoveWithFile: ['将永久删除任务记录及关联的本地文件，不会移入任务回收站。此操作无法撤销。', '确认删除任务及文件'],
  Trash: ['任务会移入回收站。本地文件将保留，稍后可在回收站还原记录。', '确认移入回收站'],
  Cancel: ['停止此任务并将其标记为已取消。已有进度保留，可稍后继续。', '确认取消下载'],
  Rename: ['仅输入文件名，不含目录。请保留正确的文件扩展名。', '确认重命名'],
  SetPriority: ['高优先级任务优先调度，同优先级任务可在等待下载中拖动排序。', '保存优先级'],
  Schedule: ['按本机时间设置开始时间。到时任务将进入下载队列。', '保存计划'],
  OpenFile: ['将使用系统默认应用打开本地文件。请先确认文件来自可信来源。', '确认打开'],
  FinishSeeding: ['停止上传并完成任务。已下载的文件会保留。', '确认结束做种'],
}
const danger = new Set(['Remove', 'RemoveWithFile', 'TryResume', 'Cancel'])
const changed = '任务状态已改变，请返回后重试。'
type Priority = -1 | 0 | 1

function PrioritySelect({ value, onChange }: { value: Priority; onChange: (value: Priority) => void }) {
  return <fieldset className="policy-select mt-4">
    <legend>下载优先级</legend>
    <div className="segmented">
      {([1, 0, -1] as const).map(priority => <label key={priority}>
        <input type="radio" name="priority" checked={priority === value} onChange={() => onChange(priority)} />
        {priorityName(priority)}
      </label>)}
    </div>
  </fieldset>
}

function NameSuggestion({ task, useName }: { task: Task; useName: (value: string) => void }) {
  const { data, loading, error } = useResource(centers.Plugins)
  const available = (data ?? []).filter(p => p.enabled && p.type === 'processor')
  const [selected, setSelected] = useState('')
  const [proposal, setProposal] = useState('')
  const [pending, setPending] = useState(false)
  const [failure, setFailure] = useState('')
  const plugin = selected || available[0]?.id
  async function preview() {
    if (!plugin || pending) return
    setPending(true)
    setProposal('')
    setFailure('')
    try {
      setProposal(await centers.SuggestName(task.id, plugin))
    } catch (e) {
      setFailure(errorText(e))
    } finally {
      setPending(false)
    }
  }
  if (loading) return null
  return <details className="mt-4 border-t border-border pt-3 text-xs text-secondary">
    <summary className="cursor-pointer font-medium text-brand">文件名建议</summary>
    {available.length ? <>
      <p className="my-2 leading-5">仅向所选插件提供当前文件名和大小。确认重命名后才会修改文件。</p>
      <div className="flex items-center gap-2">
        <div className="field min-w-0 flex-1">
          <Select aria-label="选择文件处理插件" value={plugin ?? ''} disabled={pending}
            onValueChange={id => { setSelected(id); setProposal(''); setFailure('') }}
            options={available.map(p => ({ value: p.id, label: `${p.name} · ${p.version}` }))} />
        </div>
        <Button size="sm" variant="outline" disabled={pending} onClick={() => void preview()}>
          {pending ? <LoaderCircle size={15} className="animate-spin" /> : <FolderTree size={15} />}预览建议
        </Button>
      </div>
      {proposal && <div role="status" className="mt-3 flex items-center justify-between gap-3">
        {proposal === task.name ? <span>文件名无需调整。</span> : <>
          <span className="min-w-0 break-all"><span className="block text-muted">建议的文件名</span><bdi>{proposal}</bdi></span>
          <Button size="sm" variant="outline" onClick={() => { useName(proposal); setProposal('') }}>使用建议</Button>
        </>}
      </div>}
    </> : !error && <p className="mt-2">暂无已启用的文件处理插件。</p>}
    {(error || failure) && <p role="alert" className="mt-2 text-danger">{error || failure}</p>}
  </details>
}
export function ConfirmTask({ task, kind }: { task: Task; kind: Confirmation }) {
  const [url, setURL] = useState(task.url)
  const [policy, setPolicy] = useState(task.policy)
  const [name, setName] = useState(task.name)
  const [originalFile] = useState(() => ({ name: task.name, directory: task.directory }))
  const fileOperation = kind === 'Rename' || kind === 'RemoveWithFile' || kind === 'OpenFile'
  const unchanged = (value: Task) => !fileOperation || (value.name === originalFile.name && value.directory === originalFile.directory)
  const [when, setWhen] = useState(() => task.startAt ? localMinute(new Date(task.startAt)) : '')
  const [priority, setPriority] = useState<Priority>((task.priority ?? 0) as Priority)
  const { label, Icon } = actions[kind]
  const [description, submit] = prompts[kind]
  const allowed = unchanged(task) && menuActionsFor(task).includes(kind)
  async function confirm() {
    const current = useTaskStore.getState().tasks[task.id]
    if (!current || !unchanged(current) || !menuActionsFor(current).includes(kind)) throw new Error(changed)
    if (kind === 'UpdateURL') {
      const invalid = validateURL(url.trim())
      if (invalid) throw new Error(invalid)
      await desktop.UpdateURL(task.id, url.trim())
    } else if (kind === 'SetPolicy') {
      await desktop.SetPolicy(task.id, policy)
    } else if (kind === 'Rename') {
      if (!name.trim() || /[<>:"/\\|?*\x00-\x1f]|\.$/.test(name.trim())) throw new Error('请输入不含路径或特殊字符的文件名。')
      await desktop.Rename(task.id, name.trim())
    } else if (kind === 'SetPriority') {
      await desktop.SetPriority(task.id, priority)
    } else if (kind === 'Schedule') {
      const at = Date.parse(when)
      if (!Number.isFinite(at) || at <= Date.now() || !validDateTime(when)) throw new Error('请选择有效的未来时间。')
      await desktop.Schedule(task.id, at)
    } else {
      await desktop[kind](task.id)
      if (kind === 'Restart') {
        allTasks()
        notify('已另建下载任务，原任务已保留。')
      }
      if (kind === 'Trash' && useView.getState().detail === task.id) setView({ detail: null })
    }
  }
  return <FormDialog title={label} Icon={Icon} description={description} submit={submit} onSubmit={confirm}
    danger={danger.has(kind)} disabled={!allowed || (kind === 'SetPolicy' && task.policy === policy) ||
      (kind === 'SetPriority' && (task.priority ?? 0) === priority) || (kind === 'Rename' && name.trim() === task.name)}>
    <div className="confirm-file">
      <b>{task.name}</b>
      <p>已有进度：{formatBytes(task.downloaded)} / {formatBytes(task.total)}</p>
      {['OpenFile', 'RemoveWithFile', 'Rename'].includes(kind) && <p>保存目录：{task.directory}</p>}
      {task.issue && <p className="text-warning">{task.error || reasons[task.issue]}</p>}
    </div>
    {kind === 'UpdateURL' && <>
      <label className="field mt-4">新下载地址
        <input value={url} type="url" autoFocus spellCheck={false} autoComplete="off" onFocus={event => event.currentTarget.select()}
          onChange={event => setURL(event.target.value)} />
      </label>
      {allowed && <MirrorSuggestions task={task} useAddress={setURL} />}
    </>}
    {kind === 'Rename' && <label className="field mt-4">新文件名
      <input value={name} autoFocus spellCheck={false} autoComplete="off" onChange={event => setName(event.target.value)} />
    </label>}
    {kind === 'Rename' && allowed && task.status === 'completed' && <NameSuggestion key={task.revision} task={task} useName={setName} />}
    {kind === 'Schedule' && <DateTimePicker label="开始时间" className="mt-4" min={nextMinute} value={when} onChange={setWhen} />}
    {kind === 'SetPriority' && <PrioritySelect value={priority} onChange={setPriority} />}
    {kind === 'SetPolicy' && <div className="mt-4"><PolicySelect policy={policy} onChange={setPolicy} /></div>}
    {!allowed && <p role="alert" className="mt-3 text-danger">{changed}</p>}
  </FormDialog>
}

function Preview({ ids }: { ids: string[] }) {
  const tasks = useTaskStore(state => state.tasks)
  return <div className="confirm-file">
    <b>共 {ids.length} 个任务</b>
    {ids.slice(0, 4).map(id => <p key={id} className="truncate">{tasks[id]?.name ?? '任务已移除'}</p>)}
    {ids.length > 4 && <p>另有 {ids.length - 4} 个任务</p>}
  </div>
}

// 不绑定某一条任务；批量删除首项后仍由同一个弹窗管理剩余请求。
export function WorkspaceConfirmation() {
  const modal = useView(state => state.modal)
  const [priority, setPriority] = useState<Priority>(0)
  if (modal?.kind === 'Import') return <FormDialog title="导入任务" Icon={FileUp}
    description="请选择可信来源的 DownPlus JSON 清单。导入后任务将保持暂停，不会自动下载或做种。" submit="选择文件并导入"
    onSubmit={async () => { await desktop.Import(); allTasks(); notify('已导入任务，请在继续前核对下载地址。') }}>
    <p className="text-xs text-muted">文件不超过 16 MiB，每次最多 10,000 项。</p>
  </FormDialog>
  if (modal?.kind === 'Export') return <FormDialog title="导出任务" Icon={FileDown}
    description="仅导出任务定义，不包含本地文件与进度。请妥善保存清单，不要随意分享下载地址。" submit="选择位置并导出"
    disabled={!modal.ids.length || modal.ids.length > 10000} onSubmit={async () => {
      const { tasks } = useTaskStore.getState()
      if (modal.ids.some(id => !tasks[id] || tasks[id]?.trashed)) throw new Error(changed)
      await desktop.Export(modal.ids)
      notify(`已导出 ${modal.ids.length} 个任务。`)
    }}>
    <Preview ids={modal.ids} />
    {modal.ids.length > 10000 && <p role="alert" className="mt-3 text-danger">每次最多导出 10,000 项，请分批选择。</p>}
  </FormDialog>
  if (modal?.kind !== 'Batch') return null
  const { action, ids, skipped } = modal
  const { label, Icon } = actions[action]
  const [description, submit] = prompts[action]
  return <FormDialog title={`批量${label}`} Icon={Icon} description={description} submit={submit}
    danger={danger.has(action)} onSubmit={() => runBatch(action, ids, skipped, priority)}>
    <Preview ids={ids} />
    {skipped > 0 && <p className="mt-3 text-xs text-warning">另有 {skipped} 项不支持此操作，将跳过。</p>}
    {action === 'SetPriority' && <PrioritySelect value={priority} onChange={setPriority} />}
  </FormDialog>
}
