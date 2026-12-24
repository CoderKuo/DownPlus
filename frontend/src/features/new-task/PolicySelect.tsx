import { policies } from '@/lib/tasks'
import type { Policy } from '@/types/task'

export function PolicySelect({ policy, onChange, batch = false }: { policy: Policy; onChange: (value: Policy) => void; batch?: boolean }) {
  return <fieldset className="policy-select">
    <legend>续传模式</legend>
    <div className="segmented">
      {(Object.keys(policies) as Policy[]).map(key => <label key={key}>
        <input type="radio" name="policy" value={key} checked={key === policy}
          onChange={() => onChange(key)} />
        {policies[key].name}
      </label>)}
    </div>
    <p>{batch && policy === 'relaxed' ? '放宽续传条件，可能增加文件损坏的风险。' : policies[policy].description}</p>
  </fieldset>
}
