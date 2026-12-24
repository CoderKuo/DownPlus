import { useState, type FormEvent } from 'react'
import { ChevronRight, ScanSearch } from 'lucide-react'
import { Button } from '@/components/ui/button'
import { Failure } from '@/features/centers/shared'
import { errorText } from '@/lib/utils'
import { ActionFields, Summary } from './Actions'
import { actionDraft, parseAction, parseSize, previewAutomation, type Preview, type Step } from './model'

function Trace({ step, rank }: { step: Step; rank: number }) {
  return <li className="automation-line" data-enabled={step.state === 'matched'}>
    <span className="automation-rank">{String(rank).padStart(2, '0')}</span>
    <div className="automation-detail">
      <h3>{step.label}<small>{step.site ? '站点规则' : '下载规则'}</small></h3>
      <div className="automation-summary">
        {step.state === 'disabled' && '已禁用'}
        {step.state === 'domain' && '域名不匹配'}
        {step.state === 'type' && '文件类型不匹配'}
        {step.state === 'size' && '大小不在范围内'}
        {step.state === 'unknown' && '大小未知，已跳过'}
        {step.changes.map(({ field, owner }) => <span key={field} className={owner === rank ? 'text-brand' : 'text-warning'}>
          {field === 'connections' ? '连接数' : field === 'speed' ? '限速' : field === 'directory' ? '目录' : '任务优先级'}
          {' · '}{owner === rank ? '生效' : !owner ? '手动设置优先' : `冲突，沿用第 ${owner} 项`}
        </span>)}
      </div>
    </div>
  </li>
}

export function RulePreview() {
  const [url, setUrl] = useState('')
  const [name, setName] = useState('')
  const [size, setSize] = useState('')
  const [manual, setManual] = useState(actionDraft())
  const [pending, setPending] = useState(false)
  const [picking, setPicking] = useState(false)
  const [error, setError] = useState('')
  const [preview, setPreview] = useState<Preview>()
  const busy = pending || picking
  function reset() { setPreview(undefined); setError('') }
  async function submit(e: FormEvent) {
    e.preventDefault()
    if (!url.trim() || busy) return
    reset()
    setPending(true)
    try {
      setPreview(await previewAutomation(url.trim(), name.trim(), parseSize(size, true), parseAction(manual)))
    } catch (e) {
      setError(errorText(e))
    } finally {
      setPending(false)
    }
  }
  return <div className="automation-preview">
    <p className="automation-hint">仅在本机模拟已保存的规则，不联网、不创建任务。留空大小时仅使用 5 分钟内主动解析的同一 HTTP 文件大小。</p>
    <form onSubmit={submit} onChange={reset} noValidate>
      <fieldset className="automation-fields" disabled={busy}>
        <label className="field">示例下载地址
          <input autoComplete="off" spellCheck={false} placeholder="https://example.org/archive.zip" value={url} onChange={e => setUrl(e.target.value)} />
        </label>
        <div className="automation-pair">
          <label className="field">文件名（可选）<input placeholder="从地址推断" value={name} onChange={e => setName(e.target.value)} /></label>
          <label className="field">文件大小（MiB）<input inputMode="decimal" placeholder="未知大小" value={size} onChange={e => setSize(e.target.value)} /></label>
        </div>
        <details>
          <summary><ChevronRight size={14} />模拟手动设置</summary>
          <ActionFields manual value={manual} onChange={next => { setManual(next); reset() }} onPicking={setPicking} />
        </details>
        <Button type="submit" className="self-start" disabled={!url.trim() || busy}><ScanSearch size={15} />预览匹配</Button>
      </fieldset>
    </form>
    <Failure message={error} />
    {preview && <section aria-label="匹配结果" aria-live="polite">
      <div className="automation-result">
        <strong>最终设置</strong>
        <Summary action={preview.action} full />
      </div>
      {preview.steps.length ? <ol>{preview.steps.map((step, i) => <Trace key={i} step={step} rank={i + 1} />)}</ol> : <p className="automation-hint">暂无可预览的规则。</p>}
    </section>}
  </div>
}
