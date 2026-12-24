import { afterEach, describe, expect, it, vi } from 'vitest'
import { clearShareHistory, readShareHistory, rememberShare, removeShare } from './history'

const memory = new Map<string, string>()
const local = {
  getItem: (key: string) => memory.get(key) ?? null,
  setItem: (key: string, value: string) => { memory.set(key, value) },
  removeItem: (key: string) => { memory.delete(key) },
}

const entry = (id: string, direction: 'sent' | 'received' = 'received') => ({
  id, title: `资源 ${id}`, createdAt: 100, count: 1, direction,
  ...(direction === 'sent' ? { code: 'DP1.p.payload.digest' } : {}),
})

afterEach(() => {
  memory.clear()
  vi.unstubAllGlobals()
})

describe('sharing local history', () => {
  it('stores, reloads, removes and clears sent/received metadata', () => {
    vi.stubGlobal('localStorage', local)
    expect(rememberShare(entry('a', 'sent'))).toBe(true)
    expect(rememberShare(entry('b'))).toBe(true)
    expect(readShareHistory()).toEqual([entry('b'), entry('a', 'sent')])
    expect(removeShare('b')).toBe(true)
    expect(readShareHistory()).toEqual([entry('a', 'sent')])
    expect(clearShareHistory()).toBe(true)
    expect(readShareHistory()).toEqual([])
  })

  it('bounds records and rejects corrupt local storage safely', () => {
    vi.stubGlobal('localStorage', local)
    expect(rememberShare({ ...entry('bad'), direction: 'sent' } as never)).toBe(false)
    memory.set('downplus.sharing.history.v1', '{')
    expect(readShareHistory()).toEqual([])
  })

  it('survives unavailable or quota-limited storage without throwing', () => {
    vi.stubGlobal('localStorage', undefined)
    expect(readShareHistory()).toEqual([])
    expect(() => clearShareHistory()).not.toThrow()
    vi.stubGlobal('localStorage', { ...local, setItem: () => { throw new Error('quota') } })
    expect(rememberShare(entry('x', 'sent'))).toBe(false)
  })
})
