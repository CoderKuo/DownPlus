import * as Dialog from '@radix-ui/react-dialog'
import { useState, type FormEvent } from 'react'
import { CircleAlert, Clock3, Globe2, ListFilter, X } from 'lucide-react'
import { Button, IconButton } from '@/components/ui/button'
import { SpeedLimitField } from '@/components/ui/SpeedLimitField'
import { TimePicker } from '@/components/ui/time-picker'
import { validTime } from '@/lib/local-time'
import { Switch } from '@/features/centers/shared'
import { parseSpeedLimit, speedDraft, speedError } from '@/lib/speed'
import { errorText } from '@/lib/utils'
import { ActionFields } from './Actions'
import { actionDraft, dayLabels, days, MiB, parseAction, parseSize, type Entry, type Section } from './model'

interface EditorProps {
  section: Section
  entry?: Entry
  onSave: (entry: Entry) => Promise<void>
  onCancel: () => void
}

export function Editor({ section, entry, onSave, onCancel }: EditorProps) {
  const schedule = entry && 'weekdays' in entry ? entry : undefined
  const rule = entry && 'action' in entry ? entry : undefined
  const timed = section === 'schedules', site = section === 'sites'
  const [opener] = useState(() => document.activeElement)
  const [error, setError] = useState('')
  const [pending, setPending] = useState(false)
  const [picking, setPicking] = useState(false)
  const [enabled, setEnabled] = useState(entry?.enabled ?? true)
  const [weekdays, setWeekdays] = useState(schedule?.weekdays ?? days.slice(0, 5))
  const [start, setStart] = useState(schedule?.start ?? '22:00')
  const [end, setEnd] = useState(schedule?.end ?? '07:00')
  const [speed, setSpeed] = useState(() => speedDraft(schedule?.speedLimit ?? MiB))
  const [name, setName] = useState(rule?.name ?? '')
  const [domain, setDomain] = useState(rule?.domain ?? '')
  const [types, setTypes] = useState(rule?.extensions.join(', ') ?? '')
  const [min, setMin] = useState(rule?.minBytes ? String(rule.minBytes / MiB) : '')
  const [max, setMax] = useState(rule?.maxBytes ? String(rule.maxBytes / MiB) : '')
  const [draft, setDraft] = useState(() => actionDraft(rule?.action))
  const busy = pending || picking
  const labels = dayLabels()
  const Icon = timed ? Clock3 : site ? Globe2 : ListFilter

  function build(): Entry {
    if (timed) {
      if (!weekdays.length) throw new Error('请选择至少一个开始日。')
      if (!start || !end || start === end) throw new Error('请选择不同的开始和结束时间。')
      if (!validTime(start) || !validTime(end)) throw new Error('请使用 HH:mm 格式输入有效时间。')
      const speedLimit = parseSpeedLimit(speed)
      if (speedLimit === null) throw new Error(speedError)
      return { enabled, weekdays: days.filter(day => weekdays.includes(day)), start, end, speedLimit }
    }
    if (site && !domain.trim()) throw new Error('请填写站点域名。')
    if (!site && !name.trim()) throw new Error('请填写下载规则名称。')
    const extensions = types.split(/[,，\s]+/).filter(Boolean)
    const minBytes = parseSize(min), maxBytes = parseSize(max)
    if (!domain.trim() && !extensions.length && !minBytes && !maxBytes) throw new Error('请至少设置一个匹配条件。')
    if (maxBytes && minBytes > maxBytes) throw new Error('最小值不能大于最大值。')
    const action = parseAction(draft)
    if (!action.directory && !action.priority && !action.speedLimit && !action.maxConnections) throw new Error('请至少设置一项规则动作。')
    return { enabled, name: name.trim(), domain: domain.trim(), extensions, minBytes, maxBytes, action }
  }

  async function submit(event: FormEvent) {
    event.preventDefault()
    if (busy) return
    setPending(true)
    setError('')
    try {
      await onSave(build())
    } catch (e) {
      setError(errorText(e))
    } finally {
      setPending(false)
    }
  }

  return <Dialog.Root open onOpenChange={open => { if (!open && !busy) onCancel() }}>
    <Dialog.Portal>
      <Dialog.Overlay className="dialog-overlay" />
      <Dialog.Content className="dialog automation-editor" data-wide onPointerDownOutside={e => e.preventDefault()}
        onKeyDown={e => e.stopPropagation()} onCloseAutoFocus={e => { e.preventDefault(); if (opener instanceof HTMLElement) opener.focus() }}>
        <form onSubmit={submit} onInput={() => setError('')} noValidate>
          <div className="dialog-header flex items-center gap-2.5">
            <Icon size={18} className="text-brand" />
            <Dialog.Title>{timed ? entry ? '编辑时段' : '添加时段' : site ? entry ? '编辑站点' : '添加站点' : entry ? '编辑规则' : '添加规则'}</Dialog.Title>
            <IconButton label="关闭对话框" size="xs" className="ml-auto" disabled={busy} onClick={onCancel}><X size={16} /></IconButton>
          </div>
          <div className="dialog-body">
            <Dialog.Description className="automation-hint mb-3">
              {timed ? '按本地时间执行。结束早于开始时，时段持续到次日。' : site ? '仅对该站点的新任务生效。子域名请使用 *.example.org，主域名需单独添加。' : '填写的条件需同时满足。文件类型按最终文件名的扩展名匹配。'}
            </Dialog.Description>
            <fieldset className="automation-fields" disabled={busy}>
              {timed ? <>
                <fieldset>
                  <legend className="mb-2 font-medium">开始日</legend>
                  <div className="automation-days">
                    {days.map(day => <button type="button" key={day} aria-pressed={weekdays.includes(day)} onClick={() => {
                      setWeekdays(weekdays.includes(day) ? weekdays.filter(d => d !== day) : [...weekdays, day]); setError('')
                    }}>{labels[day]}</button>)}
                  </div>
                </fieldset>
                <div className="automation-pair">
                  <TimePicker label="开始时间" value={start} onChange={setStart} />
                  <TimePicker label="结束时间" value={end} onChange={setEnd} />
                </div>
                {validTime(start) && validTime(end) && start > end && <p className="automation-next">跨午夜，次日 {end} 结束</p>}
                <SpeedLimitField label="时段全局限速" value={speed} onChange={setSpeed} />
              </> : <>
                {!site && <label className="field">规则名称
                  <input maxLength={60} value={name} onChange={e => setName(e.target.value)} placeholder="例如：大型压缩包" />
                </label>}
                <div className={site ? '' : 'automation-pair'}>
                  <label className="field">{site ? '站点域名' : '域名（可选）'}
                    <input value={domain} onChange={e => setDomain(e.target.value)} placeholder={site ? 'example.org' : '*.example.org'} autoComplete="off" spellCheck={false} />
                  </label>
                  {!site && <label className="field">文件类型（扩展名）
                    <input value={types} onChange={e => setTypes(e.target.value)} placeholder="zip, 7z, tar.gz" autoComplete="off" />
                  </label>}
                </div>
                {!site && <>
                  <div className="automation-pair">
                    <label className="field">最小值（MiB）<input placeholder="不限" inputMode="decimal" value={min} onChange={e => setMin(e.target.value)} /></label>
                    <label className="field">最大值（MiB）<input placeholder="不限" inputMode="decimal" value={max} onChange={e => setMax(e.target.value)} /></label>
                  </div>
                  <p className="automation-hint">大小范围包含边界。新建任务时请先解析 HTTP 文件；大小未知则跳过大小条件所在的规则。</p>
                </>}
                <ActionFields value={draft} onChange={next => { setDraft(next); setError('') }} site={site} onPicking={setPicking} />
              </>}
            </fieldset>
          </div>
          {error && <p role="alert" className="form-error flex items-start gap-2"><CircleAlert size={16} />{error}</p>}
          <div className="dialog-footer flex items-center gap-2.5">
            <Switch label="启用此项" disabled={busy} checked={enabled} onChange={setEnabled} />
            <span className="mr-auto">启用此项</span>
            <Button variant="outline" onClick={onCancel} disabled={busy}>取消</Button>
            <Button type="submit" disabled={busy}>保存</Button>
          </div>
        </form>
      </Dialog.Content>
    </Dialog.Portal>
  </Dialog.Root>
}
