import { describe, expect, it } from 'vitest'
import { localDayKey, scheduledForDay } from './model'
import type { Task } from '@/types/task'

const task = (id: string, at: number, status: Task['status'] = 'scheduled'): Task => ({
  id, startAt: at, status, name: id, url: '', directory: '', policy: 'smart', expectedSHA256: '', expectedSHA512: '',
  createdAt: 0, revision: 1, error: '', issue: '', speed: 0, total: 0, downloaded: 0, sha256: '', sha512: '',
})

describe('下载计划本地日历边界', () => {
  it('按本机本地日期归组且时间顺序稳定', () => {
    const a = new Date(2026, 2, 8, 0, 15).getTime()
    const b = new Date(2026, 2, 8, 23, 45).getTime()
    expect(localDayKey(new Date(a))).toBe('2026-03-08')
    expect(scheduledForDay([task('晚', b), task('早', a), task('已暂停', a, 'paused')], '2026-03-08').map(t => t.id)).toEqual(['早', '晚'])
    expect(scheduledForDay([task('早', a)], '2026-03-07')).toEqual([])
    expect(scheduledForDay([task('无效时间', Number.NaN)], '2026-03-08')).toEqual([])
  })
})
