export type ShareItem = {
  name: string
  url: string
  sha256?: string
  sha512?: string
}

export type ShareBundle = {
  version: 1
  title: string
  note: string
  createdAt: number
  items: ShareItem[]
}

export type ShareErrorCode =
  | 'INVALID_INPUT' | 'LIMIT_EXCEEDED' | 'UNSUPPORTED_VERSION'
  | 'INVALID_SCHEMA' | 'INVALID_URL' | 'INVALID_HASH' | 'CHECKSUM_MISMATCH'
  | 'PASSWORD_REQUIRED' | 'PASSWORD_UNEXPECTED' | 'INVALID_PASSPHRASE'
  | 'AUTHENTICATION_FAILED' | 'CRYPTO_UNAVAILABLE'

/** Stable, non-sensitive errors: never include source data or platform crypto errors. */
export class ShareCodecError extends Error {
  constructor(readonly code: ShareErrorCode) {
    super(`DownPlus share: ${code}`)
    this.name = 'ShareCodecError'
  }
}

// v1 fixes the KDF parameters; untrusted input cannot request an expensive KDF.
// DP1.p.<UTF-8 JSON>.<SHA-256> or DP1.e.<salt>.<IV>.<AES-GCM ciphertext/tag>.
const PREFIX = 'DP1'
const ITERATIONS = 210_000
const MAX_PAYLOAD_BYTES = 48_000
const MAX_CODE_LENGTH = 65_536
const MAX_PASSPHRASE_BYTES = 65_536
const encoder = new TextEncoder()
const aad = encoder.encode('DownPlus:DP1:e:PBKDF2-SHA256:210000:AES-256-GCM')
const controls = /[\u0000-\u001f\u007f-\u009f]/u
const noteControls = /[\u0000-\u0008\u000b\u000c\u000e-\u001f\u007f-\u009f]/u
const loneSurrogate = /[\ud800-\udbff](?![\udc00-\udfff])|(?<![\ud800-\udbff])[\udc00-\udfff]/u

type Bytes = Uint8Array<ArrayBuffer>

function fail(code: ShareErrorCode): never {
  throw new ShareCodecError(code)
}

function cryptoAPI(): Crypto {
  if (!globalThis.crypto?.subtle) fail('CRYPTO_UNAVAILABLE')
  return globalThis.crypto
}

function record(value: unknown): Record<string, unknown> {
  if (typeof value !== 'object' || value === null || Array.isArray(value)) fail('INVALID_SCHEMA')
  return value as Record<string, unknown>
}

function knownKeys(value: Record<string, unknown>, keys: readonly string[]): void {
  if (Object.keys(value).some(key => !keys.includes(key))) fail('INVALID_SCHEMA')
}

function text(value: unknown, max: number, allowEmpty = false, multiline = false): string {
  if (typeof value !== 'string' || loneSurrogate.test(value)) fail('INVALID_SCHEMA')
  // Bound allocation before counting Unicode code points.
  if (value.length > max * 2 || [...value].length > max) fail('LIMIT_EXCEEDED')
  if ((!allowEmpty && !value.trim()) || (multiline ? noteControls : controls).test(value)) {
    fail('INVALID_SCHEMA')
  }
  return value
}

function publicIPv4(host: string): boolean {
  const octets = host.split('.').map(Number)
  if (octets.length !== 4 || octets.some(n => !Number.isInteger(n) || n < 0 || n > 255)) return false
  const [a = 0, b = 0, c = 0] = octets
  return !(a === 0 || a === 10 || a === 127 || a >= 224
    || (a === 100 && b >= 64 && b <= 127)
    || (a === 169 && b === 254)
    || (a === 172 && b >= 16 && b <= 31)
    || (a === 192 && (b === 168 || (b === 0 && (c === 0 || c === 2)) || (b === 88 && c === 99)))
    || (a === 198 && (b === 18 || b === 19 || (b === 51 && c === 100)))
    || (a === 203 && b === 0 && c === 113))
}

function publicIPv6(host: string): boolean {
  // URL has already validated and canonicalized this literal. Only native global
  // unicast is allowed; mapped/compatible IPv4, NAT64 and transition ranges fail closed.
  const [first = '', second = ''] = host.slice(1, -1).split(':')
  const a = Number.parseInt(first, 16)
  const b = second ? Number.parseInt(second, 16) : 0
  return a >= 0x2000 && a <= 0x3fff
    && a !== 0x2002 && a !== 0x3fff
    && !(a === 0x2001 && (b <= 0x01ff || b === 0x0db8))
}

function safeURL(value: unknown): string {
  if (typeof value !== 'string' || value.length > 8192) fail('INVALID_URL')
  if (!/^https?:\/\//i.test(value) || value.trim() !== value || controls.test(value)
    || loneSurrogate.test(value) || /[?#\\]/.test(value)) fail('INVALID_URL')
  let parsed: URL
  try {
    if (controls.test(decodeURIComponent(value))) fail('INVALID_URL')
    parsed = new URL(value)
  } catch {
    return fail('INVALID_URL')
  }
  const authority = value.slice(value.indexOf('://') + 3).split('/')[0] ?? ''
  if (authority.includes('@') || parsed.username || parsed.password || parsed.search || parsed.hash) {
    fail('INVALID_URL')
  }
  const host = parsed.hostname.toLowerCase().replace(/\.$/, '')
  if (host.startsWith('[')) {
    if (!publicIPv6(host)) fail('INVALID_URL')
  } else if (/^[\d.]+$/.test(host)) {
    // WHATWG URL canonicalization also catches integer, octal and hex IPv4 forms.
    if (!publicIPv4(host)) fail('INVALID_URL')
  } else {
    // Offline validation is lexical, not DNS resolution. A future downloader must
    // separately check resolved addresses/redirects against its own network policy.
    const labels = host.split('.')
    if (labels.length < 2 || labels.some(label => !/^[a-z\d](?:[a-z\d-]{0,61}[a-z\d])?$/i.test(label))
      || host.length > 253
      || /(?:^|\.)(?:localhost|local|internal|lan|home|invalid|test|onion)$/.test(host)
      || host === 'home.arpa' || host.endsWith('.home.arpa')) fail('INVALID_URL')
  }
  return parsed.href
}

function checksum(value: unknown, length: number): string | undefined {
  if (value === undefined) return undefined
  if (typeof value !== 'string' || value.length !== length || !/^[\da-f]+$/i.test(value)) fail('INVALID_HASH')
  return value.toLowerCase()
}

/** Project an input onto the share allowlist; never copy Task metadata. */
export function sanitizeShareItem(value: ShareItem): ShareItem {
  const item = record(value)
  const result: ShareItem = { name: text(item.name, 160), url: safeURL(item.url) }
  const sha256 = checksum(item.sha256, 64)
  const sha512 = checksum(item.sha512, 128)
  if (sha256 !== undefined) result.sha256 = sha256
  if (sha512 !== undefined) result.sha512 = sha512
  return result
}

function bundleSchema(value: unknown, strict: boolean): ShareBundle {
  const bundle = record(value)
  if (strict) knownKeys(bundle, ['version', 'title', 'note', 'createdAt', 'items'])
  if (bundle.version !== 1) fail('UNSUPPORTED_VERSION')
  const title = text(bundle.title, 160, true)
  const note = text(bundle.note, 16_384, true, true)
  if (typeof bundle.createdAt !== 'number' || !Number.isSafeInteger(bundle.createdAt) || bundle.createdAt < 0) {
    fail('INVALID_SCHEMA')
  }
  if (!Array.isArray(bundle.items) || bundle.items.length === 0) fail('INVALID_SCHEMA')
  if (bundle.items.length > 100) fail('LIMIT_EXCEEDED')
  const items = Array.from(bundle.items, value => {
    const item = record(value)
    if (strict) knownKeys(item, ['name', 'url', 'sha256', 'sha512'])
    return sanitizeShareItem(item as ShareItem)
  })
  return { version: 1, title, note, createdAt: bundle.createdAt, items }
}

function passwordBytes(passphrase: string | undefined): Bytes | undefined {
  if (passphrase === undefined) return undefined
  if (typeof passphrase !== 'string' || !passphrase.length || loneSurrogate.test(passphrase)) fail('INVALID_PASSPHRASE')
  if (passphrase.length > MAX_PASSPHRASE_BYTES) fail('LIMIT_EXCEEDED')
  const bytes = encoder.encode(passphrase)
  if (bytes.length > MAX_PASSPHRASE_BYTES) fail('LIMIT_EXCEEDED')
  return bytes
}

function base64url(bytes: Bytes): string {
  let binary = ''
  for (let offset = 0; offset < bytes.length; offset += 8192) {
    binary += String.fromCharCode(...bytes.subarray(offset, offset + 8192))
  }
  return btoa(binary).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '')
}

function unbase64url(value: string, maxBytes: number): Bytes {
  if (!value || value.length > Math.ceil(maxBytes * 4 / 3)) fail('LIMIT_EXCEEDED')
  if (!/^[\w-]+$/.test(value) || value.length % 4 === 1) fail('INVALID_INPUT')
  let binary: string
  try {
    binary = atob(value.replace(/-/g, '+').replace(/_/g, '/'))
  } catch {
    return fail('INVALID_INPUT')
  }
  const bytes = Uint8Array.from(binary, char => char.charCodeAt(0))
  if (bytes.length > maxBytes) fail('LIMIT_EXCEEDED')
  // Reject padding and non-zero unused bits rather than accepting aliases.
  if (base64url(bytes) !== value) fail('INVALID_INPUT')
  return bytes
}

async function deriveKey(password: Bytes, salt: Bytes, usage: 'encrypt' | 'decrypt'): Promise<CryptoKey> {
  const api = cryptoAPI()
  const material = await api.subtle.importKey('raw', password, 'PBKDF2', false, ['deriveKey'])
  return api.subtle.deriveKey(
    { name: 'PBKDF2', hash: 'SHA-256', salt, iterations: ITERATIONS },
    material, { name: 'AES-GCM', length: 256 }, false, [usage],
  )
}

export async function encodeShare(bundle: ShareBundle, passphrase?: string): Promise<string> {
  const password = passwordBytes(passphrase)
  const payload = encoder.encode(JSON.stringify(bundleSchema(bundle, false)))
  if (payload.length > MAX_PAYLOAD_BYTES) fail('LIMIT_EXCEEDED')
  const api = cryptoAPI()
  if (password === undefined) {
    const digest = new Uint8Array(await api.subtle.digest('SHA-256', payload))
    return `${PREFIX}.p.${base64url(payload)}.${base64url(digest)}`
  }
  const salt = api.getRandomValues(new Uint8Array(16))
  const iv = api.getRandomValues(new Uint8Array(12))
  const key = await deriveKey(password, salt, 'encrypt')
  const ciphertext = new Uint8Array(await api.subtle.encrypt(
    { name: 'AES-GCM', iv, additionalData: aad, tagLength: 128 }, key, payload,
  ))
  return `${PREFIX}.e.${base64url(salt)}.${base64url(iv)}.${base64url(ciphertext)}`
}

export async function decodeShare(code: string, passphrase?: string): Promise<ShareBundle> {
  if (typeof code !== 'string') fail('INVALID_INPUT')
  if (code.length > MAX_CODE_LENGTH) fail('LIMIT_EXCEEDED')
  const password = passwordBytes(passphrase)
  const parts = code.split('.')
  if (parts[0] !== PREFIX) fail('UNSUPPORTED_VERSION')
  const api = cryptoAPI()
  let payload: Bytes
  if (parts[1] === 'p' && parts.length === 4) {
    if (password !== undefined) fail('PASSWORD_UNEXPECTED')
    payload = unbase64url(parts[2]!, MAX_PAYLOAD_BYTES)
    const expected = unbase64url(parts[3]!, 32)
    if (expected.length !== 32) fail('INVALID_INPUT')
    const actual = new Uint8Array(await api.subtle.digest('SHA-256', payload))
    let mismatch = 0
    for (let i = 0; i < actual.length; i++) mismatch |= actual[i]! ^ expected[i]!
    if (mismatch !== 0) fail('CHECKSUM_MISMATCH')
  } else if (parts[1] === 'e' && parts.length === 5) {
    if (password === undefined) fail('PASSWORD_REQUIRED')
    const salt = unbase64url(parts[2]!, 16)
    const iv = unbase64url(parts[3]!, 12)
    const ciphertext = unbase64url(parts[4]!, MAX_PAYLOAD_BYTES + 16)
    if (salt.length !== 16 || iv.length !== 12 || ciphertext.length < 17) fail('INVALID_INPUT')
    const key = await deriveKey(password, salt, 'decrypt')
    try {
      payload = new Uint8Array(await api.subtle.decrypt(
        { name: 'AES-GCM', iv, additionalData: aad, tagLength: 128 }, key, ciphertext,
      ))
    } catch {
      return fail('AUTHENTICATION_FAILED')
    }
  } else {
    return fail('INVALID_INPUT')
  }
  let value: unknown
  try {
    // Preserve a BOM so JSON.parse rejects it; malformed UTF-8 is never replaced.
    value = JSON.parse(new TextDecoder('utf-8', { fatal: true, ignoreBOM: true }).decode(payload)) as unknown
  } catch {
    return fail('INVALID_INPUT')
  }
  return bundleSchema(value, true)
}
