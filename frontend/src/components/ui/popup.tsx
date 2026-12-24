import { useCallback, useId, useLayoutEffect, useRef, useState, type ComponentProps } from 'react'
import { createPortal } from 'react-dom'

// Keep the trigger around for the exit animation, but release focus and input
// immediately. An outside click or Tab must be free to focus its destination.
export function usePopup() {
  const id = useId()
  const panel = useRef<HTMLDivElement>(null)
  const [target, setTarget] = useState<HTMLElement | null>(null)
  const [open, setOpen] = useState(false)
  const show = (node: HTMLElement) => {
    if (node.matches(':disabled')) return
    setTarget(node)
    setOpen(true)
  }
  const close = useCallback((restore = true) => {
    setOpen(false)
    if (restore && target?.isConnected) target.focus({ preventScroll: true })
  }, [target])
  return { id, panel, target, open, show, close, setTarget }
}

type PopupProps = ComponentProps<'div'> & {
  popup: ReturnType<typeof usePopup>
  kind: 'select' | 'time' | 'date' | 'datetime'
}

export function Popup({ popup, kind, children, ...props }: PopupProps) {
  const { target, open, close, id, panel, setTarget } = popup
  const dialog = target?.closest<HTMLElement>('.dialog')
  const anchor = target?.closest<HTMLElement>('[data-popup-anchor]') ?? target

  useLayoutEffect(() => {
    const box = panel.current
    if (!anchor || !target || !box) return
    if (!open) {
      let cancelled = false
      const animations = box.getAnimations()
      if (!animations.length) setTarget(null)
      else void Promise.allSettled(animations.map(a => a.finished)).then(() => {
        if (!cancelled) setTarget(null)
      })
      return () => { cancelled = true }
    }

    function position() {
      if (!box || !anchor || !target) return
      const rect = anchor.getBoundingClientRect()
      if (!rect.width || !rect.height || target.matches(':disabled')) return close(false)
      const margin = 8, gap = 5
      const width = Math.max(0, window.innerWidth - margin * 2)
      box.style.maxWidth = `${width}px`
      box.style.minWidth = kind === 'select' ? `${Math.min(width, rect.width)}px` : ''
      const above = rect.top - margin - gap, below = window.innerHeight - rect.bottom - margin - gap
      const limit = kind === 'select' ? 300 : Infinity
      const flip = below < Math.min(box.scrollHeight + 2, limit) && above > below
      box.dataset.side = flip ? 'top' : 'bottom'
      box.style.maxHeight = `${Math.max(0, Math.min(limit, flip ? above : below))}px`
      const left = Math.max(margin, Math.min(rect.left, window.innerWidth - margin - box.offsetWidth))
      const top = flip ? rect.top - gap - box.offsetHeight : rect.bottom + gap
      // The transformed Radix content is the absolute containing block. Keeping
      // the portal inside it preserves its focus scope and scroll lock.
      const parent = dialog?.getBoundingClientRect()
      box.style.left = `${left - (parent?.left ?? 0) - (dialog?.clientLeft ?? 0)}px`
      box.style.top = `${top - (parent?.top ?? 0) - (dialog?.clientTop ?? 0)}px`
    }
    function outside(event: Event) {
      const node = event.target
      if (node instanceof Node && !anchor?.contains(node) && !box?.contains(node)) close(false)
    }
    function escape(event: KeyboardEvent) {
      if (event.key !== 'Escape' || event.isComposing) return
      event.preventDefault()
      event.stopPropagation() // before Radix's document capture handler
      close()
    }
    const scroll = (event: Event) => {
      if (!(event.target instanceof Node && box.contains(event.target))) position()
    }
    position()
    const resize = new ResizeObserver(position)
    resize.observe(anchor)
    resize.observe(box)
    if (dialog) resize.observe(dialog)
    const visible = new IntersectionObserver(entries => {
      const rect = anchor.getBoundingClientRect()
      const outsideViewport = !rect.width || !rect.height || rect.bottom <= 0 || rect.top >= window.innerHeight || rect.right <= 0 || rect.left >= window.innerWidth
      if (!entries[0]?.isIntersecting && outsideViewport) close(false)
    })
    visible.observe(anchor)
    window.addEventListener('resize', position)
    window.addEventListener('scroll', scroll, true)
    dialog?.addEventListener('animationend', position)
    document.addEventListener('pointerdown', outside, true)
    document.addEventListener('focusin', outside, true)
    window.addEventListener('keydown', escape, true)
    return () => {
      resize.disconnect()
      visible.disconnect()
      window.removeEventListener('resize', position)
      window.removeEventListener('scroll', scroll, true)
      dialog?.removeEventListener('animationend', position)
      document.removeEventListener('pointerdown', outside, true)
      document.removeEventListener('focusin', outside, true)
      window.removeEventListener('keydown', escape, true)
    }
  }, [target, anchor, panel, kind, open, dialog, close, setTarget])

  if (!target) return null
  return createPortal(<div {...props} id={id} ref={panel} className="control-popup" data-popup={kind}
    data-open={open} inert={!open} aria-hidden={!open || undefined}>{children}</div>, dialog ?? document.body)
}

// Scroll only the list, not the enclosing dialog or the workspace.
export function revealOption(option: HTMLElement | null | undefined) {
  const list = option?.parentElement
  if (!option || !list) return
  const y = option.offsetTop - list.scrollTop
  if (y < 0 || y + option.offsetHeight > list.clientHeight) {
    list.scrollTop = option.offsetTop - (list.clientHeight - option.offsetHeight) / 2
  }
}

// React's form-level onChange only watches native inputs. Let forms clear
// stale validation errors for a committed picker choice as well as typing.
export function notifyInput(target: HTMLElement | null) {
  target?.dispatchEvent(new Event('input', { bubbles: true }))
}
