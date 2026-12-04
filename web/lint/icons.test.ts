import assert from 'node:assert/strict'
import { readFileSync, readdirSync } from 'node:fs'
import { join } from 'node:path'
import test from 'node:test'

import catalog from '@iconify-json/ri/icons.json' with { type: 'json' }
import ts from 'typescript-eslint'
import parser from 'vue-eslint-parser'

const src = join(import.meta.dirname, '..', 'src')
const registryPath = join(src, 'shared/ui/icons.ts')

function parse(filePath) {
  return parser.parseForESLint(readFileSync(filePath, 'utf8'), { filePath, parser: ts.parser })
}

const { body } = parse(registryPath).ast
const registry = body.flatMap((node) => node.type === 'ExportNamedDeclaration' && node.declaration?.type === 'VariableDeclaration'
  ? node.declaration.declarations : []).find((declaration) => declaration.id.name === 'icons')?.init?.expression
const sourceFiles = readdirSync(src, { recursive: true, withFileTypes: true })
  .filter((entry) => entry.isFile())
  .map((entry) => join(entry.parentPath, entry.name))

test('every registry entry imports the matching Iconify icon', () => {
  assert.equal(registry?.type, 'ObjectExpression', 'expected an icon registry object')
  const imports = new Map()
  for (const node of body) {
    if (node.type !== 'ImportDeclaration' || !node.source.value.startsWith('~icons/')) continue
    assert.equal(node.importKind, 'value')
    assert.equal(node.specifiers.length, 1)
    assert.equal(node.specifiers[0].type, 'ImportDefaultSpecifier')
    imports.set(node.specifiers[0].local.name, node.source.value)
  }

  const registeredNames = new Set()
  for (const property of registry.properties) {
    const name = property.key?.value
    assert.ok(Object.hasOwn(catalog.icons, name), `unknown Iconify icon ${name}`)
    assert.ok(!registeredNames.has(name), `duplicate icon ${name}`)
    registeredNames.add(name)
    assert.equal(imports.get(property.value?.name), `~icons/ri/${name}`, `wrong import for ${name}`)
    imports.delete(property.value.name)
  }
  assert.deepEqual([...imports.values()], [], 'icon imports outside the registry')
})

test('every registered icon is referenced in application source', () => {
  assert.equal(registry?.type, 'ObjectExpression', 'expected an icon registry object')
  const unused = new Set(registry.properties.map((property) => property.key?.value))
  for (const path of sourceFiles) {
    if (path === registryPath || !/\.(?:js|ts|vue)$/u.test(path)) continue
    const { ast, visitorKeys } = parse(path)
    const visitor = {
      visitorKeys,
      enterNode(node) {
        if (node.type === 'Literal' || node.type === 'VLiteral') unused.delete(node.value)
        if (node.type === 'TemplateLiteral' && node.expressions.length === 0) unused.delete(node.quasis[0].value.cooked)
      },
      leaveNode() {},
    }
    parser.AST.traverseNodes(ast, visitor)
    if (ast.templateBody) parser.AST.traverseNodes(ast.templateBody, visitor)
  }
  assert.deepEqual([...unused], [], 'icons with no source reference')
})

test('application source has no RemixIcon font imports or classes', () => {
  for (const path of sourceFiles) {
    assert.doesNotMatch(readFileSync(path, 'utf8'), /(?<![\w-])(?:remixicon\b|ri-)/iu, path)
  }
})
