export type Policy = 'smart' | 'strict' | 'relaxed'
export type Status = 'queued' | 'connecting' | 'downloading' | 'verifying' | 'pausing' | 'paused'
  | 'failed' | 'needs_action' | 'retry_wait' | 'completed'
  | 'cancelled' | 'scheduled' | 'seeding' | 'processing'
export type Issue = '' | 'conflict' | 'uncertain' | 'range' | 'auth' | 'missing' | 'digest' | 'network' | 'proxy' | 'certificate' | 'io'
  | 'torrent' | 'media' | 'expired' | 'protected' | 'ffmpeg'

export interface TorrentFile { index: number; path: string; size: number; downloaded: number; priority: number }
export interface TorrentInfo {
  hash: string; name: string; files: TorrentFile[]; trackers: string[]; peers: string[]
  pieces: number; completedPieces: number; seeds: number; leeches: number
}
export interface Input {
  url: string
  name: string
  directory: string
  expectedSHA256: string
  expectedSHA512: string
  policy: Policy
  maxConnections?: number // 0 自动，1 单流，其他值为并发请求上限。
  speedLimit?: number // 字节/秒，0 不限。
  startPaused?: boolean
  startAt?: number
  priority?: number
  mirrors?: string[]
  sameOriginOnly?: boolean
  sourceUrl?: string
  pluginId?: string
  username?: string
  hostKey?: string
  selectedFiles?: number[]
  filePriorities?: Record<number, number>
  seed?: boolean
  seedRatio?: number
  uploadLimit?: number
  mediaFormat?: string
  mediaAudio?: string
  mediaSubtitle?: string
  http3?: boolean
}

export interface Task extends Input {
  id: string
  createdAt: number
  revision: number
  status: Status
  route?: 'direct' | 'system' | 'environment'
  retry?: { attempt: number; limit: number; at: number; reason: string }
  error: string
  issue: Issue
  speed: number
  trashed?: boolean
  bt?: TorrentInfo
  uploadSpeed?: number
  uploaded?: number
  connections?: number // 当前正在传输数据的请求数，不含探测。
  segmented?: boolean // 本轮下载是否使用过多请求分段。
  downloaded: number
  total: number // -1 表示未知；0 是空文件。
  sha256: string
  sha512: string
}

export interface QueueGroup { id: string; name: string; members: string[] }

export interface QueueGroup { id: string; name: string; members: string[] }

export interface Snapshot {
  sequence: number
  globalSpeedLimit: number
  tasks: Task[]
  directory: string
  concurrency?: number
  queue?: string[]
}

export interface Progress {
  sequence: number
  globalSpeedLimit: number
  tasks: Task[]
  removed: string[]
  concurrency?: number
  queue?: string[]
  directory?: string
}

export interface TaskSource {
  List(): Promise<Snapshot>
  onProgress(listener: (progress: Progress) => void): () => void
}
