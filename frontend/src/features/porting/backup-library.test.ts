import { expect, it } from 'vitest'
import { readLibrary } from '@/features/personal/library'
import { backupLibrary, mergeLibrary, serializeLibrary } from './backup-library'

it('keeps local notes on disk across label merges without sending any notes to the backup service', () => {
  const current = readLibrary({ marks: { local: { note: 'keep me' }, other: { note: 'private info', favorite: true } } })
  const { result } = mergeLibrary(current, { marks: { other: { note: 'external', favorite: true } } })
  const stored = readLibrary(serializeLibrary(result))
  expect(stored.marks.get('local')?.note).toBe('keep me')
  expect(stored.marks.get('other')?.note).toBe('private info')
  expect(backupLibrary(result).marks).toEqual({ other: { favorite: true, tags: [], category: '' } })
})

const label = (id: string, name: string) => ({ id, name, color: '#008477' })

it('merges labels by normalized name, remaps ID collisions and preserves local assignments', () => {
  const current = readLibrary({ tags: [label('id', 'Local')], categories: [label('one', 'Subject')],
    marks: { target: { category: 'one', tags: ['id'] } } })
  const { result, skipped } = mergeLibrary(current, { tags: [label('id', 'Other'), label('new', 'LOCAL')],
    categories: [label('two', 'Other subject')], marks: { target: { favorite: true, category: 'two', tags: ['id', 'new'] } } })
  expect(skipped).toBe(0)
  expect(result.tags).toHaveLength(2)
  expect(result.tags[1]!.id).not.toBe('id')
  expect(result.marks.get('target')).toEqual({ category: 'one', tags: ['id', result.tags[1]!.id], favorite: true })
  expect(current.tags).toHaveLength(1)
  expect(readLibrary(serializeLibrary(result))).toEqual(result)
})

it('reports full catalogs and ignores invalid references without dropping favorites', () => {
  const current = readLibrary({ tags: Array.from({ length: 100 }, (_, n) => label(`t${n}`, `Name ${n}`)) })
  const { result, skipped } = mergeLibrary(current, { tags: [label('extra', 'Another')],
    marks: { target: { favorite: true, tags: ['extra', 'missing'], category: 'missing' } } })
  expect(skipped).toBe(1)
  expect(result.tags).toHaveLength(100)
  expect(result.marks.get('target')).toEqual({ favorite: true, category: '', tags: [] })
})
