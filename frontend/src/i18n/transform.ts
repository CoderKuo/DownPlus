import ts from 'typescript'
import type { Plugin } from 'vite'
import { english } from './en-US'

// Only these pure module-scope label tables are recreated when the locale changes.
// Never rebuild React components, stores, state initializers or general module code.
const tables: Record<string, string[]> = {
  'components/layout/Sidebar.tsx': ['themes'],
  'features/centers/Cloud.tsx': ['operations'],
  'features/centers/Plugins.tsx': ['types', 'grants'],
  'features/centers/Settings.tsx': ['sections', 'integrations'],
  'features/centers/Toolbox.tsx': ['tools'],
  'features/sharing/Sharing.tsx': ['posterLabels', 'shareDefaults'],
  'features/fleet/RemoteTasks.tsx': ['statusNames'],
  'features/downloads/actions.ts': ['actions'],
  'features/downloads/TaskList.tsx': ['orders'],
  'features/downloads/TaskRow.tsx': ['when'],
  'features/new-task/StartOptions.tsx': ['modes'],
  'features/task-detail/ConfirmTask.tsx': ['prompts', 'changed'],
  'features/task-detail/TaskDetail.tsx': ['dateFormat'],
  'features/task-detail/TaskInsights.tsx': ['tabs', 'eventDate'],
  'features/task-detail/TransferPanel.tsx': ['kinds', 'modes', 'decisions'],
  'lib/speed.ts': ['speedError'],
  'lib/tasks-list.ts': ['columns', 'compare'],
  'lib/tasks.ts': ['taskFilters', 'categories', 'filters', 'statusNames', 'routeNames', 'policies', 'reasons'],
}

const displayProps = new Set(['title', 'label', 'description', 'submit', 'placeholder', 'aria-label', 'aria-valuetext', 'empty', 'hint', 'message'])
// Display-only variables or helper functions outside JSX. Keep these scoped by
// file: a similarly named value in a request builder is not a label.
const displaySites: Record<string, string[]> = {
  'components/ui/time-picker.tsx': ['buttonLabel'],
  'features/centers/Cloud.tsx': ['validate'],
  'features/centers/Settings.tsx': ['invalid'],
  'features/sharing/Sharing.tsx': ['errorLabel', 'createShare'],
  'features/fleet/RemoteTasks.tsx': ['actionLabel'],
  'features/downloads/actions.ts': ['taskActionLabel'],
  'features/downloads/SpeedLimitDialog.tsx': ['description'],
  'features/downloads/TaskList.tsx': ['label'],
  'features/downloads/TaskRow.tsx': ['wait', 'source'],
  'features/new-task/ResourcePreview.tsx': ['formatLabel'],
  'features/new-task/StartOptions.tsx': ['startTitle'],
  'features/task-detail/TaskDetail.tsx': ['hashes'],
  'lib/links.ts': ['linkError'],
  'lib/speed.ts': ['formatSpeedLimit'],
  'lib/tasks.ts': ['priorityName', 'remaining'],
  'lib/utils.ts': ['validateURL', 'validateHashes', 'errorText', 'formatBytes'],
}
const punctuation = /[\p{Script=Han}、。：（）]/u
const runtime = '__downplusI18n'

// Explicit source contexts, not translation of arbitrary strings at runtime. In
// particular, attribute values, command names, comparison operands, object keys,
// URLs, user input and data received over the desktop bridge aren't messages.
function displayLiteral(node: ts.Node, file: string): boolean {
  for (let child = node, parent = node.parent; parent; child = parent, parent = parent.parent) {
    if (ts.isJsxAttribute(parent)) {
      const name = parent.name.getText()
      return displayProps.has(name) || (name === 'name' && parent.parent.parent.tagName.getText() === 'Row')
    }
    if (ts.isJsxExpression(parent) && !ts.isJsxAttribute(parent.parent)) return true
    if (ts.isBinaryExpression(parent)) {
      if (parent.operatorToken.kind === ts.SyntaxKind.BarBarEqualsToken && parent.left.getText() === 'problem') return true
      if (![ts.SyntaxKind.PlusToken, ts.SyntaxKind.BarBarToken, ts.SyntaxKind.AmpersandAmpersandToken,
        ts.SyntaxKind.QuestionQuestionToken].includes(parent.operatorToken.kind)) return false
    }
    if (ts.isPropertyAssignment(parent)) {
      if (parent.name === child || ['id', 'key', 'value', 'url', 'path', 'action', 'kind'].includes(parent.name.getText())) return false
      if (parent.name.getText() === 'label') {
        if (file === 'lib/links.ts') return true
        // Only translate literal Select captions, never IDs, submitted values or service data.
        const attr = ts.findAncestor(parent, ts.isJsxAttribute)
        if (attr?.name.getText() === 'options' && attr.parent.parent.tagName.getText() === 'Select') return true
      }
    }
    if (ts.isCallExpression(parent)) {
      // Pass through chains such as labels.filter(...).join(...) to inspect
      // their enclosing formatter; never assume the arguments are all labels.
      if (parent.expression === child) continue
      const callee = parent.expression.getText()
      if (file === 'lib/links.ts' && callee.endsWith('.map') && ts.isArrowFunction(child)) return child.body === node
      if (callee === 'pageButton') return parent.arguments[1] === child
      if (file === 'features/fleet/RemoteTasks.tsx' && callee === 'setNotice') return parent.arguments[0] === child
      if (file === 'features/new-task/NewTask.tsx' && callee === 'setTemplateError') return parent.arguments[0] === child
      if (['notify', 'setStatus', 'setInvalid', 'setError'].includes(callee)) return parent.arguments[0] === child
      if (callee.endsWith('.join')) return ts.isStringLiteral(child) && child.text === '、'
      if (callee === 'invalid.split') return ts.isStringLiteral(child) && child.text === '。'
      return file === 'features/centers/Cloud.tsx' && callee.endsWith('.replace') && parent.arguments[1] === child
    }
    if (ts.isNewExpression(parent)) return parent.expression.getText() === 'Error' ||
      (parent.expression.getText() === 'Map' && file === 'features/centers/Plugins.tsx')
    if (ts.isVariableDeclaration(parent)) return !!displaySites[file]?.includes(parent.name.getText()) ||
      !!tables[file]?.includes(parent.name.getText())
    if (ts.isFunctionDeclaration(parent)) return !!parent.name && !!displaySites[file]?.includes(parent.name.text)
    if (ts.isTypeNode(parent) || ts.isElementAccessExpression(parent) && parent.argumentExpression === child) return false
  }
  return false
}

function jsxText(node: ts.JsxText) {
  return node.text.replace(/^\s*\n\s*|\s*\n\s*$/g, '')
}

// Use the same compiler in development, production and tests. Keep the original
// source (including JSX whitespace and comments) outside the selected AST spans.
export function localize(code: string, file: string, missing: Set<string> = new Set()) {
  const source = ts.createSourceFile(file, code, ts.ScriptTarget.Latest, true)
  const start = (node: ts.Node) => ts.isJsxText(node) || ts.isSourceFile(node) ? node.pos : node.getStart(source)
  const explicit = new Set<string>()
  for (const statement of source.statements) {
    if (!ts.isImportDeclaration(statement) || !ts.isStringLiteral(statement.moduleSpecifier) ||
        statement.moduleSpecifier.text !== '@/i18n') continue
    const names = statement.importClause?.namedBindings
    if (names && ts.isNamedImports(names)) {
      for (const name of names.elements) {
        if ((name.propertyName ?? name.name).text === 't') explicit.add(name.name.text)
      }
    }
  }
  function translate(key: string, slots: ts.Expression[] = []) {
    const args = [JSON.stringify(key), ...slots.map(slot => ts.isSpreadElement(slot) ? emit(slot) : `(${emit(slot)})`)]
    if (!Object.hasOwn(english, key)) missing.add(`${file}: ${JSON.stringify(key)}`)
    return `${runtime}.t(${args.join(', ')})`
  }

  // Only group explicitly catalogued phrases such as `共 {0} 个任务`. In mixed
  // markup, keep React nodes, conditional rendering and event handlers untouched.
  function phrase(node: ts.JsxElement | ts.JsxFragment): string | undefined {
    const slots: ts.Expression[] = []
    let key = ''
    for (const child of node.children) {
      if (ts.isJsxText(child)) key += jsxText(child)
      else if (ts.isJsxExpression(child) && child.expression) key += `{${slots.push(child.expression) - 1}}`
      else return
    }
    if (!slots.length || !Object.hasOwn(english, key)) return
    const open = ts.isJsxElement(node) ? node.openingElement : node.openingFragment
    const close = ts.isJsxElement(node) ? node.closingElement : node.closingFragment
    return `${emit(open)}{${translate(key, slots)}}${close.getText(source)}`
  }

  function emit(node: ts.Node): string {
    // Normalize explicit t() calls too, so they receive identical dictionary and
    // skipped-literal checks. Keep data arguments untouched by the translator.
    if (ts.isCallExpression(node) && ts.isIdentifier(node.expression) && explicit.has(node.expression.text)) {
      const [key, ...slots] = node.arguments
      if (key && ts.isStringLiteralLike(key)) return translate(key.text, slots)
    }
    if (ts.isVariableStatement(node) && ts.isSourceFile(node.parent) && node.declarationList.declarations.length === 1) {
      const decl = node.declarationList.declarations[0]!
      const name = decl.name.getText(source)
      if (decl.initializer && tables[file]?.includes(name)) {
        const exported = node.modifiers?.some(mod => mod.kind === ts.SyntaxKind.ExportKeyword)
        return `${exported ? 'export ' : ''}let ${name}; ${runtime}.bindLabels(() => { ${name} = ${emit(decl.initializer)} }, import.meta.hot);`
      }
    }
    if (ts.isJsxElement(node) || ts.isJsxFragment(node)) {
      const group = phrase(node)
      if (group) return group
    }
    if (ts.isJsxText(node)) {
      const text = jsxText(node)
      return punctuation.test(text) ? `{${translate(text)}}` : node.text
    }
    // Protocol labels are kept in a form's parsed links. A getter translates the
    // static label when read, without reparsing or replacing that user's links.
    if (file === 'lib/links.ts' && ts.isPropertyAssignment(node) && node.name.getText() === 'label' &&
        ts.isStringLiteral(node.initializer) && punctuation.test(node.initializer.text)) {
      return `get label() { return ${translate(node.initializer.text)} }`
    }
    if (ts.isStringLiteral(node) || ts.isNoSubstitutionTemplateLiteral(node)) {
      if (node.text === 'zh-CN' && ts.isNewExpression(node.parent) &&
          ['Intl.DateTimeFormat', 'Intl.Collator'].includes(node.parent.expression.getText())) return `${runtime}.getLocale()`
      if (punctuation.test(node.text) && displayLiteral(node, file)) {
        const call = translate(node.text)
        return ts.isJsxAttribute(node.parent) ? `{${call}}` : call
      }
    }
    if (ts.isTemplateExpression(node)) {
      const key = node.head.text + node.templateSpans.map(({ literal }, i) => `{${i}}${literal.text}`).join('')
      if (punctuation.test(key) && displayLiteral(node, file)) return translate(key, node.templateSpans.map(span => span.expression))
    }
    let cursor = start(node)
    let result = ''
    ts.forEachChild(node, child => {
      result += code.slice(cursor, start(child)) + emit(child)
      cursor = child.end
    })
    result += code.slice(cursor, node.end)
    // React.memo skips the parent render. Subscribe inside its render function
    // rather than changing keys or remounting rows (which loses focus and state).
    if (ts.isBlock(node) && ts.isFunctionExpression(node.parent) && ts.isCallExpression(node.parent.parent) &&
        node.parent.parent.expression.getText() === 'memo') return `{ ${runtime}.useLocale();${result.slice(1)}`
    if (file === 'features/downloads/TaskList.tsx' && ts.isArrayLiteralExpression(node) && ts.isCallExpression(node.parent)
        && node.parent.expression.getText() === 'useMemo' && node.parent.arguments[0]?.getText().includes('createListSelector(')) {
      return `[${runtime}.getLocale(), ${result.slice(1)}`
    }
    return result
  }

  const result = emit(source)
  return result === code ? code : `import * as ${runtime} from '@/i18n'\n${result}`
}

export function localePlugin(): Plugin {
  let root: string
  return {
    name: 'downplus:messages', enforce: 'pre',
    configResolved(config) { root = `${config.root.replaceAll('\\', '/')}/src/` },
    transform(code, id) {
      if (!id.startsWith(root) || !/\.tsx?$/.test(id) || /\.(?:test|d)\.ts$/.test(id)) return
      const file = id.slice(root.length)
      if (file.startsWith('i18n/') || file === 'main.tsx' || file.startsWith('types/')) return
      const result = localize(code, file)
      if (result !== code) return { code: result, map: null }
    },
  }
}
