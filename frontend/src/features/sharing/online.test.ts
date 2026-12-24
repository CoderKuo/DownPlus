import { describe, expect, it, vi } from 'vitest'
import { shareOrigin, shortID } from './online'

vi.mock('@wailsio/runtime', () => ({ Call: {} }))

describe('online sharing boundaries', () => {
  it('never takes a server address from a capability', () => {
    const id = 'a'.repeat(21) + 'g'
    expect(shortID(` DPS1.${id} `)).toBe(id)
    for (const code of [id, `DPS1.${id}/`, `DPS1.${id}?target=x`, `https://example.org/${id}`, `DPS1.${id.slice(1)}B`, 'DP1.e.salt.iv.content']) {
      expect(shortID(code)).toBe('')
    }
  })
  it('only permits explicitly entered bare origins', () => {
    expect(shareOrigin('https://share.example.org/')).toBe('https://share.example.org')
    expect(shareOrigin('http://127.0.0.1:17890')).toBe('http://127.0.0.1:17890')
    expect(shareOrigin('http://[::1]:9000')).toBe('http://[::1]:9000')
    for (const raw of ['', 'http://localhost', 'http://127.1', 'http://192.168.0.8', 'http://example.org', 'https://user@example.org',
      'https://name.example/?', 'https://name.example/#token', 'https://name.example/path', 'https://example.org/../']) expect(shareOrigin(raw)).toBe('')
  })
})
