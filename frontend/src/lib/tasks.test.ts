import { describe, expect, it } from 'vitest'
import { base } from '../../tests/fixture'
import type { Policy, Status } from '@/types/task'
import { actionsFor, groupFor, progressOf, remaining, reasons } from './tasks'
import { formatBytes, suggestedName, validateHashes, validateURL } from './utils'

describe('续传操作', () => {
  it.each(['smart', 'strict', 'relaxed'] as Policy[])('仅待处理且不确定、非严格模式可冒险继续：%s', policy => {
    for (const issue of Object.keys(reasons) as Array<keyof typeof reasons>) {
      const actions = actionsFor({ ...base, status: 'needs_action', issue, policy })
      expect(actions.includes('TryResume')).toBe(issue === 'uncertain' && policy !== 'strict')
      expect(actions).not.toContain('Resume')
      expect(actions).not.toContain('Retry')
      expect(actions).toEqual(expect.arrayContaining(['Restart', 'Keep', 'UpdateURL', 'SetPolicy', 'Recheck']))
    }
  })
  it.each(['downloading', 'queued', 'connecting', 'verifying', 'retry_wait', 'pausing'] as Status[])('活动任务 %s 不能更改或移除', status => {
    const choices = actionsFor({ ...base, status })
    expect(choices).toEqual(status === 'pausing' ? ['OpenFolder'] : ['Pause', 'OpenFolder'])
  })
  it('按停止、失败、完成、临时文件缺失提供对应操作', () => {
    expect(actionsFor(base)[0]).toBe('Resume')
    expect(actionsFor({ ...base, issue: 'uncertain' })).not.toContain('TryResume')
    expect(actionsFor({ ...base, status: 'failed', issue: 'network' })[0]).toBe('Retry')
    expect(actionsFor({ ...base, status: 'completed' })).toEqual(['OpenFolder', 'Restart', 'Remove'])
    expect(actionsFor({ ...base, status: 'needs_action', issue: 'missing' })[0]).toBe('Relocate')
  })
})

describe('输入和显示', () => {
  it('接受 HTTP 和 HTTPS；不接受凭据、多个地址及非法协议', () => {
    expect(validateURL(base.url)).toBe('')
    expect(validateURL('http://localhost:8080')).toBe('')
    for (const url of ['https://name:pass@example.org/', 'file:///tmp', 'abc', 'https://a/ https://b/']) {
      expect(validateURL(url)).toBeTruthy()
    }
    expect(suggestedName('https://example.org/a%20b.mp4?foo')).toBe('a b.mp4')
  })
  it('可单独或同时指定两个摘要', () => {
    expect(validateHashes('', '')).toBe('')
    expect(validateHashes('a'.repeat(64), 'F'.repeat(128))).toBe('')
    expect(validateHashes('a', '')).toContain('SHA-256')
    expect(validateHashes('', 'g'.repeat(128))).toContain('SHA-512')
  })
  it('正确处理未知长度、零字节、剩余时间和中间状态', () => {
    expect(groupFor('verifying')).toBe('downloading')
    expect(groupFor('connecting')).toBe('downloading')
    expect(actionsFor({ ...base, status: 'failed', issue: 'proxy' })[0]).toBe('Retry')
    expect(groupFor('retry_wait')).toBe('queued')
    expect(progressOf({ ...base, total: -1 })).toBeNull()
    expect(progressOf({ ...base, total: 0, downloaded: 0, status: 'completed' })).toBe(100)
    expect(progressOf(base)).toBe(50)
    expect(formatBytes(0)).toBe('0 B')
    expect(formatBytes(-1)).toBe('未知大小')
    expect(remaining({ ...base, status: 'downloading', speed: 1048576 })).toBe('5 秒')
  })
})
