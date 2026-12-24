import { useCallback, useRef } from 'react'
import { playMotion } from '@/lib/motion'

// Each mark lives in its own button, so text, wrapping, scrolling and resizing
// determine the resting position without a layout observer. Only a change of
// selection attaches the ref and measures the two marks.
export function useSelectionMark(kind: 'line' | 'plate') {
  const previous = useRef<HTMLSpanElement | null>(null)
  const activate = useCallback((mark: HTMLSpanElement | null) => {
    if (!mark) return
    const last = previous.current
    previous.current = mark
    if (!last?.isConnected || last === mark) return

    // A second click mid-flight starts where the first animation actually is.
    const from = last.getBoundingClientRect()
    last.getAnimations().forEach(animation => animation.cancel())
    const to = mark.getBoundingClientRect()
    if (!from.width || !to.width || !from.height || !to.height) return
    const x = from.left - to.left + (from.width - to.width) / 2
    const y = from.top - to.top + (from.height - to.height) / 2
    const jump = kind === 'line' && (Math.abs(y) > 1 || Math.abs(x) > 260)
    const start = jump
      ? { transform: 'scaleX(.68)', opacity: 0 }
      : { transform: `translate(${x}px, ${y}px) scale(${from.width / to.width}, ${from.height / to.height})` }
    playMotion(mark, [start, { transform: 'none', opacity: 1 }], jump ? 150 : 200)
  }, [kind])

  return (selected: boolean) => <span aria-hidden="true" className={`selection-${kind}`}
    ref={selected ? activate : null} style={{ visibility: selected ? 'visible' : 'hidden' }} />
}
