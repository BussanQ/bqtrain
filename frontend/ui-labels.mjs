import { parse } from '@vue/compiler-sfc'
import { parse as parseModule, parseExpression } from '@babel/parser'
import MagicString from 'magic-string'

// Translate UI literals at compile time. Runtime model output, user titles,
// form values, code examples, prompts and control expressions aren't labels.
const chinese = /[\u3400-\u9fff]/
const attributes = new Set([
  'title',
  'aria-label',
  'aria-description',
  'placeholder',
  'alt',
  'label',
  'description',
  'hint',
  'help',
  'empty',
  'subtitle',
  'tooltip',
  'info',
])
const ignoredTags = new Set(['code', 'pre', 'script', 'style', 'kbd'])
const expression = (value) =>
  '$label(' +
  JSON.stringify(value).replaceAll('<', '\\u003c').replaceAll('>', '\\u003e').replaceAll('}', '\\u007d') +
  ')'
function displayed(n, visit) {
  if (!n) return
  switch (n.type) {
    case 'StringLiteral':
      if (chinese.test(n.value)) visit(n)
      break
    case 'LogicalExpression':
      displayed(n.right, visit)
      break
    case 'ConditionalExpression':
      displayed(n.consequent, visit)
      displayed(n.alternate, visit)
      break
    case 'BinaryExpression':
      if (n.operator === '+') {
        displayed(n.left, visit)
        displayed(n.right, visit)
      }
      break
    case 'ParenthesizedExpression':
      displayed(n.expression, visit)
      break
  }
}
function literalExpression(n, source, html, visit) {
  if (!chinese.test(n.content)) return
  const start = n.loc.start.offset
  let node
  try {
    node = parseExpression(n.loc.source, { plugins: ['typescript'] })
  } catch {
    return
  }
  displayed(node, (child) => {
    if (!visit(child.value)) return
    let result = expression(child.value)
    if (html) result = result.replaceAll('&', '&amp;').replaceAll('"', '&quot;').replaceAll("'", '&#39;')
    source.overwrite(start + child.start, start + child.end, result)
  })
}
// Limit script transforms to literal arguments at the UI boundary.
// For example, notify(prefix + file.name) must not translate the filename.
const dialogs = new Map([
  ['notify', [0]],
  ['confirmAction', [0, 1]],
  ['pick', [1]],
])
function scriptLabels(source, offset, out, visit) {
  if (
    !chinese.test(source) ||
    !/(?:notify|confirmAction|pick|label|uiText|translateUI|tr|Error)\s*\(/.test(source)
  )
    return
  const program = parseModule(source, { sourceType: 'module', plugins: ['typescript'] }).program
  const calls = new Map()
  for (const n of program.body) {
    if (n.type !== 'ImportDeclaration' || !/(?:^|\/)api(?:\.ts)?$/.test(n.source.value)) continue
    for (const member of n.specifiers) {
      const args = dialogs.get(member.imported?.name)
      if (args) calls.set(member.local.name, args)
    }
  }
  let changed = false
  function walk(n) {
    if (!n || typeof n !== 'object') return
    if ((n.type === 'CallExpression' || n.type === 'NewExpression') && n.callee.type === 'Identifier') {
      const name = n.callee.name
      if (['label', 'tr', 'uiText', 'translateUI', 'threadLabel'].includes(name))
        displayed(n.arguments[0], (c) => visit(c.value))
      const args = n.type === 'NewExpression' && name === 'Error' ? [0] : calls.get(name) || []
      for (const index of args) {
        displayed(n.arguments[index], (c) => {
          if (visit(c.value)) {
            out.overwrite(offset + c.start, offset + c.end, '__bqText(' + JSON.stringify(c.value) + ')')
            changed = true
          }
        })
      }
    }
    for (const [key, value] of Object.entries(n)) {
      if (['loc', 'extra', 'trailingComments', 'leadingComments', 'innerComments'].includes(key)) continue
      if (Array.isArray(value)) value.forEach(walk)
      else if (value?.type) walk(value)
    }
  }
  walk(program)
  if (changed) out.appendLeft(offset, "\nimport {label as __bqText} from '/src/words';\n")
}
export function transformLabels(code, id, visit = () => true) {
  const vue = id.endsWith('.vue')
  const component = vue ? parse(code, { filename: id }).descriptor : null
  const ast = component?.template?.ast
  const out = new MagicString(code)
  if (vue) {
    for (const script of [component.script, component.scriptSetup])
      if (script) scriptLabels(script.content, script.loc.start.offset, out, visit)
  } else scriptLabels(code, 0, out, visit)
  function walk(n, parent) {
    if (n.type === 1) {
      if (ignoredTags.has(n.tag) || n.props.some((p) => p.name === 'data-no-translate' || p.name === 'v-pre'))
        return
      for (const p of n.props) {
        if (
          p.type === 6 &&
          p.value &&
          attributes.has(p.name) &&
          chinese.test(p.value.content) &&
          visit(p.value.content)
        ) {
          const label = expression(p.value.content)
            .replaceAll('&', '&amp;')
            .replaceAll('"', '&quot;')
            .replaceAll("'", '&#39;')
          out.overwrite(p.loc.start.offset, p.loc.end.offset, ':' + p.name + '="' + label + '"')
        } else if (p.type === 7 && p.name === 'bind' && attributes.has(p.arg?.content) && p.exp)
          literalExpression(p.exp, out, true, visit)
      }
    }
    if (n.type === 2 && parent?.tag !== 'textarea' && chinese.test(n.content)) {
      // A select without an explicit value uses its text as a form value.
      if (parent.tag === 'option' && !parent.props.some((p) => p.name === 'value' || p.arg?.content === 'value'))
        return
      const raw = n.loc.source
      const text = n.content.trim()
      if (visit(text))
        out.overwrite(
          n.loc.start.offset,
          n.loc.end.offset,
          raw.match(/^\s*/)[0] + '{{ ' + expression(text) + ' }}' + raw.match(/\s*$/)[0]
        )
    }
    if (n.type === 5) literalExpression(n.content, out, false, visit)
    for (const child of n.children || []) walk(child, n)
  }
  if (ast) walk(ast)
  if (!out.hasChanged()) return
  return { code: out.toString(), map: out.generateMap({ hires: true, source: id, includeContent: true }) }
}
export function labels() {
  return {
    name: 'bqtrain-ui-labels',
    enforce: 'pre',
    transform(source, id) {
      if (!/\.(vue|ts)$/.test(id) || id.endsWith('.d.ts') || id.includes('node_modules') || !id.includes('/src/'))
        return
      return transformLabels(source, id)
    },
  }
}
