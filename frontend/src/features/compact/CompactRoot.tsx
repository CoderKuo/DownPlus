import { useState, type ReactNode } from 'react'
import { setView, useView } from '@/stores/view'
import { FloatingWindow } from './FloatingWindow'
import { MiniMode } from './mini'
import './compact.css'

function MainMode({ children }: { children: ReactNode }) {
  const tasks = useView(state => state.page === 'tasks')
  const [enabled, setEnabled] = useState(false)
  function toggle() {
    if (!tasks || useView.getState().modal) return
    setView({ menu: null })
    setEnabled(value => !value)
  }
  // Never remount App, duplicate the store, or discard the list's local state.
  return <MiniMode.Provider value={{ mini: tasks && enabled, toggle }}>{children}</MiniMode.Provider>
}

export function CompactRoot({ children }: { children: ReactNode }) {
  if (new URLSearchParams(window.location.search).get('window') === 'floating') return <FloatingWindow />
  return <MainMode>{children}</MainMode>
}
