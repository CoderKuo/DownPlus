import { useId } from 'react'
import { parseSpeedLimit, type SpeedDraft, type SpeedUnit } from '@/lib/speed'
import { Select } from './select'

export function SpeedUnitSelect({ label, value, onChange }: {
  label: string; value: SpeedUnit; onChange: (unit: SpeedUnit) => void
}) {
  return <Select<SpeedUnit> variant="embedded" aria-label={label} value={value} onValueChange={onChange}
    options={[{ value: 'KiB/s', label: 'KiB/s' }, { value: 'MiB/s', label: 'MiB/s' }]} />
}

interface SpeedLimitProps {
  label: string
  value: SpeedDraft
  onChange: (draft: SpeedDraft) => void
  autoFocus?: boolean
}

export function SpeedLimitField({ label, value, onChange, autoFocus }: SpeedLimitProps) {
  const id = useId()
  return <div className="field">
    <label htmlFor={id}>{label}</label>
    <div className="speed-field flex">
      <input id={id} inputMode="decimal" autoComplete="off" autoFocus={autoFocus}
        onFocus={event => event.currentTarget.select()} placeholder="0 表示不限速"
        aria-invalid={parseSpeedLimit(value) === null} aria-describedby={`${id}-hint`}
        value={value.amount} onChange={event => onChange({ ...value, amount: event.target.value })} />
      <SpeedUnitSelect label="限速单位" value={value.unit} onChange={unit => onChange({ ...value, unit })} />
    </div>
    <p id={`${id}-hint`} className="text-xs font-normal text-muted">0 不限速，范围 1 KiB/s 至 10 GiB/s</p>
  </div>
}
