import { Call } from '@wailsio/runtime'
import type { Input, TorrentInfo } from '@/types/task'

export interface ResourceFormat {
  id: string
  quality: string
  extension: string
  audio?: string
  subtitle?: string
  url?: string
  size?: number
}

export interface Resolution {
  kind: string
  name: string
  size: number
  torrent?: TorrentInfo
  inputs?: Input[]
  formats?: ResourceFormat[]
  pluginId?: string
}

export const resolver = {
  PickTorrent: (): Promise<string> => Call.ByName('main.TaskService.PickTorrent'),
  Resolve: (raw: string): Promise<Resolution> & { cancel?: () => void | PromiseLike<void> } => Call.ByName('main.TaskService.Resolve', raw),
  SetPassword: (raw: string, username: string, password: string): Promise<void> =>
    Call.ByName('main.TaskService.SetPassword', raw, username, password),
}
