import * as Dialog from '@radix-ui/react-dialog'
import { useState, type FormEvent } from 'react'
import { ArrowDown, ArrowUp, BellRing, Download, FileArchive, FolderInput, FolderOpen, HardDrive, PencilLine, ShieldCheck, Trash2, Workflow as FlowIcon, X } from 'lucide-react'
import { Button, IconButton } from '@/components/ui/button'
import { Failure, Switch } from '@/features/centers/shared'
import { t } from '@/i18n'
import { errorText } from '@/lib/utils'
import { pickDirectory } from './model'
import { kindLabel, kinds, reordered, workflowInput, type Workflow, type Kind } from './workflow'

export const stepIcons = { verify: ShieldCheck, extract: FileArchive, rename: PencilLine, move: FolderInput, sync: HardDrive }

function hint(kind: Kind) {
  switch (kind) {
    case 'verify': return t('比对已保存的校验值或分块记录。')
    case 'extract': return t('ZIP、7Z 或 RAR。解压到同级 .extracted 目录，后续步骤仍处理压缩包。')
    case 'rename': return t('模板需含 {name}，以 {ext} 结尾，可加入 {date}')
    case 'move': return t('移动原文件，并更新任务路径。')
    case 'sync': return t('复制到已挂载的 NAS 目录，保留本地文件。')
  }
}

export function WorkflowEditor({ initial, onCancel, onSave }: {
  initial?: Workflow
  onCancel: () => void
  onSave: (rule: Workflow) => Promise<void>
}) {
  const [opener] = useState(() => document.activeElement)
  const [draft, setDraft] = useState<Workflow>(initial ?? {
    name: '', extensions: [], enabled: false, notifyFailure: false, steps: [{ kind: 'verify' }],
  })
  const [types, setTypes] = useState(draft.extensions.join(', '))
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const { steps } = draft
  function update(patch: Partial<Workflow>) {
    setError('')
    setDraft(prev => ({ ...prev, ...patch }))
  }
  function changeValue(kind: Kind, value: string) {
    update({ steps: steps.map(step => step.kind === kind ? { kind, value } : step) })
  }
  async function pick(kind: Kind) {
    setBusy(true)
    try {
      const path = await pickDirectory()
      if (path) changeValue(kind, path)
    } catch (e) { setError(errorText(e)) } finally { setBusy(false) }
  }
  async function save(event: FormEvent) {
    event.preventDefault()
    if (busy) return
    setBusy(true)
    try { await onSave(workflowInput(draft, types)) }
    catch (e) { setError(t(errorText(e))) } finally { setBusy(false) }
  }
  return <Dialog.Root open onOpenChange={open => { if (!open && !busy) onCancel() }}>
    <Dialog.Portal>
      <Dialog.Overlay className="dialog-overlay" />
      <Dialog.Content className="dialog automation-editor workflow-editor" data-wide onPointerDownOutside={e => e.preventDefault()}
        onKeyDown={e => e.stopPropagation()} onCloseAutoFocus={e => { e.preventDefault(); if (opener instanceof HTMLElement) opener.focus() }}>
        <form onSubmit={save} noValidate>
          <div className="dialog-header flex items-center gap-2.5">
            <FlowIcon size={18} className="text-brand" />
            <Dialog.Title>{initial ? '编辑工作流' : '新建工作流'}</Dialog.Title>
            <IconButton className="ml-auto" label="关闭对话框" size="xs" disabled={busy} onClick={onCancel}><X size={16} /></IconButton>
          </div>
          <div className="dialog-body">
            <Dialog.Description className="automation-hint mb-3">从上到下执行，不覆盖已有文件。失败时停止，已完成的步骤不会撤销。</Dialog.Description>
            <fieldset disabled={busy} className="automation-fields">
              <div className="automation-pair">
                <label className="field">工作流名称<input value={draft.name} maxLength={60} placeholder="例如：整理安装包" onChange={e => update({ name: e.target.value })} /></label>
                <label className="field">文件类型（扩展名）<input value={types} autoComplete="off" placeholder="zip, 7z, rar" onChange={e => { setTypes(e.target.value); setError('') }} /></label>
              </div>
              <div className="workflow-start"><Download size={16} />下载完成<span>{types || '请指定扩展名'}</span></div>
              <ol className="workflow-steps" aria-label="执行顺序">
                {steps.map(({ kind, value }, i) => {
                  const Icon = stepIcons[kind], label = kindLabel(kind)
                  return <li key={kind}>
                    <span className="automation-rank">{String(i + 1).padStart(2, '0')}</span>
                    <div className="min-w-0">
                      <div className="flex items-center gap-2">
                        <Icon size={15} className="text-brand" /><strong className="mr-auto">{label}</strong>
                        <div className="automation-controls">
                          <IconButton label={`上移：${label}`} size="xs" disabled={i === 0} onClick={() => update({ steps: reordered(steps, i, i - 1) })}><ArrowUp size={14} /></IconButton>
                          <IconButton label={`下移：${label}`} size="xs" disabled={i === steps.length - 1} onClick={() => update({ steps: reordered(steps, i, i + 1) })}><ArrowDown size={14} /></IconButton>
                          <IconButton label={`删除：${label}`} size="xs" onClick={() => update({ steps: steps.filter(s => s.kind !== kind) })}><Trash2 size={14} /></IconButton>
                        </div>
                      </div>
                      <p className="automation-hint">{hint(kind)}</p>
                      {kind === 'rename' && <div className="field mt-2"><input aria-label="重命名模板" value={value ?? ''} onChange={e => changeValue(kind, e.target.value)} /></div>}
                      {(kind === 'move' || kind === 'sync') && <div className="field mt-2"><div className="flex gap-2">
                        <input readOnly aria-label={label} placeholder="选择目录" title={value} value={value ?? ''} />
                        <Button variant="outline" size="sm" onClick={() => void pick(kind)}><FolderOpen size={15} />选择目录</Button>
                      </div></div>}
                    </div>
                  </li>
                })}
              </ol>
              <section className="automation-presets">
                <strong>添加步骤</strong>
                {kinds.map(kind => {
                  const Icon = stepIcons[kind]
                  return <Button key={kind} size="sm" variant="outline" disabled={steps.some(s => s.kind === kind)}
                    onClick={() => update({ steps: [...steps, kind === 'rename' ? { kind, value: '{date}-{name}{ext}' } : { kind }] })}>
                    <Icon size={14} />{kindLabel(kind)}
                  </Button>
                })}
              </section>
              <div className="workflow-notify">
                <BellRing size={15} /><span>失败通知</span><small className="automation-hint">需开启系统通知</small>
                <Switch label="失败通知" checked={draft.notifyFailure} onChange={notifyFailure => update({ notifyFailure })} />
              </div>
            </fieldset>
          </div>
          <Failure message={error} />
          <div className="dialog-footer flex items-center gap-2.5">
            <Switch label="启用此项" disabled={busy} checked={draft.enabled} onChange={enabled => update({ enabled })} />
            <span className="mr-auto">启用此项</span>
            <Button variant="outline" disabled={busy} onClick={onCancel}>取消</Button>
            <Button type="submit" disabled={busy}>保存</Button>
          </div>
        </form>
      </Dialog.Content>
    </Dialog.Portal>
  </Dialog.Root>
}
