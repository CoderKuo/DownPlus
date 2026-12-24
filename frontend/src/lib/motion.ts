// CSS duration overrides don't apply to Web Animations. Only listen while
// a short transition is running, including a change of OS preference mid-flight.
export function playMotion(target: Element | null, frames: Keyframe[], duration = 200) {
  if (!target) return
  const media = matchMedia('(prefers-reduced-motion: no-preference)')
  if (!media.matches) return
  const animation = target.animate(frames, { duration, easing: 'cubic-bezier(.2, .8, .2, 1)' })
  const stop = () => animation.cancel()
  media.addEventListener('change', stop)
  animation.onfinish = animation.oncancel = () => media.removeEventListener('change', stop)
}
