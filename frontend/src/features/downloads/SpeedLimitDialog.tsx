import { useState } from 'react'
import { Gauge } from 'lucide-react'
import { FormDialog } from '@/components/ui/dialog'
import { SpeedLimitField } from '@/components/ui/SpeedLimitField'
import { formatSpeedLimit, parseSpeedLimit, speedDraft, speedError, type SpeedDraft } from '@/lib/speed'
import { menuActionsFor } from '@/lib/tasks'
import { desktop } from '@/services/desktop'
import { useTaskStore } from '@/stores/tasks'
import type { Task } from '@/types/task'

const presets = [0, 512 * 1024, 2 * 1024 ** 2, 10 * 1024 ** 2]

export function SpeedLimitDialog({ task }: { task?: Task }) {
  const global = useTaskStore(state => state.globalSpeedLimit)
  const current = task ? task.speedLimit ?? 0 : global
  const [draft, setDraft] = useState<SpeedDraft | null>(null)
  const value = draft ?? speedDraft(current)
  const limit = parseSpeedLimit(value)
  const description = task
    ? `仅调整此任务的下载速度，仍受全局限速约束。当前全局：${formatSpeedLimit(global)}。`
    : '所有下载任务共享此上限。解除全局限速不会更改单任务限速。'

  async function save() {
    if (limit === null) throw new Error(speedError)
    if (task) {
      const current = useTaskStore.getState().tasks[task.id]
      if (!current || !menuActionsFor(current).includes('SetSpeedLimit')) throw new Error('任务状态已改变，请返回后重试。')
      await desktop.SetSpeedLimit(task.id, limit)
    } else await desktop.SetGlobalSpeedLimit(limit)
  }

  return <FormDialog title={task ? '单任务限速' : '全局限速'} Icon={Gauge} description={description}
    submit={limit === 0 && current > 0 ? '解除限速' : '保存限速'} onSubmit={save} disabled={limit === current}>
    {task && <p className="confirm-file mb-4 truncate" title={task.name}>{task.name}</p>}
    <SpeedLimitField label="下载速度上限" value={value} onChange={setDraft} autoFocus />
    <fieldset className="policy-select mt-4">
      <legend className="sr-only">常用限速</legend>
      <div className="segmented">
        {presets.map(rate => <label key={rate}>
          <input type="radio" name="speed-preset" checked={limit === rate} value={rate} onChange={() => setDraft(speedDraft(rate))} />
          {formatSpeedLimit(rate)}
        </label>)}
      </div>
    </fieldset>
  </FormDialog>
}
