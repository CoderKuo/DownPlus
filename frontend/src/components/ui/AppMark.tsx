// The adjacent wordmark or container supplies the accessible name. A native
// image drag must not intercept the frameless window's drag region.
export function AppMark({ size }: { size: number }) {
  return <img src="/downplus.svg" alt="" width={size} height={size} draggable={false} className="pointer-events-none shrink-0" />
}
