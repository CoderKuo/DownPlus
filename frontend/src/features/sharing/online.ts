import { Call } from '@wailsio/runtime'

export type PublishedShare = { id: string; expiresAt: number; maxReads: number }
export type ReceivedShare = { code: string; expiresAt: number }

// The short code has no server or URL component. It cannot direct the client
// to an arbitrary host or change where a management token will be sent.
export function shortID(input: string) {
  return /^DPS1\.([A-Za-z0-9_-]{21}[AQgw])$/.exec(input.trim())?.[1] ?? ''
}

export function shareOrigin(input: string) {
  const raw = input.trim()
  if (!/^https?:\/\/[^\s@?#%\\/]+\/?$/.test(raw) || raw.length > 512) return ''
  try {
    const url = new URL(raw)
    if (raw.replace(/\/$/, '') !== url.origin) return ''
    if (url.protocol === 'http:') {
      return url.hostname === '[::1]' || /^127\.\d+\.\d+\.\d+$/.test(url.hostname) ? url.origin : ''
    }
    // The desktop transport also checks actual DNS results at dial time.
    return url.hostname.includes('.') || url.hostname.startsWith('[') ? url.origin : ''
  } catch { return '' }
}

export const online = {
  publish: (op: string, origin: string, token: string, code: string, seconds: number, reads: number): Promise<PublishedShare> =>
    Call.ByName('main.TaskService.PublishShare', op, origin, token, code, seconds, reads),
  fetch: (op: string, origin: string, id: string): Promise<ReceivedShare> => Call.ByName('main.TaskService.FetchShare', op, origin, id),
  revoke: (op: string, origin: string, token: string, id: string): Promise<void> => Call.ByName('main.TaskService.RevokeShare', op, origin, token, id),
  cancel: (op: string): Promise<void> => Call.ByName('main.TaskService.CancelShareOperation', op),
}
