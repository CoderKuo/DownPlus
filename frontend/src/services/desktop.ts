import { Call, Events, Window } from '@wailsio/runtime'
import type { Input, Policy, Progress, Snapshot } from '@/types/task'

function call<T = void>(method: string, ...args: unknown[]): Promise<T> {
  return Call.ByName(`main.TaskService.${method}`, ...args)
}

export interface TaskDetails {
  hasMore?: boolean
  blocks: { index: number; length: number }[]
  events: { at: number; message: string }[]
}

export interface TransferStats {
  mode: string; decision: string; ceiling: number; target: number
  mirrors: number; replaced: number; synced: number; cellBytes: number; cells?: string
}

export const desktop = {
  SetMaxConnections: (id: string, max: number) => call('SetMaxConnections', id, max),
  TransferStats: (id: string) => call<TransferStats>('TransferStats', id),
  List: () => call<Snapshot>('List'),
  Create: (input: Input) => call('Create', input),
  CreateBatch: (inputs: Input[]) => call('CreateBatch', inputs),
  SetGlobalSpeedLimit: (bytesPerSecond: number) => call('SetGlobalSpeedLimit', bytesPerSecond),
  SetSpeedLimit: (id: string, bytesPerSecond: number) => call('SetSpeedLimit', id, bytesPerSecond),
  Pause: (id: string) => call('Pause', id),
  Resume: (id: string) => call('Resume', id),
  Retry: (id: string) => call('Retry', id),
  Recheck: (id: string) => call('Recheck', id),
  TryResume: (id: string) => call('TryResume', id),
  UpdateURL: (id: string, url: string) => call('UpdateURL', id, url),
  SetPolicy: (id: string, policy: Policy) => call('SetPolicy', id, policy),
  Relocate: (id: string) => call('Relocate', id),
  Restart: (id: string) => call('Restart', id),
  Cancel: (id: string) => call('Cancel', id),
  FinishSeeding: (id: string) => call('FinishSeeding', id),
  Rename: (id: string, name: string) => call('Rename', id, name),
  SetPriority: (id: string, priority: -1 | 0 | 1) => call('SetPriority', id, priority),
  Schedule: (id: string, unixMillis: number) => call('Schedule', id, unixMillis),
  MoveBefore: (id: string, before: string) => call('MoveBefore', id, before),
  Trash: (id: string) => call('Trash', id),
  Restore: (id: string) => call('Restore', id),
  Remove: (id: string) => call('Remove', id),
  RemoveWithFile: (id: string) => call('RemoveWithFile', id),
  OpenFile: (id: string) => call('OpenFile', id),
  Details: (id: string) => call<TaskDetails>('Details', id),
  BlockPage: (id: string, first: number) => call<TaskDetails>('BlockPage', id, first),
  Export: (ids: string[]) => call('Export', ids),
  Import: () => call('Import'),
  PickDirectory: () => call<string>('PickDirectory'),
  OpenFolder: (id: string) => call('OpenFolder', id),
  onProgress: (listener: (progress: Progress) => void) =>
    Events.On('task:progress', event => listener(event.data)),
  Minimise: () => Window.Minimise(),
  ToggleMaximise: () => Window.ToggleMaximise(),
  Close: () => Window.Close(),
}
