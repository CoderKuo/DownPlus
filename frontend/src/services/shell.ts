import { Events } from '@wailsio/runtime'
import { centers } from './centers'
import { isLocale, setLocale } from '@/i18n'
import { setView, useView, notify } from '@/stores/view'
import { errorText } from '@/lib/utils'

// Protocol handlers and clipboard notifications are suggestions, never requests
// to enqueue a download. Don't replace an open form or confirmation dialog.
export function connectDesktop() {
  let closed = false
  let changed = false
  const pending: string[] = []
  const openNext = () => {
    const { modal, page } = useView.getState()
    if (closed || modal || page !== 'tasks' || !pending.length) return
    const initial = pending.shift()!
    setView({ page: 'tasks', menu: null, modal: { kind: 'Create', initial } })
  }
  const off = Events.On('desktop:input', ({ data }) => {
    if (typeof data !== 'string' || !data.trim() || data.length > 262144) return
    const modal = useView.getState().modal
    if (modal?.kind === 'Create' && modal.initial === data) return
    if (!pending.includes(data) && pending.length < 10) pending.push(data)
    openNext()
  })
  const unsubscribe = useView.subscribe((state, prev) => {
    if (state.page === 'tasks' && !state.modal && (prev.modal || prev.page !== state.page) && pending.length) queueMicrotask(openNext)
  })
  const onLocale = (ev: Event) => {
    const value: unknown = (ev as CustomEvent).detail
    if (isLocale(value)) {
      changed = true
      setLocale(value)
    }
  }
  window.addEventListener('downplus:locale', onLocale)
  // Register handlers before declaring the WebView ready. React StrictMode
  // mounts the effect twice during development; skip the discarded mount.
  queueMicrotask(() => {
    if (closed) return
    void centers.Settings().then(settings => {
      if (!closed && !changed && settings) setLocale(settings.locale)
    }).catch(error => { if (!closed) notify(errorText(error), true) })
  })
  return () => {
    closed = true
    off()
    unsubscribe()
    window.removeEventListener('downplus:locale', onLocale)
  }
}
