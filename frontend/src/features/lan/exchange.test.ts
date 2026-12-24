import { expect, it } from 'vitest'
import { allowed, basename, byteSize, plan, relativePath, type Item, type Preview } from './exchange-model'

const item: Item = {
  id: 'job', kind: 'sync', label: 'set', incoming: true, fingerprint: 'f', state: 'pending', total: 300, done: 0,
  updatedAt: 0, expiresAt: 0, bidirectional: true,
  entries: ['set', 'set/a', 'set/b', 'set/c'].map((path, index) => ({
    id: `i${index}`, path, size: index ? 100 : 0, sha256: '', directory: index === 0,
  })),
}
const preview: Preview = { folder: 'dst', conflicts: ['i0', 'i1'], unchanged: ['i2'], names: { i1: 'a-copy' } }

it('uses the permission granted to the peer in the right direction', () => {
  const grants = { sendFiles: true, receiveFiles: false, sync: false, readLibrary: false, text: false, taskHandoff: true }
  expect(allowed(grants, 'files', true)).toBe(true)
  expect(allowed(grants, 'files', false)).toBe(false)
  expect(allowed(grants, 'library', false)).toBe(false)
  expect(allowed({ ...grants, sendFiles: false }, 'library', true)).toBe(true)
  for (const incoming of [true, false]) {
    expect(allowed(grants, 'sync', incoming)).toBe(false)
    expect(allowed(grants, 'text', incoming)).toBe(false)
    expect(allowed(grants, 'task', incoming)).toBe(true)
  }
})

it('starts empty and never submits unchanged, unselected, blocked or stale IDs', () => {
  const empty = plan(item, preview, new Map(), false)
  expect(empty).toMatchObject({ choices: [], ready: false, reply: false })
  expect(empty.rows[1]).toMatchObject({ checked: false, name: 'a-copy' })
  const chosen = plan(item, preview, new Map([['old', ''], ['i2', 'other'], ['i1', 'copy'], ['i0', 'bad']]), true)
  expect(chosen).toMatchObject({ ready: true, reply: true, bytes: 100, choices: [{ id: 'i1', name: 'copy' }] })
})

it.each(['', 'A', '../file', 'a\\b', '.', 'odd.', '  ', 'con.txt', 'a/b', 'a:b', 'a\u202eb', 'a'.repeat(256)])(
  'does not accept a conflicting name, path or invalid basename: %s', name => {
    expect(plan(item, preview, new Map([['i1', name]]), false).ready).toBe(false)
  })

it('flags both aliases of an output across rows and suppresses renames for folders and task packages', () => {
  const result = plan(item, preview, new Map([['i1', 'Ｃ'], ['i3', '']]), false)
  expect([...result.invalid].sort()).toEqual(['i1', 'i3'])
  expect(result.ready).toBe(false)
  const selected = new Map([['i0', 'bad'], ['i1', 'copy'], ['i3', 'bad']])
  const task = plan({ ...item, kind: 'task' }, preview, selected, true)
  expect(task).toMatchObject({ reply: false, choices: [{ id: 'i3', name: '' }] })
  expect(plan(item, { ...preview, conflicts: [] }, selected, false).choices[0]).toEqual({ id: 'i0', name: '' })
})

it('permits empty acceptance only for unchanged sync and never replies to a one-way offer', () => {
  const same = { ...preview, unchanged: ['i0', 'i1', 'i2', 'i3'] }
  expect(plan({ ...item, bidirectional: false }, same, new Map(), true)).toMatchObject({ ready: true, choices: [], reply: false })
  expect(plan({ ...item, kind: 'files' }, same, new Map(), true)).toMatchObject({ ready: false, reply: false })
})

it('measures UTF-8 bytes, keeps remote relative names and omits local path prefixes', () => {
  expect(byteSize('中'.repeat(1365) + 'A')).toBe(4096)
  expect(byteSize('中'.repeat(1366))).toBeGreaterThan(4096)
  expect(relativePath('nested/file')).toBe('nested/file')
  for (const path of ['C:\\private\\name', '/home/private/name', '//server/share/name', '../name']) {
    expect(relativePath(path)).toBe('name')
    expect(basename(path)).toBe('name')
  }
})
