import { createContext, useContext } from 'react'
import type { Layout } from '@/features/downloads/TaskColumns'

// The list keeps its existing selector, order, virtualizer and selection. This
// override is never passed to the user's persisted column preference setter.
export const miniLayout: Layout = {
  visible: ['name', 'progress', 'status', 'speed'],
  widths: { progress: 152, status: 112, speed: 108 },
}

export const MiniMode = createContext({ mini: false, toggle: () => {} })
export const useMiniMode = () => useContext(MiniMode)
