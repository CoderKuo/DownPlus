import { readFileSync } from 'node:fs'
import { createElement } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
import ts from 'typescript'
import { afterEach, expect, it } from 'vitest'
import { ResourcePreview } from '@/features/new-task/ResourcePreview'
import { startTitle, startOptions } from '@/features/new-task/StartOptions'
import { parseLinks, linkError } from '@/lib/links'
import { formatSpeedLimit, speedError } from '@/lib/speed'
import { filters, policies, statusNames } from '@/lib/tasks'
import { columns } from '@/lib/tasks-list'
import { english } from './en-US'
import { getLocale, isLocale, localeOptions, setLocale, t } from './index'
import { traditional } from './zh-TW'
import { japanese, korean } from './ja-ko'
import { localize } from './transform'

afterEach(() => setLocale('zh-CN'))

it('switches shared labels and formatters synchronously without losing protocol data', () => {
  const links = parseLinks('magnet:?xt=urn:btih:0123456789012345678901234567890123456789&dn=新建任务')
  expect(getLocale()).toBe('zh-CN')
  expect([filters.all, links.sources[0]?.label]).toEqual(['全部任务', '磁力'])
  setLocale('en-US')
  expect([filters.all, filters.video, statusNames.paused, policies.smart.name, columns.status.title])
    .toEqual(['All tasks', 'Videos', 'Paused', 'Smart', 'Status'])
  expect(links.sources[0]?.label).toBe('Magnet')
  expect(links.urls).toEqual([links.text])
  expect(linkError(parseLinks('invalid'))).toContain('line 1')
  expect(formatSpeedLimit(0)).toBe('Unlimited')
  expect(speedError).not.toMatch(/\p{Script=Han}/u)
  setLocale('zh-CN')
  expect([filters.all, links.sources[0]?.label, columns.status.title]).toEqual(['全部任务', '磁力', '状态'])
})

it('interpolates values once as plain text, even when they resemble translation keys or markup', () => {
  const name = '设置 $t(下载) {{0}} {1} <b>1 & 2</b> $&'
  expect(t('查看详情：{0}', name)).toBe(`查看详情：${name}`)
  setLocale('en-US')
  expect(t('查看详情：{0}', name)).toBe(`View details: ${name}`)
  expect(t('共 {0} 个任务', 1)).toBe('1 task')
  expect(t('共 {0} 个任务', 2)).toBe('2 tasks')
  expect(t('未收录 {0}', name)).toBe(`未收录 ${name}`)
})

it('renders translated TSX and ARIA attributes while keeping media data and command values intact', () => {
  const preview = () => renderToStaticMarkup(createElement(ResourcePreview, {
    result: { kind: 'media', name: '新建任务 <b>设置</b>', size: 128, formats: [
      { id: 'video', quality: '高清', extension: 'mp4', audio: '已完成', subtitle: '文件名' },
    ] },
    formatIndex: 0, confirmed: false, onConfirm() {}, onFormat() {},
  }))
  const plan = { mode: 'paused' as const, priority: 1, time: '' }
  expect(preview()).toContain('清晰度与格式')
  expect(startTitle(plan, 2)).toBe('加入等待（2）')
  setLocale('en-US')
  const markup = preview()
  expect(markup).toContain('aria-label="Resolved links"')
  expect(markup).toContain('Quality and format')
  expect(markup).toContain('新建任务 &lt;b&gt;设置&lt;/b&gt;')
  expect(markup).toContain('高清 · MP4 · Audio: 已完成 · Subtitles: 文件名')
  expect(startTitle(plan, 2)).toBe('Start paused (2)')
  expect(startOptions(plan)).toEqual({ startPaused: true, priority: 1 })
})

it('excludes non-display literals, component keys, URLs, input values and operations', () => {
  const test = localize(`const key = '设置'; const input = 'https://example.org/下载';
    const View = () => <button key="设置" data-action="设置" value="设置" aria-label="设置"
      onClick={() => send('设置')}>{key === '设置' && '设置'}{input}</button>`, 'example.tsx')
  expect(test).toContain(`const key = '设置'; const input = 'https://example.org/下载'`)
  expect(test).toContain('key="设置" data-action="设置" value="设置"')
  expect(test).toContain('aria-label={__downplusI18n.t("设置")}')
  expect(test).toContain(`send('设置')`)
  expect(test).toContain(`key === '设置' && __downplusI18n.t("设置")`)
  expect(test).toContain('{input}')
})

it('translates only the displayed option text, including mapped captions', () => {
  const output = localize(`const picker = <Select value="普通" options={[
    { value: '普通', label: '普通' }, ...values.map(n => ({ value: n, label: \`最多 \${n} 个\` })),
  ]} />`, 'example.tsx')
  expect(output).toContain('value="普通"')
  expect(output).toContain(`value: '普通', label: __downplusI18n.t("普通")`)
  expect(output).toContain('value: n, label: __downplusI18n.t("最多 {0} 个", (n))')
})

it('checks explicitly imported translations and keeps unrelated function arguments untouched', () => {
  const missing = new Set<string>()
  const output = localize(`import { t as tr } from '@/i18n'; tr('设置'); tr('未收录 {0}', file.name); t('操作')`, 'test.ts', missing)
  expect(output).toContain('__downplusI18n.t("设置")')
  expect(output).toContain('__downplusI18n.t("未收录 {0}", (file.name))')
  expect(output).toContain(`t('操作')`)
  expect(localize(`import { t } from '@/i18n'; t('查看详情：{0}', ...args)`, 'test.ts', missing))
    .toContain('__downplusI18n.t("查看详情：{0}", ...args)')
  expect([...missing]).toEqual(['test.ts: "未收录 {0}"'])
})

it('only accepts exact desktop locale codes and ignores malformed events', () => {
  expect(localeOptions.map(({ value }) => value)).toEqual(['zh-CN', 'en-US', 'zh-TW', 'ja-JP', 'ko-KR'])
  setLocale('ja-JP')
  for (const value of [undefined, null, {}, ['zh-CN'], 'ja', 'ko-kr', 'zh-TW ', 'unknown']) {
    expect(isLocale(value)).toBe(false)
    setLocale(value as ReturnType<typeof getLocale>)
    expect(getLocale()).toBe('ja-JP')
  }
})

it('hot switches tables, translated ARIA, count slots and settings while preserving user data', () => {
  const name = '设置 $t(下载) {1} <b>{{0}}</b>'
  const preview = () => renderToStaticMarkup(createElement(ResourcePreview, {
    result: { kind: 'media', name, size: 128, formats: [{ id: 'video', quality: '高清', extension: 'mp4' }] },
    formatIndex: 0, confirmed: false, onConfirm() {}, onFormat() {},
  }))
  for (const [locale, all, state, settings, count, resolved, prefix] of [
    ['zh-TW', '全部任務', '狀態', '儲存設定', '共 2 個任務', '解析結果', '檢視詳細資料：'],
    ['ja-JP', 'すべてのタスク', '状態', '設定を保存', 'タスク 2 件', '解析結果', '詳細を表示：'],
    ['ko-KR', '모든 작업', '상태', '설정 저장', '작업 2개', '분석 결과', '자세히 보기: '],
  ] as const) {
    setLocale(locale)
    expect([getLocale(), filters.all, columns.status.title, t('保存设置'), t('共 {0} 个任务', 2)])
      .toEqual([locale, all, state, settings, count])
    expect(t('查看详情：{0}', name)).toBe(prefix + name)
    expect(preview()).toContain(`aria-label="${resolved}"`)
    expect(preview()).toContain('设置 $t(下载) {1} &lt;b&gt;{{0}}&lt;/b&gt;')
    expect(t('未收录 {0}', name)).toBe(`未收录 ${name}`)
  }
})

it('covers every base message in each bundled locale and preserves argument slots', () => {
  const slots = (s: string) => s.match(/\{\d+\}/g)?.sort() ?? []
  for (const messages of [traditional, japanese, korean]) {
    for (const [key, translation] of Object.entries(messages)) {
      expect(Object.hasOwn(english, key), key).toBe(true)
      expect(slots(translation), key).toEqual(slots(key))
    }
  }
  for (const [locale, messages] of [['zh-TW', traditional], ['ja-JP', japanese], ['ko-KR', korean]] as const) {
    setLocale(locale)
    for (const key of Object.keys(english)) {
      if (key.endsWith('_one')) continue
      expect(messages[key]?.trim(), `${locale} ${key}`).toBeTruthy()
      expect(t(key), `${locale} ${key}`).toBe(messages[key])
    }
  }
})

it('preserves numbered arguments in every English message', () => {
  const slots = (s: string) => s.match(/\{\d+\}/g)?.sort() ?? []
  for (const [key, translation] of Object.entries(english)) expect(slots(translation), key).toEqual(slots(key))
})

it('checks source messages and the syntax of the Vite transform', () => {
  const missing = new Set<string>()
  const skipped = new Set<string>()
  const files = ts.sys.readDirectory('src', ['.ts', '.tsx'], ['**/i18n/**', '**/*.test.ts', '**/*.d.ts', '**/main.tsx'])
  expect(files).toContain('src/app/App.tsx')
  for (const path of files) {
    const localized = localize(readFileSync(path, 'utf8'), path.slice(4), missing)
    const source = ts.createSourceFile(path, localized, ts.ScriptTarget.Latest, true)
    const check = (node: ts.Node) => {
      if ((ts.isStringLiteralLike(node) || ts.isTemplateLiteralToken(node) || ts.isJsxText(node)) && /\p{Script=Han}/u.test(node.text)) {
        if (!ts.isCallExpression(node.parent) || node.parent.expression.getText() !== '__downplusI18n.t') {
          skipped.add(`${path}: ${node.getText()}`)
        }
      }
      ts.forEachChild(node, check)
    }
    check(source)
    const { diagnostics } = ts.transpileModule(localized, {
      fileName: path, reportDiagnostics: true,
      compilerOptions: { target: ts.ScriptTarget.ES2022, jsx: ts.JsxEmit.ReactJSX },
    })
    expect(diagnostics?.map(d => {
      const at = d.start ?? 0
      return [d.messageText, localized.slice(Math.max(0, at - 100), at + 100)]
    }), path).toEqual([])
  }
  expect([...skipped, ...missing]).toEqual([])
})
