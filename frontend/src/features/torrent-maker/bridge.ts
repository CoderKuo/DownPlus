import { Call } from '@wailsio/runtime'

export type Source = { id: string; name: string; directory: boolean }
export type MakerStatus = Source & {
  phase: 'idle' | 'scanning' | 'hashing' | 'seeding' | 'done' | 'cancelled' | 'failed'
  files: number; size: number; done: number; pieceLength: number; pieces: number
  output: string; hash: string; magnet: string; uploaded: number; peers: number
  issue?: 'source' | 'changed' | 'empty' | 'limit' | 'output' | 'seed'
}

export function active({ phase }: MakerStatus) {
  return phase === 'scanning' || phase === 'hashing' || phase === 'seeding'
}

// Both pickers are native. Only opaque choices and display names reach the webview.
export const bridge = {
  pick: (folder: boolean): Promise<Source | null> => Call.ByName('main.TaskService.TorrentMakerPick', folder),
  start: (id: string, trackers: string, seed: boolean): Promise<MakerStatus | null> =>
    Call.ByName('main.TaskService.TorrentMakerStart', id, trackers, seed),
  status: (): Promise<MakerStatus> => Call.ByName('main.TaskService.TorrentMakerStatus'),
  stop: (id: string): Promise<MakerStatus> => Call.ByName('main.TaskService.TorrentMakerStop', id),
}
