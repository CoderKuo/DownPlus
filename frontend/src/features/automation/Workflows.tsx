import { useEffect, useRef, useState } from 'react'
import { Call } from '@wailsio/runtime'
import { ArrowDown, ArrowUp, BellRing, CheckCircle2, ChevronRight, CircleAlert, Clock3, Download, LoaderCircle, Pencil, Plus, Trash2, Workflow as FlowIcon } from 'lucide-react'
import { Button, IconButton } from '@/components/ui/button'
import { Confirm, Failure, Loading, Switch } from '@/features/centers/shared'
import { getLocale, t } from '@/i18n'
import { errorText } from '@/lib/utils'
import { kindLabel, reordered, type Workflow, type WorkflowView } from './workflow'
import { WorkflowEditor, stepIcons } from './WorkflowEditor'
import './workflow.css'

function problemLabel(code: string) {
  switch (code) {
    case 'verify': return t('校验未通过，请检查文件及校验记录。')
    case 'changed': return t('任务或文件已变化。')
    case 'conflict': return t('目标已存在，未覆盖。')
    case 'missing': return t('需要安装 7-Zip。')
    case 'limit': return t('压缩包超过解压限制。')
    case 'unsafe': return t('压缩包包含不安全的内容。')
    case 'rename': return t('重命名失败，请检查模板及文件状态。')
    case 'retained': return t('已更新任务路径，但未能移除原文件，请手动检查')
    case 'destination': return t('请检查源文件、目标目录、同名冲突及写入权限。')
    default: return t('步骤执行失败。')
  }
}

function History({ view }: { view: WorkflowView }) {
  return <section className="workflow-history" aria-live="polite">
    <h3><Clock3 size={15} />本次运行记录{view.pending > 0 && <small>{t('等待执行 {0} 项', view.pending)}</small>}</h3>
    {view.recent.length === 0 && <p className="automation-hint">暂无执行记录</p>}
    {view.recent.map(({ name, started, file, step, total, status, kind, problem }, i) => <div className="workflow-run" key={`${started}-${i}`} data-status={status}>
      {status === 'running' ? <LoaderCircle className="animate-spin" size={16} /> : status === 'done' ? <CheckCircle2 size={16} /> : <CircleAlert size={16} />}
      <div className="automation-detail">
        <bdi>{file}</bdi> · <bdi>{name}</bdi>
        <p className="automation-hint">{step}/{total} · {kindLabel(kind)} · {status === 'failed' ? '已停止' : status === 'cancelled' ? '已取消' : status === 'done' ? '已完成' : '执行中'}</p>
        {problem && <p className="text-danger">{problemLabel(problem)}</p>}
      </div>
      <time>{new Date(started).toLocaleTimeString(getLocale())}</time>
    </div>)}
  </section>
}

export function Workflows() {
  const [view, setView] = useState<WorkflowView>()
  const [editing, setEditing] = useState<number>()
  const [remove, setRemove] = useState<number>()
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [readError, setReadError] = useState('')
  const version = useRef(0)
  const rules = view?.rules ?? []
  useEffect(() => {
    if (busy || editing !== undefined || remove !== undefined) return
    const request = ++version.current
    let timer: number
    async function poll() {
      try {
        const next: WorkflowView = await Call.ByName('main.TaskService.GetWorkflows')
        if (version.current === request) { setView(next); setReadError('') }
      } catch (e) {
        if (version.current === request) setReadError(t(errorText(e)))
      }
      if (version.current === request) timer = window.setTimeout(poll, 2500)
    }
    void poll()
    return () => { ++version.current; window.clearTimeout(timer) }
  }, [busy, editing, remove])
  async function commit(next: Workflow[]) {
    ++version.current
    setBusy(true)
    setError('')
    try {
      const saved: WorkflowView = await Call.ByName('main.TaskService.SaveWorkflows', next)
      setView(saved)
      setEditing(undefined)
      setReadError('')
    } finally { setBusy(false) }
  }
  function change(next: Workflow[]) {
    void commit(next).catch(e => setError(t(errorText(e))))
  }
  if (!view) return readError ? <Failure message={readError} /> : <Loading />
  return <>
    <div className="automation-bar">
      <div><strong>下载完成后</strong>
        <p className="automation-hint">仅处理新完成的非 BT 文件。按扩展名匹配首条已启用的工作流，匹配后跳过全局自动解压。</p>
      </div>
      <Button size="sm" disabled={busy || rules.length >= 32} onClick={() => setEditing(rules.length)}><Plus size={15} />新建工作流</Button>
    </div>
    <Failure message={error || readError} />
    {rules.length ? <ol aria-label="工作流优先级">
      {rules.map((rule, index) => <li className="automation-line" key={rule.name} data-enabled={rule.enabled}>
        <span className="automation-rank">{String(index + 1).padStart(2, '0')}</span>
        <div className="automation-detail">
          <h3>{rule.name}<small>{rule.extensions.join(' / ')}</small>{rule.notifyFailure && <BellRing size={12} aria-label="失败通知" />}</h3>
          <div className="automation-summary workflow-route"><Download size={14} />
            {rule.steps.map(({ kind, value }) => {
              const Icon = stepIcons[kind]
              return <span key={kind} title={value}><ChevronRight size={12} /><Icon size={13} />{kindLabel(kind)}</span>
            })}
          </div>
        </div>
        <div className="automation-controls">
          <Switch label={`启用：${rule.name}`} checked={rule.enabled} disabled={busy} onChange={enabled => change(rules.map((r, i) => i === index ? { ...r, enabled } : r))} />
          <IconButton label={`上移：${rule.name}`} size="xs" disabled={busy || !index} onClick={() => change(reordered(rules, index, index - 1))}><ArrowUp size={14} /></IconButton>
          <IconButton label={`下移：${rule.name}`} size="xs" disabled={busy || index === rules.length - 1} onClick={() => change(reordered(rules, index, index + 1))}><ArrowDown size={14} /></IconButton>
          <IconButton label={`编辑：${rule.name}`} size="xs" disabled={busy} onClick={() => setEditing(index)}><Pencil size={14} /></IconButton>
          <IconButton label={`删除：${rule.name}`} size="xs" disabled={busy} onClick={() => setRemove(index)}><Trash2 size={14} /></IconButton>
        </div>
      </li>)}
    </ol> : <div className="automation-empty">
      <FlowIcon size={24} /><strong>暂无工作流</strong><p>组合校验、解压、重命名、移动和同步步骤。</p>
    </div>}
    <History view={view} />
    {editing !== undefined && <WorkflowEditor initial={rules[editing]} onCancel={() => setEditing(undefined)}
      onSave={rule => { const next = rules.slice(); next[editing] = rule; return commit(next) }} />}
    {remove !== undefined && <Confirm danger title="删除工作流" submit="确认删除" description="将停止后续步骤，已完成的操作不会撤销。"
      onCancel={() => setRemove(undefined)} onConfirm={() => { setRemove(undefined); change(rules.filter((_, i) => i !== remove)) }}>{rules[remove]?.name}</Confirm>}
  </>
}
