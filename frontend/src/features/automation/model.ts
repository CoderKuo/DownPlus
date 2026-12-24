import { Call } from '@wailsio/runtime'
import { parseSpeedLimit, speedDraft, speedError, type SpeedDraft } from '@/lib/speed'

export interface Action {
  maxConnections: number
  speedLimit: number
  directory: string
  priority: number
}

export interface Rule {
  enabled: boolean
  name: string
  domain: string
  extensions: string[]
  minBytes: number
  maxBytes: number
  action: Action
}

export interface Schedule {
  enabled: boolean
  weekdays: number[]
  start: string
  end: string
  speedLimit: number
}

export interface Config { sites: Rule[]; schedules: Schedule[]; rules: Rule[] }
export interface View { config: Config; regularLimit: number; active: number }
export type Section = keyof Config
export type Entry = Rule | Schedule

export interface Step {
  label: string
  site: boolean
  state: 'disabled' | 'domain' | 'type' | 'size' | 'unknown' | 'matched'
  changes: { field: 'connections' | 'directory' | 'speed' | 'priority'; owner: number }[]
}
export interface Preview { action: Action; steps: Step[] }

export const loadAutomation = (): Promise<View> => Call.ByName('main.TaskService.GetAutomation')
export const saveAutomation = (config: Config): Promise<View> => Call.ByName('main.TaskService.SaveAutomation', config)
export const previewAutomation = (url: string, name: string, size: number, manual: Action): Promise<Preview> =>
  Call.ByName('main.TaskService.PreviewAutomation', { url, name, ...manual }, size)
export const pickDirectory = (): Promise<string> => Call.ByName('main.TaskService.PickDirectory')

export const MiB = 1024 * 1024
export const days = [1, 2, 3, 4, 5, 6, 0]
export function dayLabels() {
  const format = new Intl.DateTimeFormat('zh-CN', { weekday: 'short', timeZone: 'UTC' })
  return Array.from({ length: 7 }, (_, i) => format.format(Date.UTC(2025, 0, 5 + i)))
}

export function parseSize(value: string, preview = false) {
  const text = value.trim()
  if (!text) return preview ? -1 : 0
  if (text.length <= 48 && /^(?:\d+(?:\.\d*)?|\.\d+)$/.test(text)) {
    const [whole, fraction = ''] = text.split('.')
    const numerator = BigInt(`${whole}${fraction}`) * BigInt(MiB)
    const scale = 10n ** BigInt(fraction.length)
    const bytes = Number(numerator / scale)
    if (numerator % scale === 0n && Number.isSafeInteger(bytes) && (preview || bytes > 0)) return bytes
  }
  throw new Error('请填写有效的 MiB 数值，换算后须为整数个字节。')
}

export interface ActionDraft { connections: string; speed: SpeedDraft; priority: number; directory: string }
export function actionDraft(action?: Action): ActionDraft {
  return {
    connections: action?.maxConnections ? String(action.maxConnections) : '',
    speed: action?.speedLimit ? speedDraft(action.speedLimit) : { amount: '', unit: 'MiB/s' },
    priority: action?.priority ?? 0, directory: action?.directory ?? '',
  }
}

export function parseAction(draft: ActionDraft): Action {
  const { connections, speed, priority, directory } = draft
  const maxConnections = Number(connections.trim())
  if (connections.trim() && (!/^\d+$/.test(connections.trim()) || maxConnections < 1 || maxConnections > 64)) {
    throw new Error('连接数应为 1 至 64 的整数，或留空。')
  }
  const speedLimit = speed.amount.trim() ? parseSpeedLimit(speed) : 0
  if (speedLimit === null) throw new Error(speedError)
  return { maxConnections, speedLimit, priority, directory: directory.trim() }
}
