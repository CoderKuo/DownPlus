export type Candidate = { address: string; fingerprint: string }
export type Invitation = Candidate & { token: string }

// A copyable, non-URL envelope, not encryption. Treat the whole code as secret.
// The desktop service independently rechecks the interface, subnet, TLS pin and ticket.
const prefix = 'DPLAN1.'
const digest = /^[0-9a-f]{64}$/

function validAddress(address: string) {
  const match = /^(\d{1,3})\.(\d{1,3})\.(\d{1,3})\.(\d{1,3}):([1-9]\d{0,4})$/.exec(address)
  if (!match || Number(match[5]) > 65535) return false
  const octets = match.slice(1, 5).map(Number)
  if (octets.some(n => n > 255) || `${octets.join('.')}:${match[5]}` !== address) return false
  const [a, b] = octets
  return a === 10 || (a === 172 && b! >= 16 && b! <= 31) || (a === 192 && b === 168)
}

export function validCandidate(peer: Candidate) {
  return typeof peer?.address === 'string' && validAddress(peer.address) &&
    typeof peer.fingerprint === 'string' && digest.test(peer.fingerprint)
}

export function encodeInvitation(invitation: Invitation) {
  if (!validCandidate(invitation) || typeof invitation.token !== 'string' || !digest.test(invitation.token)) return ''
  const { address, fingerprint, token } = invitation
  return prefix + btoa(`${address}|${fingerprint}|${token}`).replaceAll('+', '-').replaceAll('/', '_').replace(/=+$/, '')
}

export function parseInvitation(text: string, selected?: Candidate): Invitation | undefined {
  if (text.length > 256) return
  const code = text.trim()
  if (!code.startsWith(prefix)) return
  try {
    const [address, fingerprint, token] = atob(code.slice(prefix.length).replaceAll('-', '+').replaceAll('_', '/')).split('|')
    if (!address || !fingerprint || !token) return
    if (selected && (address !== selected.address || fingerprint !== selected.fingerprint)) return
    const invitation = { address, fingerprint, token }
    // Reject additional fields, whitespace inside the envelope and non-canonical encodings.
    if (encodeInvitation(invitation) === code) return invitation
  } catch { return }
}
