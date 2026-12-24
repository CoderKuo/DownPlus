import { readFileSync } from 'node:fs'
import { expect, it } from 'vitest'
import { localize } from '@/i18n/transform'
import { candidates, destination, fileRefs, recoverySelection, type FileSearch } from './library'

const files = [
  { id: 'a', revision: 1, name: 'a.bin', path: '/files/a.bin', state: 'ready', size: 5 },
  { id: 'b', revision: 9, name: 'b.bin', path: '/else/b.bin', state: 'missing', size: 5 },
  { id: 'c', revision: 4, name: 'c.bin', path: '/files/c.bin', state: 'missing', size: 5 },
  { id: 'd', revision: 7, name: 'd.bin', path: '/files/d.bin', state: 'changed', size: 5 },
]

it('keeps missing and changed files available to verification but not movement', () => {
  expect(fileRefs(candidates(files, 'move', ''))).toEqual([{ id: 'a', revision: 1 }])
  expect(fileRefs(candidates(files, 'recover', ''))).toEqual([{ id: 'b', revision: 9 }, { id: 'c', revision: 4 }])
  expect(candidates(files, 'verify', ' Files/ ').map(row => row.id)).toEqual(['a', 'c', 'd'])
})

it('requires an explicit current match and flags duplicate destinations', () => {
  const report: FileSearch = { checked: 3, skipped: 0, limited: false, items: [
    { id: 'b', code: 'found', matches: ['folder/file', 'other'] },
    { id: 'c', code: 'found', matches: ['folder/File'] },
  ] }
  expect(recoverySelection(files, report, {}).picks).toEqual([])
  expect(recoverySelection(files, report, { b: 'stale' }).picks).toEqual([])
  expect(recoverySelection(files, report, { b: 'folder/file', c: 'folder/File' }).conflict).toBe(true)
  expect(recoverySelection(files, report, { b: 'other' })).toEqual({ picks: [{ id: 'b', revision: 9, relative: 'other' }], conflict: false })
})

it('registers English captions for every batch panel operation', () => {
  const missing = new Set<string>()
  const path = 'features/filecare/LibraryFiles.tsx'
  localize(readFileSync(`src/${path}`, 'utf8'), path, missing)
  expect([...missing]).toEqual([])
})

it('previews platform-native target names including drive roots', () => {
  expect(destination('C:\\', 'name')).toBe('C:\\name')
  expect(destination('D:\\folder', 'sub\\name')).toBe('D:\\folder\\sub\\name')
  expect(destination('/', 'sub/name')).toBe('/sub/name')
})
