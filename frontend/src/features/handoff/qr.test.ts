/// <reference types="node" />
import { createHash } from 'node:crypto'
import { expect, it } from 'vitest'
import { pairingQR } from './qr'

it('encodes a full pairing address as QR version 4-M with a white four-module quiet zone', () => {
  // Matrix generated independently using Python qrcode (byte mode, mask 0)
  // and decoded offline with OpenCV. The address is synthetic, never fetched.
  const matrix = pairingQR('http://192.168.123.123:65535/#ABCDEFGHIJKLMNOPQRSTUVWXYZ')
  expect(matrix).toHaveLength(41)
  expect(matrix.every(row => row.length === 41)).toBe(true)
  const digest = createHash('sha256').update(Uint8Array.from(matrix.flat().map(Number))).digest('hex')
  expect(digest).toBe('bb91159e609f060a3a5c52846c2178c1a2a7bcb038a1a70f721205fe4aafe105')
})

it('rejects payloads beyond the fixed capacity instead of silently truncating the session key', () => {
  expect(() => pairingQR('x'.repeat(62))).not.toThrow()
  expect(() => pairingQR('x'.repeat(63))).toThrow(RangeError)
})
