import { Select } from '@/components/ui/select'
import { DateTimePicker } from '@/components/ui/time-picker'
import { nextMinute, validDateTime } from '@/lib/local-time'

const modes = { now: '立即下载', paused: '加入等待', scheduled: '定时下载' }
export type StartPlan = { mode: keyof typeof modes; priority: number; time: string }

export const startTitle = (plan: StartPlan, count: number) => modes[plan.mode] + (count > 1 ? `（${count}）` : '')

export function startOptions({ mode, priority, time }: StartPlan) {
  const startAt = mode === 'scheduled' ? new Date(time).getTime() : 0
  if (mode === 'scheduled' && (!validDateTime(time) || !Number.isFinite(startAt) || startAt <= Date.now() || startAt > 253402300799999)) {
    throw new Error('请选择未来的下载时间。')
  }
  return {
    ...(priority && { priority }), ...(startAt && { startAt }), ...(mode === 'paused' && { startPaused: true }),
  }
}

export function StartOptions({ value, onChange }: { value: StartPlan; onChange: (next: StartPlan) => void }) {
  return <div>
    <div className="start-options">
      <fieldset className="policy-select">
        <legend>开始方式</legend>
        <div className="segmented">
          {(Object.keys(modes) as StartPlan['mode'][]).map(mode => <label key={mode}>
            <input type="radio" name="start" value={mode} checked={mode === value.mode}
              onChange={() => onChange({ ...value, mode })} />
            {modes[mode]}
          </label>)}
        </div>
      </fieldset>
      <div className="field">
        <label htmlFor="queue-priority">任务优先级</label>
        <Select id="queue-priority" value={value.priority} onValueChange={priority => onChange({ ...value, priority })}
          options={[{ value: 1, label: '高' }, { value: 0, label: '普通' }, { value: -1, label: '低' }]} />
      </div>
    </div>
    {value.mode === 'scheduled' && <DateTimePicker id="scheduled-at" label="下载时间（本地时间）" className="mt-2"
      min={nextMinute} value={value.time} onChange={time => onChange({ ...value, time })} />}
    {value.mode === 'paused' && <p className="mt-2 text-xs text-muted">创建后保持暂停，手动开始下载。</p>}
  </div>
}
