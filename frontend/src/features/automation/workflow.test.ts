import { describe, expect, it } from 'vitest'
import { setLocale } from '@/i18n'
import { kindLabel, reordered, workflowInput, type Workflow } from './workflow'

const sample: Workflow = { enabled: false, notifyFailure: false, name: ' backup ', extensions: [], steps: [{ kind: 'verify' }, { kind: 'extract' }] }

describe('workflow editor', () => {
  it('requires a narrow extension scope and safe step options', () => {
    for (const types of ['', '*.zip', '.', 'zip pdf', '../zip', 'zip;rar', 'txt']) expect(() => workflowInput(sample, types)).toThrow()
    expect(workflowInput(sample, 'ZIP ，.7Z,zip .rar')).toEqual({ ...sample, name: 'backup', extensions: ['zip', '7z', 'rar'] })
    expect(() => workflowInput({ ...sample, steps: [] }, 'zip')).toThrow()
    for (const kind of ['move', 'sync'] as const) expect(() => workflowInput({ ...sample, steps: [{ kind }] }, 'zip')).toThrow()
    for (const value of ['{name}.exe', '/tmp/{name}{ext}', '{ext}', '{unknown}-{name}{ext}']) {
      expect(() => workflowInput({ ...sample, steps: [{ kind: 'rename', value }] }, 'zip')).toThrow()
    }
  })
  it('keeps step parameters and the original order intact while reordering', () => {
    const steps = [...sample.steps, { kind: 'rename' as const, value: '{date}-{name}{ext}' }]
    const moved = reordered(steps, 2, 1)
    expect(workflowInput({ ...sample, steps: moved }, 'zip').steps).toEqual([steps[0], steps[2], steps[1]])
    expect(steps[1]?.kind).toBe('extract')
    expect(reordered(steps, 0, -1)).toBe(steps)
  })
  it('translates captions without altering stored identifiers', () => {
    try {
      setLocale('en-US')
      expect(kindLabel('verify')).toBe('Verify file')
      expect(workflowInput(sample, 'zip').steps[1]?.kind).toBe('extract')
    } finally { setLocale('zh-CN') }
  })
})
