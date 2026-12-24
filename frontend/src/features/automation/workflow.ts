import { t } from '@/i18n'

export const kinds = ['verify', 'extract', 'rename', 'move', 'sync'] as const
export type Kind = typeof kinds[number]
export interface WorkflowStep { kind: Kind; value?: string }
export interface Workflow {
  name: string
  enabled: boolean
  notifyFailure: boolean
  extensions: string[]
  steps: WorkflowStep[]
}
export interface WorkflowView {
  rules: Workflow[]
  pending: number
  recent: {
    name: string; file: string; started: number; status: 'running' | 'done' | 'failed' | 'cancelled'
    step: number; total: number; kind: Kind; problem?: string
  }[]
}

export function kindLabel(kind: Kind) {
  switch (kind) {
    case 'verify': return t('校验文件')
    case 'extract': return t('解压')
    case 'rename': return t('重命名')
    case 'move': return t('移动文件')
    case 'sync': return t('同步到 NAS')
  }
}

export function reordered<T>(items: T[], from: number, to: number) {
  if (from === to || from < 0 || to < 0 || from >= items.length || to >= items.length) return items
  const result = [...items]
  result.splice(to, 0, ...result.splice(from, 1))
  return result
}

export function workflowInput(draft: Workflow, types: string) {
  const extensions = [...new Set(types.split(/[,，\s]+/).filter(Boolean).map(ext => ext.toLowerCase().replace(/^\./, '')))]
  const name = draft.name.trim()
  if (!name) throw new Error(t('请填写工作流名称。'))
  if (!extensions.length || extensions.length > 20) throw new Error(t('请指定 1 至 20 个扩展名'))
  if (extensions.some(ext => !/^[a-z0-9][a-z0-9_+-]{0,19}(\.[a-z0-9][a-z0-9_+-]{0,19})?$/.test(ext))) {
    throw new Error(t('扩展名无效，请使用 zip、tar.gz 等格式'))
  }
  if (!draft.steps.length) throw new Error(t('请至少添加一个步骤'))
  for (const { kind, value } of draft.steps) {
    if (kind === 'extract' && extensions.some(ext => !/\.(zip|rar|7z)$/.test('.' + ext))) throw new Error(t('解压步骤仅支持 ZIP、7Z 和 RAR'))
    if (kind === 'rename' && (!value?.includes('{name}') || !value.endsWith('{ext}') || /[{}<>:"/\\|?*]/.test(value.slice(0, -5).replace(/\{(name|date)\}/g, '')))) {
      throw new Error(t('模板需含 {name}，以 {ext} 结尾，可加入 {date}'))
    }
    if ((kind === 'move' || kind === 'sync') && !value) throw new Error(t('请选择本机目录或已挂载的网络目录'))
  }
  return { ...draft, name, extensions }
}
