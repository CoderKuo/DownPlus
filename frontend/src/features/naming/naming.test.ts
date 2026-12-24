import { readFileSync } from 'node:fs'
import { expect, it, vi } from 'vitest'
import { localize } from '@/i18n/transform'
import { namingEnglish } from '@/i18n/naming'
import { Call } from '@wailsio/runtime'
import type { Input } from '@/types/task'
import { candidate, naming } from './service'

vi.mock('@wailsio/runtime', () => ({ Call: { ByName: vi.fn() } }))

const input: Input = {
  url: 'sftp://example.org/notes.pdf', directory: 'C:\\Downloads', name: '', policy: 'smart',
  username: 'sample-user', hostKey: 'private-host-key', expectedSHA256: '', expectedSHA512: '', startPaused: true,
}

it('sends only the current naming fields to the local check and locate methods', async () => {
  const minimal = { url: input.url, directory: input.directory, name: '', expectedSHA256: '', expectedSHA512: '' }
  expect(candidate(input)).toEqual(minimal)
  expect(await naming.duplicates([input])).toEqual([])
  expect(Call.ByName).toHaveBeenCalledWith('main.TaskService.CheckDuplicates', [minimal])
  await naming.locate(input)
  expect(Call.ByName).toHaveBeenCalledWith('main.TaskService.LocateDuplicate', minimal)
  expect(input.username).toBe('sample-user')
})

it('localizes the naming controls without translating templates or regex captures', () => {
  const missing = new Set<string>()
  for (const file of ['BatchRename.tsx', 'DuplicateReview.tsx']) {
    const path = `features/naming/${file}`
    const transformed = localize(readFileSync(`src/${path}`, 'utf8'), path, missing)
    if (file === 'BatchRename.tsx') {
      expect(transformed).toContain("'{n} - {name}{ext}'")
      expect(transformed).toContain('placeholder="Photo-$1"')
      expect(transformed).toContain('__downplusI18n.t("文件名模板")')
    }
  }
  expect(namingEnglish['批量重命名']).toBe('Batch rename')
  expect([...missing]).toEqual([])
})

it('retains plugin provenance and signed URLs without forwarding other candidate data', () => {
  const asset = { ...input, url: 'https://example.org/file?sig=t%2Fe', pluginId: 'test', sourceUrl: 'https://example.org/page', mirrors: ['https://mirror.example.org/file'] }
  expect(candidate(asset)).toEqual({ url: asset.url, pluginId: asset.pluginId, sourceUrl: asset.sourceUrl,
    directory: asset.directory, name: '', expectedSHA256: '', expectedSHA512: '' })
})
