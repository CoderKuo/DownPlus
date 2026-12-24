import { describe, expect, it } from 'vitest'
import { decodeShare, encodeShare, sanitizeShareItem, ShareCodecError, type ShareBundle } from './codec'

const sample: ShareBundle = {
  version: 1,
  title: '公开分享',
  note: '离线传递',
  createdAt: 1_700_000_000_000,
  items: [{ name: '档案', url: 'https://example.com/files/one%20two', sha256: 'a'.repeat(64) }],
}

function expectCode(action: () => unknown, code: string): void {
  try {
    action()
    expect.fail(`expected ${code}`)
  } catch (error) {
    expect(error).toBeInstanceOf(ShareCodecError)
    expect((error as ShareCodecError).code).toBe(code)
    expect((error as Error).message).not.toContain('secret')
  }
}

function expectRejected(action: () => unknown, code = 'INVALID_URL'): void {
  expectCode(action, code)
}

describe('sanitizeShareItem', () => {
  it('normalizes a clean public HTTP(S) URL and keeps only allowlisted fields', () => {
    expect(sanitizeShareItem({ ...sample.items[0]!, taskId: 'private', path: 'secret' } as never)).toEqual({
      name: '档案', url: 'https://example.com/files/one%20two', sha256: 'a'.repeat(64),
    })
    expect(sanitizeShareItem({ name: '视频', url: 'http://cdn.example.org/a' }).url).toBe('http://cdn.example.org/a')
  })

  it.each([
    'https://user:pass@example.com/a',
    'https://example.com/a?token=secret',
    'https://example.com/a#fragment',
    'http://localhost/a', 'http://printer.local/a', 'http://host.internal/a',
    'http://127.0.0.1/a', 'http://10.1.2.3/a', 'http://172.20.1.2/a',
    'http://192.168.1.2/a', 'http://169.254.1.2/a', 'http://100.64.1.2/a',
    'http://224.0.0.1/a', 'http://0x7f000001/a',
    'http://[::1]/a', 'http://[::ffff:192.168.1.1]/a',
    'http://[fe80::1]/a', 'http://[fc00::1]/a', 'http://[2001:db8::1]/a',
    'ftp://example.com/a', 'https://exa mple.com/a', 'https://example.com/%0Asecret',
  ])('rejects non-public or unsafe URL %s', url => {
    expectRejected(() => sanitizeShareItem({ name: 'file', url }))
  })

  it('rejects invalid hashes and unsafe names', () => {
    expectRejected(() => sanitizeShareItem({ name: 'x', url: 'https://example.com', sha256: 'z'.repeat(64) }), 'INVALID_HASH')
    expectRejected(() => sanitizeShareItem({ name: 'x', url: 'https://example.com', sha512: 'a'.repeat(64) }), 'INVALID_HASH')
    expectRejected(() => sanitizeShareItem({ name: 'bad\nname', url: 'https://example.com' }), 'INVALID_SCHEMA')
    expectRejected(() => sanitizeShareItem({ name: ' '.repeat(1), url: 'https://example.com' }), 'INVALID_SCHEMA')
  })
})

describe('offline share codec', () => {
  it('round-trips with SHA-256 integrity and rejects damaged payload/checksum', async () => {
    const code = await encodeShare(sample)
    expect(code.startsWith('DP1.p.')).toBe(true)
    expect(code.length).toBeLessThanOrEqual(65_536)
    expect(await decodeShare(code)).toEqual(sample)
    const parts = code.split('.')
    const damaged = `${parts[0]}.${parts[1]}.${parts[2]!.slice(0, -1)}A.${parts[3]}`
    await expect(decodeShare(damaged)).rejects.toBeInstanceOf(ShareCodecError)
    const badDigest = `${parts[0]}.${parts[1]}.${parts[2]}.${'A'.repeat(43)}`
    await expect(decodeShare(badDigest)).rejects.toMatchObject({ code: 'CHECKSUM_MISMATCH' })
    await expect(decodeShare(code, 'secret')).rejects.toMatchObject({ code: 'PASSWORD_UNEXPECTED' })
  })

  it('protects content with a passphrase and rejects missing, wrong, or altered ciphertext', async () => {
    const code = await encodeShare(sample, '正确的秘密口令')
    expect(code.startsWith('DP1.e.')).toBe(true)
    expect(code).not.toContain('公开分享')
    expect(code).not.toContain('正确的秘密口令')
    await expect(decodeShare(code)).rejects.toMatchObject({ code: 'PASSWORD_REQUIRED' })
    await expect(decodeShare(code, 'secret')).rejects.toMatchObject({ code: 'AUTHENTICATION_FAILED' })
    expect(await decodeShare(code, '正确的秘密口令')).toEqual(sample)
    const parts = code.split('.')
    const cipher = parts[4]!
    // Change a complete sextet; the final one may contain unused padding bits.
    const replacement = cipher[0] === 'A' ? 'B' : 'A'
    const changed = `${parts.slice(0, 4).join('.')}.${replacement}${cipher.slice(1)}`
    await expect(decodeShare(changed, '正确的秘密口令')).rejects.toMatchObject({ code: 'AUTHENTICATION_FAILED' })
  })

  it('rejects oversized, malformed, schema-invalid, or sensitive-field payloads', async () => {
    await expect(encodeShare({ ...sample, items: Array.from({ length: 101 }, () => sample.items[0]!) })).rejects.toMatchObject({ code: 'LIMIT_EXCEEDED' })
    await expect(encodeShare(sample, 'x'.repeat(65_537))).rejects.toMatchObject({ code: 'LIMIT_EXCEEDED' })
    await expect(decodeShare('DP1.p.***.***')).rejects.toBeInstanceOf(ShareCodecError)
    await expect(decodeShare('DP2.p.x.y')).rejects.toMatchObject({ code: 'UNSUPPORTED_VERSION' })
    const code = await encodeShare({ ...sample, items: [{ name: 'x', url: 'https://example.com', credentials: 'secret', taskPath: 'secret' } as never] })
    const decoded = await decodeShare(code)
    expect(JSON.stringify(decoded)).not.toMatch(/credentials|taskPath|secret/)
    expect(decoded.items).toEqual([{ name: 'x', url: 'https://example.com/' }])
  })

  it('rejects oversized offline codes before parsing or deriving a key', async () => {
    await expect(decodeShare('x'.repeat(65_537))).rejects.toMatchObject({ code: 'LIMIT_EXCEEDED' })
    const longURL = `https://example.com/${'a'.repeat(7_900)}`
    const oversized: ShareBundle = {
      ...sample, items: Array.from({ length: 7 }, (_, i) => ({ name: `file-${i}`, url: longURL })),
    }
    await expect(encodeShare(oversized)).rejects.toMatchObject({ code: 'LIMIT_EXCEEDED' })
  })
})
