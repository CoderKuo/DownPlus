import { expect, it } from 'vitest'
import { base } from '../../tests/fixture'
import { changes, defaults, estimate, preferences, shortcut, validChord } from './desktop'

it('uses recent rates and effective limit without promising a finish for unknown or stalled jobs', () => {
  expect(estimate(300, 0, [10, 20], 0)).toBe(20)
  expect(estimate(300, 0, [10, 20], 5)).toBe(60)
  expect(estimate(300, 1, [10, 20], 5)).toBeNull()
  expect(estimate(300, 0, [10, 0], 5)).toBeNull()
  expect(estimate(300, 0, [], 0)).toBeNull()
})

it('keeps All tasks accessible and rejects duplicate, reserved or malformed bindings', () => {
  const prefs = preferences({ order: ['failed', 'bad', 'failed'], hidden: ['all', 'failed'], pinned: ['failed'], keys: { ...defaults, search: defaults.create } })
  expect(prefs.order.slice(0, 2)).toEqual(['failed', 'all'])
  expect(prefs.hidden).toEqual(['failed'])
  expect(prefs.pinned).toEqual([])
  expect(prefs.keys).toEqual(defaults)
  expect(validChord('Ctrl+A')).toBe(false)
  expect(validChord('Ctrl+Shift+F')).toBe(true)
  expect(shortcut({ ctrlKey: false, metaKey: true, shiftKey: true, altKey: false, key: 'g' })).toBe('Ctrl+Shift+G')
})

it('activity stores transitions once without file paths or URLs', () => {
  const completed = { ...base, status: 'completed' as const }
  expect(changes({ a: completed }, { a: base }, 100)).toEqual([{ id: 'a', status: 'completed', at: 100, read: false }])
  expect(changes({ a: completed }, { a: { ...base, status: 'seeding' } }, 100)).toEqual([])
  expect(changes({ a: { ...base, status: 'failed', trashed: true } }, {}, 100)).toEqual([])
})
