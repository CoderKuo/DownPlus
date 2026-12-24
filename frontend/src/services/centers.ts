import { Call } from '@wailsio/runtime'
import { desktop } from './desktop'
import type { Locale } from '@/i18n'

export type { Locale }
export interface Settings {
  portable?: boolean
  directory: string
  concurrency: number
  tray: boolean
  notifications: boolean
  clipboard: boolean
  autoStart: boolean
  associations: boolean
  autoCategory: boolean
  locale: Locale
  uploadLimit: number
  seedRatio: number
}

export interface Plugin {
  id: string
  name: string
  description: string
  version: string
  type: string
  builtin: boolean
  enabled: boolean
  permissions: {
    network: string[]
    storage: boolean
    refresh: boolean
    task: boolean
    ui: boolean
    settings: boolean
  }
}

export interface Subscription {
  id: string
  url: string
  title: string
  error: string
  lastCheck: number
}

export interface CloudRequest {
  protocol: 's3' | 'webdav'
  action: 'list' | 'upload' | 'download' | 'move' | 'copy' | 'mkdir' | 'delete'
  url: string
  path: string
  destination: string
  username: string
  confirm: boolean
}
export interface CloudEntry { name: string; url: string; size: number; directory: boolean }
export interface Update { version: string; notes: string }

function call<T = void>(name: string, ...args: unknown[]): Promise<T> {
  return Call.ByName(`main.TaskService.${name}`, ...args)
}

export const centers = {
  Settings: () => call<Settings>('Settings'),
  SaveSettings: (settings: Settings) => call('SaveSettings', settings),
  PickDirectory: desktop.PickDirectory,
  CheckUpdate: () => call<Update>('CheckUpdate'),
  InstallUpdate: (version: string) => call('InstallUpdate', version),
  Plugins: () => call<Plugin[]>('Plugins'),
  SuggestName: (id: string, plugin: string) => call<string>('SuggestName', id, plugin),
  InstallPlugin: () => call('InstallPlugin'),
  EnablePlugin: (id: string, enabled: boolean) => call('EnablePlugin', id, enabled),
  UninstallPlugin: (id: string) => call('UninstallPlugin', id),
  Subscriptions: () => call<Subscription[]>('Subscriptions'),
  Subscribe: (url: string) => call('Subscribe', url),
  Unsubscribe: (id: string) => call('Unsubscribe', id),
  Poll: (id: string) => call('Poll', id),
  Cloud: (request: CloudRequest) => call<CloudEntry[]>('Cloud', request),
}
