import { Call } from '@wailsio/runtime'
import type { Input } from '@/types/task'

export interface Duplicate {
  index: number
  name: string
  directory: string
  historyID?: string
  reason?: 'digest' | 'url' | 'reserved' | 'batch'
  local: boolean
  suggested: string
}

export interface RenameRule {
  pattern: string
  replacement: string
  template: string
  start: number
  digits: number
  date: string
}

export interface RenameRow {
  id: string
  revision: number
  before: string
  after: string
  problem?: 'missing' | 'busy' | 'bt' | 'file' | 'invalid' | 'occupied' | 'duplicate' | 'changed' | 'failed'
}

interface RenameResult {
  renamed: string[]
  failed?: string
  problem?: RenameRow['problem']
}

// Only current candidates go to the local naming service. In particular don't
// forward login options, mirrors, torrent selections or the task store.
export function candidate({ url, directory, name, expectedSHA256, expectedSHA512, pluginId, sourceUrl }: Input) {
  return { url, directory, name, expectedSHA256, expectedSHA512, ...(pluginId && { pluginId, sourceUrl }) }
}

export const naming = {
  async duplicates(inputs: Input[]): Promise<Duplicate[]> {
    return (await Call.ByName('main.TaskService.CheckDuplicates', inputs.map(candidate))) ?? []
  },
  locate: (input: Input): Promise<void> => Call.ByName('main.TaskService.LocateDuplicate', candidate(input)),
  preview: (ids: string[], rule: RenameRule): Promise<RenameRow[]> => Call.ByName('main.TaskService.PreviewRename', ids, rule),
  rename: (rule: RenameRule, rows: RenameRow[]): Promise<RenameResult> => Call.ByName('main.TaskService.RenameBatch', rule, rows),
}
