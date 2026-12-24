import { useState } from 'react'
import { ArrowLeft, Files, FolderOpen, History } from 'lucide-react'
import { Button } from '@/components/ui/button'
import { FormDialog } from '@/components/ui/dialog'
import { startOptions, startTitle, type StartPlan } from '@/features/new-task/StartOptions'
import { errorText } from '@/lib/utils'
import { desktop } from '@/services/desktop'
import { useTaskStore } from '@/stores/tasks'
import { notify } from '@/stores/view'
import type { Input } from '@/types/task'
import { naming, type Duplicate } from './service'
import './naming.css'

export interface Review {
  inputs: Input[]
  matches: Duplicate[]
}

type Choice = Duplicate & { save: boolean; draft: string }

function DuplicateItem({ input, item, change }: {
  input: Input; item: Choice; change: (value: Choice) => void
}) {
  const historyName = useTaskStore(state => item.historyID && state.tasks[item.historyID]?.name)
  const [locating, setLocating] = useState(false)
  const [error, setError] = useState('')
  async function locate(id?: string) {
    setLocating(true)
    setError('')
    try {
      if (id) await desktop.OpenFolder(id)
      else await naming.locate(input)
    } catch (error) {
      setError(errorText(error))
    } finally {
      setLocating(false)
    }
  }
  return <li className="duplicate-item" data-save={item.save}>
    <div className="flex min-w-0 items-center gap-2">
      <span className="naming-index">{String(item.index + 1).padStart(2, '0')}</span>
      <b className="min-w-0 flex-1 truncate font-medium" title={item.name}>{item.name}</b>
      <div className="duplicate-actions" role="group" aria-label={`处理 ${item.name}`}>
        <Button size="sm" variant="ghost" aria-pressed={!item.save} onClick={() => change({ ...item, save: false })}>跳过</Button>
        <Button size="sm" variant="ghost" aria-pressed={item.save} onClick={() => change({ ...item, save: true })}>另存</Button>
      </div>
    </div>
    <div className="naming-details">
      {item.reason && <div className="flex items-center gap-1.5">
        <span className="min-w-0 flex-1 truncate" title={historyName}>{item.reason === 'digest' ? '历史任务校验值相同' : item.reason === 'url' ? '历史任务链接相同'
          : item.reason === 'batch' ? '本批次中有同名文件' : '已有任务使用此名称'}{historyName && ` · ${historyName}`}</span>
        {item.historyID && <Button variant="ghost" size="sm" disabled={locating} onClick={() => void locate(item.historyID)}>
          <History size={13} />定位历史任务</Button>}
      </div>}
      {item.local && <div className="flex items-center justify-between gap-1.5">
        <span>目标目录已有同名文件</span>
        <Button variant="ghost" size="sm" disabled={locating} onClick={() => void locate()}><FolderOpen size={13} />定位文件</Button>
      </div>}
      <p className="truncate text-muted" title={item.directory}>{item.directory}</p>
      {item.save && <div className="field mt-2">
        <input aria-label={`另存文件名 ${item.index + 1}`} value={item.draft} placeholder={item.suggested}
          maxLength={210} spellCheck={false} autoComplete="off" onChange={event => change({ ...item, draft: event.target.value })} />
      </div>}
      {error && <p role="alert" className="text-danger">{error}</p>}
    </div>
  </li>
}

export function DuplicateReview({ inputs, matches, plan, back, enqueue }: Review & {
  plan: StartPlan; back: () => void; enqueue: (inputs: Input[]) => Promise<void>
}) {
  const [items, setItems] = useState(() => matches.map(hit => ({ ...hit, save: false, draft: hit.suggested })))
  const remaining = inputs.length - items.filter(item => !item.save).length
  const chooseAll = (save: boolean) => setItems(items.map(item => ({ ...item, save })))
  async function confirm() {
    if (!remaining) {
      notify('已跳过全部重复任务。')
      return
    }
    // The user may have spent several minutes reviewing the conflicts.
    startOptions(plan)
    const choices = new Map(items.map(item => [item.index, item]))
    const selected = inputs.flatMap((input, i) => {
      const choice = choices.get(i)
      if (!choice) return [input]
      return choice.save ? [{ ...input, name: choice.draft.trim() }] : []
    })
    // An explicitly accepted history match is fine. A target collision or a
    // new name claimed by another item still needs an unoccupied destination.
    const conflict = (await naming.duplicates(selected)).find(hit => hit.local || hit.name !== hit.suggested)
    if (conflict) throw new Error(`“${conflict.name}”已被占用，请更换名称或返回重新检查。`)
    await enqueue(selected)
  }
  return <FormDialog wide title="发现重复任务" Icon={Files} description="检查重复的下载任务和目标文件。"
    submit={remaining ? startTitle(plan, remaining) : '跳过并关闭'} onSubmit={confirm}
    disabled={items.some(item => item.save && !item.draft.trim())}>
    <div className="naming-review">
      <div className="naming-summary">
        <strong>{`共 ${inputs.length} 项，可能重复 ${matches.length} 项`}</strong>
        <Button variant="ghost" size="sm" onClick={back}><ArrowLeft size={14} />返回编辑</Button>
      </div>
      <p className="text-xs text-muted">默认跳过重复项。另存会保留原文件，不会覆盖。</p>
      {items.length > 1 && <div className="mt-2 flex justify-end gap-1">
        <Button size="sm" variant="ghost" onClick={() => chooseAll(false)}>全部跳过</Button>
        <Button size="sm" variant="ghost" onClick={() => chooseAll(true)}>全部另存</Button>
      </div>}
      <ol className="duplicate-list">
        {items.map(item => <DuplicateItem key={item.index} input={inputs[item.index]!} item={item}
          change={next => setItems(items.map(row => row.index === next.index ? next : row))} />)}
      </ol>
      <p className="mt-3 text-xs text-secondary tabular-nums" role="status">{`将创建 ${remaining} 项，跳过 ${inputs.length - remaining} 项`}</p>
    </div>
  </FormDialog>
}
