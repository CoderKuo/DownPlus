import { create } from 'zustand'
import { notify } from '@/stores/view'
import { useAppearance } from '../personal/appearance-store'

const key = 'downplus.cards.v1'
export const thumbnail = { min: 80, max: 208, step: 16, initial: 128 }
interface Preferences { enabled: boolean; size: number }

export function readCards(): Preferences {
  try {
    const raw = JSON.parse(localStorage.getItem(key) ?? 'null')
    const size = raw?.size
    return {
      enabled: raw?.enabled === true,
      size: Number.isInteger(size) && size >= thumbnail.min && size <= thumbnail.max && size % thumbnail.step === 0
        ? size : thumbnail.initial,
    }
  } catch { return { enabled: false, size: thumbnail.initial } }
}

export const useCards = create<Preferences>(readCards)
export function saveCards(change: Partial<Preferences>) {
  useCards.setState(change)
  try { localStorage.setItem(key, JSON.stringify(useCards.getState())) }
  catch { notify('无法保存本机偏好，此次修改仅在本次运行中有效。', true) }
}

// A density chosen in Appearance takes effect even when the list is unmounted.
useAppearance.subscribe((next, previous) => {
  if (next.compact !== previous.compact && useCards.getState().enabled) saveCards({ enabled: false })
})

export const gap = 12
export function cardLayout(width: number, size: number) {
  const minimum = 128 + size
  const columns = Math.max(1, Math.floor((width - gap) / (minimum + gap)))
  const stride = Math.max(1, (width - gap) / columns)
  return { columns, stride, row: size + 116 + gap }
}

export interface Point { x: number; y: number }
export function cardBox(a: Point, b: Point) {
  return { left: Math.min(a.x, b.x), top: Math.min(a.y, b.y), width: Math.abs(a.x - b.x), height: Math.abs(a.y - b.y) }
}

// Coordinates are relative to the full scrollable surface. Only visit intersected
// rows, including those that have already left the virtualizer's render window.
export function cardsInBox(ids: string[], { columns, stride, row }: ReturnType<typeof cardLayout>,
  box: ReturnType<typeof cardBox>, base?: ReadonlySet<string>) {
  const selected = new Set(base)
  const end = Math.min(Math.ceil(ids.length / columns), Math.ceil((box.top + box.height - gap) / row))
  const right = Math.min(columns, Math.ceil((box.left + box.width - gap) / stride))
  for (let y = Math.max(0, Math.floor(box.top / row)); y < end; y++) {
    for (let x = Math.max(0, Math.floor(box.left / stride)); x < right; x++) {
      const id = ids[y * columns + x]
      if (id !== undefined) selected.add(id)
    }
  }
  return selected
}
