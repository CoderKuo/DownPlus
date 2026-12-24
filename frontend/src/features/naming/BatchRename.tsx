import { useEffect, useRef, useState } from 'react'
import { ArrowRight, CircleAlert, LoaderCircle, RefreshCw, TextCursorInput } from 'lucide-react'
import { Button, IconButton } from '@/components/ui/button'
import { FormDialog } from '@/components/ui/dialog'
import { Select } from '@/components/ui/select'
import { DatePicker } from '@/components/ui/time-picker'
import { localDate, validDate } from '@/lib/local-time'
import { errorText } from '@/lib/utils'
import { clearSelection, notify, setView, useView } from '@/stores/view'
import { naming, type RenameRow, type RenameRule } from './service'
import './naming.css'

function defaultRule(): RenameRule {
  const date = localDate(new Date())
  return { template: '{n} - {name}{ext}', pattern: '', replacement: '', start: 1, digits: 2, date }
}

function Problem({ problem }: Pick<RenameRow, 'problem'>) {
  return <span className="naming-problem">
    <CircleAlert size={13} />
    {problem === 'busy' ? '请先暂停任务' : problem === 'bt' ? 'BT 目录不支持改名'
      : problem === 'file' ? '文件缺失或无法确认归属' : problem === 'missing' ? '任务已移除或在回收站中'
        : problem === 'invalid' ? '名称无效或过长' : problem === 'duplicate' ? '本批次重名'
          : problem === 'occupied' ? '目标已被占用' : problem === 'changed' ? '任务已变化，请重新预览' : '改名失败，请检查文件和目录'}
  </span>
}

function RenameFields({ rule, change }: { rule: RenameRule; change: (value: RenameRule) => void }) {
  const field = useRef<HTMLInputElement>(null)
  function insert(token: string) {
    const input = field.current!
    const start = input.selectionStart ?? rule.template.length
    const end = input.selectionEnd ?? start
    change({ ...rule, template: rule.template.slice(0, start) + token + rule.template.slice(end) })
    requestAnimationFrame(() => {
      input.focus()
      input.setSelectionRange(start + token.length, start + token.length)
    })
  }
  return <div className="rename-fields">
    <label className="field">文件名模板
      <input ref={field} value={rule.template} spellCheck={false} maxLength={512} autoComplete="off"
        onChange={event => change({ ...rule, template: event.target.value })} />
    </label>
    <div className="rename-tokens" role="group" aria-label="插入模板字段">
      <Button variant="ghost" size="sm" onClick={() => insert('{name}')}>原名<code>{'{name}'}</code></Button>
      <Button variant="ghost" size="sm" onClick={() => insert('{ext}')}>扩展名<code>{'{ext}'}</code></Button>
      <Button variant="ghost" size="sm" onClick={() => insert('{n}')}>序号<code>{'{n}'}</code></Button>
      <Button variant="ghost" size="sm" onClick={() => insert('{date}')}>日期<code>{'{date}'}</code></Button>
    </div>
    <div className="grid grid-cols-2 gap-3">
      <label className="field">正则表达式（可选）
        <input spellCheck={false} autoComplete="off" maxLength={512} placeholder="^IMG_(.*)$" value={rule.pattern}
          onChange={event => change({ ...rule, pattern: event.target.value })} />
      </label>
      <label className="field">替换为
        <input spellCheck={false} autoComplete="off" maxLength={256} placeholder="Photo-$1" value={rule.replacement}
          onChange={event => change({ ...rule, replacement: event.target.value })} />
      </label>
    </div>
    <p className="text-xs text-muted">正则只替换不含扩展名的原名，支持 $1 等分组引用。扩展名包含点号。</p>
    <div className="rename-options">
      <label className="field">起始序号
        <input type="number" min={0} max={999999} value={Number.isNaN(rule.start) ? '' : rule.start}
          onChange={event => change({ ...rule, start: event.target.valueAsNumber })} />
      </label>
      <label className="field">序号位数
        <Select value={rule.digits} onValueChange={digits => change({ ...rule, digits })}
          options={[1, 2, 3, 4, 5, 6, 7, 8].map(n => ({ value: n, label: '1'.padStart(n, '0') }))} />
      </label>
      <DatePicker label="模板日期" value={rule.date} onChange={date => change({ ...rule, date })} />
    </div>
  </div>
}

interface Preview { rule: RenameRule; rows: RenameRow[]; error?: string }

export function BatchRename({ ids }: { ids: string[] }) {
  const [rule, setRule] = useState(defaultRule)
  const [preview, setPreview] = useState<Preview>()
  const [failure, setFailure] = useState<RenameRow>()
  const tooMany = ids.length > 100
  const invalidStart = !Number.isInteger(rule.start) || rule.start < 0 || rule.start > 999999
  const invalidDate = (rule.date !== '' || rule.template.includes('{date}')) && !validDate(rule.date)
  const current = preview?.rule === rule ? preview : undefined
  const rows = current?.rows ?? []
  const conflicts = rows.filter(row => row.problem).length
  const changed = rows.filter(row => !row.problem && row.before !== row.after).length
  useEffect(() => {
    if (tooMany || invalidStart || invalidDate) return
    let disposed = false
    const timer = window.setTimeout(async () => {
      try {
        const result = await naming.preview(ids, rule)
        if (result?.length !== ids.length || !result.every((row, i) => row.id === ids[i])) throw new Error('无法生成预览，请重新检查。')
        if (!disposed) setPreview({ rule, rows: result })
      } catch (error) {
        if (!disposed) setPreview({ rule, rows: [], error: errorText(error) })
      }
    }, 180)
    return () => { disposed = true; clearTimeout(timer) }
  }, [ids, rule, tooMany, invalidStart, invalidDate])

  function change(next: RenameRule) {
    setFailure(undefined)
    setRule(next)
  }
  async function submit(): Promise<void | false> {
    const { selected, busy, batchBusy } = useView.getState()
    if (batchBusy || !ids.every(id => selected.has(id) && !busy[id])) throw new Error('选区已变化或任务忙，请重新选择。')
    setView({ batchBusy: true })
    try {
      const result = await naming.rename(rule, rows)
      if (!result?.renamed) throw new Error('未收到改名结果，请检查任务列表。')
      if (result.failed) {
        const row = rows.find(item => item.id === result.failed)!
        if (!result.renamed.length) {
          setFailure({ ...row, problem: result.problem })
          return false
        }
        const completed = new Set(result.renamed)
        setView(state => ({ selected: new Set([...state.selected].filter(id => !completed.has(id))), anchor: null }))
        notify(`已改名 ${completed.size} 项，在“${row.before}”处停止。请检查文件并重新预览剩余任务。`, true)
        return
      }
      clearSelection()
      notify(`已重命名 ${result.renamed.length} 项。`)
    } finally {
      setView({ batchBusy: false })
    }
  }

  if (tooMany) return <FormDialog title="批量重命名" Icon={TextCursorInput} description="每批最多重命名 100 项，请分批选择。"
    submit="确认重命名" disabled onSubmit={submit}>{null}</FormDialog>
  return <FormDialog title="批量重命名" Icon={TextCursorInput} description="按列表顺序预览并确认新名称。" wide
    submit={`确认重命名（${changed}）`} disabled={!changed || !!conflicts || !!failure || invalidStart || invalidDate} onSubmit={submit}>
    <div className="batch-rename">
      <RenameFields rule={rule} change={change} />
      <div className="naming-summary">
        <strong>改名预览</strong>
        <div role="status" className="flex items-center gap-1.5 text-xs tabular-nums">
          {invalidStart ? <span className="text-danger">起始序号应为 0 到 999999</span>
            : invalidDate ? <span className="text-danger">请输入有效的模板日期。</span>
            : !current ? <><LoaderCircle className="animate-spin" size={14} />检查中…</>
            : !!rows.length && (conflicts ? <span className="text-danger">{`${conflicts} 项冲突`}</span> : <span>{`将改名 ${changed} 项，保留 ${rows.length - changed} 项`}</span>)}
          <IconButton size="xs" label="重新预览" onClick={() => change({ ...rule })}><RefreshCw size={14} /></IconButton>
        </div>
      </div>
      {current?.error && <p className="text-danger" role="alert">{current.error}</p>}
      {failure && <div className="naming-failure" role="alert"><b>{failure.before}</b><Problem problem={failure.problem} /></div>}
      {!!preview?.rows.length && <ol className="rename-diff" aria-label="改名预览" aria-busy={!current}>
        {preview.rows.map((row, i) => <li key={row.id} data-conflict={!!row.problem}>
          <span className="naming-index">{String(i + 1).padStart(2, '0')}</span>
          <span className="rename-from" title={row.before}>{row.before || '—'}</span>
          <ArrowRight size={14} className="text-muted" />
          <div className="rename-to">
            <span title={row.after}>{row.after || '—'}</span>
            {row.problem ? <Problem problem={row.problem} /> : row.before === row.after && <span className="text-xs text-muted">名称不变</span>}
          </div>
        </li>)}
      </ol>}
      <p className="mt-2 text-xs text-muted">按列表顺序编号。确认后会校验并重命名已完成的文件，不覆盖已有文件。</p>
    </div>
  </FormDialog>
}
