import { Call } from '@wailsio/runtime'

export interface Preview {
  id: string
  name: string
  kind: 'txt' | 'torrent'
  count: number
  origin: string
}

export interface WatchStatus {
  directory: string
  enabled: boolean
  waiting: number
  invalid: number
  pending: Preview[]
  warning: '' | 'settings' | 'read' | 'directory' | 'history' | 'limit'
}

export interface TransferReport {
  name: string
  bytes: number
  blocks: number
  skipped: number
}

function call<T = void>(method: string, ...args: unknown[]): Promise<T> {
  return Call.ByName(`main.TaskService.${method}`, ...args)
}

// Neither paths nor package bytes can be supplied by the webview. All
// destinations and the watch root are chosen through OS pickers.
export const bridge = {
  status: () => call<WatchStatus>('WatchFolderStatus'),
  choose: () => call('ChooseWatchFolder'),
  enable: (enabled: boolean) => call('EnableWatchFolder', enabled),
  review: (id: string, accept: boolean) => call<number>('ReviewWatched', id, accept),
  save: (id: string) => call<TransferReport | null>('ExportMigration', id),
  load: () => call<TransferReport | null>('ImportMigration'),
}
