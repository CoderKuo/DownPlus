import { Call } from '@wailsio/runtime'
import { create } from 'zustand'

export type Action = 'folder' | 'quit' | 'hibernate' | 'shutdown'
export interface AftercareView {
  autoExtract: boolean
  sevenZip: boolean
  archive: string
  result: '' | 'extracting' | 'extracted' | 'missing' | 'limit' | 'unsafe' | 'conflict' | 'failed' | 'cancelled'
  action: Action | ''
  deadline: number
  outcome: '' | 'cancelled' | 'interrupted' | 'failed' | 'running' | 'submitted'
}

interface State {
  view?: AftercareView
  busy: boolean
  error: '' | 'read' | 'save' | 'cancel'
}

// The panel and the global countdown share one read model. Only the backend can
// start a timer or dispatch an action; no power setting is stored in the browser.
export const useAftercare = create<State>(() => ({ busy: false, error: '' }))
let version = 0
const call = (method: string, ...args: unknown[]): Promise<AftercareView> =>
  Call.ByName(`main.TaskService.${method}`, ...args)

export async function refresh(deadline = 0) {
  const { busy, error } = useAftercare.getState()
  if (busy) return
  const request = ++version
  try {
    // A lost cancel response must not keep confirming that the timer is visible.
    const view = await call('AftercareStatus', error === 'cancel' ? 0 : deadline)
    if (request !== version || !view) return
    useAftercare.setState({ view, error: error === 'read' || (error === 'cancel' && !view.action) ? '' : error })
  } catch {
    if (request === version && !error) useAftercare.setState({ error: 'read' })
  }
}

async function change(method: string, ...args: unknown[]) {
  if (useAftercare.getState().busy) return
  ++version // discard older polls, including those made just before cancellation
  useAftercare.setState({ busy: true, error: '' })
  try {
    const view = await call(method, ...args)
    if (!view) throw new Error()
    useAftercare.setState({ view, busy: false })
  } catch {
    useAftercare.setState({ busy: false, error: method === 'CancelAftercare' ? 'cancel' : 'save' })
  }
}

export const setExtract = (enabled: boolean) => change('SetAutoExtract', enabled)
export const arm = (action: Action, confirmed: boolean) => change('ArmAftercare', action, confirmed)
export const cancel = () => change('CancelAftercare')
