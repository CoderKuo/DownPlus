import { useState } from 'react'
import { FolderOpen, Gauge, ListOrdered, Network, X } from 'lucide-react'
import { Button, IconButton } from '@/components/ui/button'
import { Select } from '@/components/ui/select'
import { SpeedUnitSelect } from '@/components/ui/SpeedLimitField'
import { formatSpeedLimit, speedDraft } from '@/lib/speed'
import { priorityName } from '@/lib/tasks'
import { errorText } from '@/lib/utils'
import { MiB, pickDirectory, type Action, type ActionDraft } from './model'

export function Summary({ action, full }: { action: Action; full?: boolean }) {
  return <div className="automation-summary">
    {(full || action.maxConnections > 0) && <span><Network size={13} />
      {action.maxConnections ? `${action.maxConnections} 路` : '自动连接'}
    </span>}
    {(full || action.speedLimit > 0) && <span><Gauge size={13} />{formatSpeedLimit(action.speedLimit)}</span>}
    {(full || action.priority !== 0) && <span><ListOrdered size={13} />任务优先级：{priorityName(action.priority)}</span>}
    {action.directory && <span title={action.directory}><FolderOpen size={13} /><bdi>{action.directory}</bdi></span>}
  </div>
}

interface FieldsProps {
  value: ActionDraft
  onChange: (next: ActionDraft) => void
  site?: boolean
  manual?: boolean
  onPicking: (picking: boolean) => void
}

export function ActionFields({ value, onChange, site, manual, onPicking }: FieldsProps) {
  const [error, setError] = useState('')
  const set = (patch: Partial<ActionDraft>) => onChange({ ...value, ...patch })
  async function pick() {
    setError('')
    onPicking(true)
    try {
      const directory = await pickDirectory()
      if (directory) set({ directory })
    } catch (e) {
      setError(errorText(e))
    } finally {
      onPicking(false)
    }
  }
  return <div className="automation-fields">
    {!manual && <div className="automation-presets">
      <strong>动作预设</strong>
      <Button size="sm" variant="outline" onClick={() => set({ connections: '2', speed: speedDraft(MiB), priority: site ? 0 : -1 })}>
        低占用 · 2 路
      </Button>
      <Button size="sm" variant="outline" onClick={() => set({ connections: '8', speed: speedDraft(0), priority: site ? 0 : 1 })}>
        优先下载 · 8 路
      </Button>
    </div>}
    <div className="automation-pair">
      <label className="field">最大连接数
        <input inputMode="numeric" autoComplete="off" placeholder="1 – 64" value={value.connections}
          onChange={e => set({ connections: e.target.value })} />
      </label>
      <div className="field">
        <label htmlFor="automation-rate">单任务限速</label>
        <div className="speed-field flex">
          <input id="automation-rate" inputMode="decimal" autoComplete="off" placeholder="不设置" value={value.speed.amount}
            onChange={e => set({ speed: { ...value.speed, amount: e.target.value } })} />
          <SpeedUnitSelect label="限速单位" value={value.speed.unit}
            onChange={unit => set({ speed: { ...value.speed, unit } })} />
        </div>
      </div>
    </div>
    {!site && <label className="field">任务优先级
      <Select value={value.priority} onValueChange={priority => set({ priority })}
        options={[{ value: 0, label: '不设置' }, { value: 1, label: '高' }, { value: -1, label: '低' }]} />
    </label>}
    <div className="field">
      <label htmlFor="automation-dir">保存目录</label>
      <div className="flex gap-2">
        <input readOnly id="automation-dir" placeholder="不设置" value={value.directory} title={value.directory} />
        {value.directory && <IconButton label="清除目录" onClick={() => set({ directory: '' })}><X size={14} /></IconButton>}
        <Button variant="outline" onClick={() => void pick()}><FolderOpen size={15} />选择目录</Button>
      </div>
    </div>
    {error && <p role="alert" className="text-danger">{error}</p>}
    <p className="automation-hint">留空或限速为 0 时继续匹配后续规则。非 HTTP 文件最多使用 8 路连接。</p>
  </div>
}
