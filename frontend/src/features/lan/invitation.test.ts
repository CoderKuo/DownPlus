import { describe, expect, it } from 'vitest'
import { encodeInvitation, parseInvitation, validCandidate } from './invitation'

const ticket = { address: '192.168.1.8:1234', fingerprint: '0a'.repeat(32), token: '3b'.repeat(32) }
const raw = (value: string) => `DPLAN1.${btoa(value).replace(/=+$/, '')}`

describe('one-use LAN invitation', () => {
  it('round-trips ASCII without a URL or raw token', () => {
    const code = encodeInvitation(ticket)
    expect(code).toMatch(/^DPLAN1\.[A-Za-z0-9_-]+$/)
    expect(code).not.toContain(ticket.token)
    expect(parseInvitation(` ${code}\r\n`)).toEqual(ticket)
  })

  it.each(['10.0.0.2:1', '172.16.0.1:65535', '172.31.2.5:32', '192.168.11.57:10000'])('accepts canonical private %s', address => {
    const invite = { ...ticket, address }
    expect(parseInvitation(encodeInvitation(invite))).toEqual(invite)
  })

  it.each(['example.com:12', '1.1.1.1:443', '127.0.0.1:5070', '[::1]:50', '172.15.1.2:123', '172.32.1.5:22',
    '192.168.01.4:90', '10.0.1.256:954', '10.0.0.1:0', '10.0.0.1:01', '10.0.0.1:65536', '10.0.0.1:4/'])('rejects %s', address => {
    expect(validCandidate({ ...ticket, address })).toBe(false)
    expect(parseInvitation(raw(`${address}|${ticket.fingerprint}|${ticket.token}`))).toBeUndefined()
  })

  it('requires both the exact discovered address and exact pin', () => {
    const code = encodeInvitation(ticket)
    const peer = { address: ticket.address, fingerprint: ticket.fingerprint }
    expect(parseInvitation(code, peer)).toEqual(ticket)
    expect(parseInvitation(code, { ...peer, address: '192.168.1.8:1235' })).toBeUndefined()
    expect(parseInvitation(code, { ...peer, fingerprint: 'f'.repeat(64) })).toBeUndefined()
  })

  it('does not accept a discovery record, extra fields, untrusted hex or oversized input', () => {
    const pair = `${ticket.address}|${ticket.fingerprint}`
    const code = encodeInvitation(ticket)
    for (const text of ['', JSON.stringify(ticket), raw(pair), raw(`${pair}|${ticket.token}|extra`),
      raw(`${pair}|${ticket.token.toUpperCase()}`), raw(`${ticket.address}|short|${ticket.token}`),
      code.slice(0, -1), `${code}=`, `DP1.${code}`, 'DPLAN1.<bad>', `${code}${' '.repeat(256)}`]) {
      expect(parseInvitation(text)).toBeUndefined()
    }
    expect(encodeInvitation({ ...ticket, token: '' })).toBe('')
  })
})
