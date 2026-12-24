import { Call } from '@wailsio/runtime'
import type { Status } from '@/types/task'

export interface FleetNode {
  id: string
  kind: 'computer' | 'server' | 'nas'
  name: string
  origin: string
  hasToken: boolean
}

export interface RemoteTask {
  id: string
  name: string
  status: Status
  downloaded: number
  total: number
  speed: number
}

export type RemoteAction = 'pause' | 'resume' | 'retry'

export type SearchKind = 'tasks' | 'files'
export interface SearchGroup {
  nodeId: string
  matches: RemoteTask[]
  count: number
  error?: string
}
export interface RelaySource {
  id: string
  version: string
  name: string
  status: Status
  host: string
}
export type RelayRequest = ({ taskId: string; version: string } | { url: string }) & { paused: boolean }
export interface RelayPreview {
  id: string
  nodeId: string
  name: string
  host: string
  paused: boolean
}

type Cancellable<T> = Promise<T> & { cancel?: () => void | PromiseLike<void> }

// Local relay sources are a display-only projection. Never submit a task
// object, node address or credentials with a search or a relay approval.
export const fleet = {
  nodes: (): Promise<FleetNode[]> => Call.ByName('main.TaskService.FleetNodes'),
  add: (name: string, kind: string, origin: string, token: string): Promise<FleetNode> =>
    Call.ByName('main.TaskService.FleetAdd', name, kind, origin, token),
  token: (id: string, token: string): Promise<FleetNode> => Call.ByName('main.TaskService.FleetToken', id, token),
  remove: (id: string): Promise<void> => Call.ByName('main.TaskService.FleetRemove', id),
  tasks: (id: string): Cancellable<RemoteTask[]> => Call.ByName('main.TaskService.FleetTasks', id),
  search: (ids: string[], query: string, kind: SearchKind): Cancellable<SearchGroup[]> =>
    Call.ByName('main.TaskService.FleetSearch', ids, query, kind),
  sources: (): Promise<RelaySource[]> => Call.ByName('main.TaskService.FleetRelaySources'),
  preview: (id: string, input: RelayRequest): Promise<RelayPreview> =>
    Call.ByName('main.TaskService.FleetRelayPreview', id, input),
  resolve: (id: string, reviewId: string, accept: boolean): Promise<void> =>
    Call.ByName('main.TaskService.FleetRelayResolve', id, reviewId, accept),
  action: (id: string, task: string, action: RemoteAction): Promise<void> =>
    Call.ByName('main.TaskService.FleetAction', id, task, action),
}

// Never put raw bridge/transport errors in component state or notifications.
export function problemCode(error: unknown) {
  const code = error instanceof Error ? error.message : error
  return typeof code === 'string' && /^fleet\.[a-zA-Z]{1,16}$/.test(code) ? code : 'fleet.unknown'
}
