import assert from 'node:assert/strict'
import { Buffer } from 'node:buffer'
import { readFileSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { test } from 'node:test'
import { fileURLToPath, URL } from 'node:url'

import { build } from 'esbuild'
import ts from 'typescript-eslint'
import { compileScript, parse } from 'vue/compiler-sfc'
import parser from 'vue-eslint-parser'

const webDir = fileURLToPath(new URL('../', import.meta.url))
const featuresDir = join(webDir, 'src/features')
const mountedComponents = {
  SessionActionDialog: 'sessions',
  WorkspaceFiles: 'workspace',
  WorkspaceFileRow: 'workspace',
  WorkspaceChanges: 'workspace',
}

for (const [name, feature] of Object.entries({
  AgentMessage: 'sessions',
  AgentRichContent: 'sessions',
  WorkspaceRepository: 'workspace',
})) {
  test(`${name} creates async components at module scope`, () => {
    const filename = join(featuresDir, feature, `${name}.vue`)
    const { descriptor, errors } = parse(readFileSync(filename, 'utf8'), { filename })
    assert.deepEqual(errors, [])
    assert.match(descriptor.script?.content ?? '', /\bdefineAsyncComponent\s*\(/u)
    assert.ok(!/\bdefineAsyncComponent\s*\(/u.test(descriptor.scriptSetup?.content ?? ''),
      `${name}.vue calls defineAsyncComponent inside <script setup>`)
  })
}

test('instance settings route draft writes through updateDraft', () => {
  const filePath = join(featuresDir, 'settings/InstanceSettings.vue')
  const { ast, visitorKeys } = parser.parseForESLint(readFileSync(filePath, 'utf8'), { filePath, parser: ts.parser })
  const directWrites = []
  const visitor = {
    visitorKeys,
    enterNode(node) {
      const target = node.type === 'AssignmentExpression' ? node.left
        : node.type === 'UnaryExpression' && node.operator === 'delete' ? node.argument : undefined
      if (target?.type !== 'MemberExpression' || target.object.name !== 'drafts') return

      for (let parent = node.parent; parent; parent = parent.parent) {
        if (parent.type === 'FunctionDeclaration' && parent.id?.name === 'updateDraft') return
      }
      directWrites.push(node.loc.start.line)
    },
    leaveNode() {},
  }
  assert.ok(ast.templateBody)
  parser.AST.traverseNodes(ast, visitor)
  parser.AST.traverseNodes(ast.templateBody, visitor)
  assert.deepEqual(directWrites, [], 'lines that write drafts outside updateDraft')
})

const { outputFiles } = await build({
  stdin: {
    contents: `export { createRenderer } from 'vue'
      export { createPinia } from 'pinia'
      ${Object.entries(mountedComponents).map(([name, feature]) =>
        `export { default as ${name} } from './src/features/${feature}/${name}.vue'`).join('\n')}`,
    resolveDir: webDir,
  },
  platform: 'node',
  format: 'esm',
  bundle: true,
  write: false,
  plugins: [{
    name: 'test-session-component-regressions',
    setup(plugin) {
      plugin.onResolve({ filter: /\.vue$/ }, ({ path }) => {
        const name = Object.keys(mountedComponents).find(name => path.endsWith(`/${name}.vue`))
        return name
          ? { path: join(featuresDir, mountedComponents[name], `${name}.vue`), namespace: 'feature-sfc' }
          : { path, namespace: 'ui-stub' }
      })
      plugin.onLoad({ filter: /.*/, namespace: 'feature-sfc' }, ({ path }) => {
        const { descriptor } = parse(readFileSync(path, 'utf8'), { filename: path })
        return {
          contents: compileScript(descriptor, { id: path, inlineTemplate: true }).content,
          loader: 'ts',
          resolveDir: dirname(path),
        }
      })
      plugin.onLoad({ filter: /.*/, namespace: 'ui-stub' }, () => ({
        contents: `import { h } from 'vue'
          export default { inheritAttrs: false, render() {
            return h('div', this.$attrs, Object.values(this.$slots).flatMap(slot => slot()))
          } }`,
        resolveDir: webDir,
      }))
      plugin.onResolve({ filter: /\?sharedworker$/ }, ({ path }) => ({ path, namespace: 'worker-stub' }))
      plugin.onLoad({ filter: /.*/, namespace: 'worker-stub' }, () => ({
        contents: 'export default class { constructor() { throw new Error("Unexpected session list worker") } }',
      }))
    },
  }],
  footer: { js: '//# sourceURL=session-component-regressions.test.bundle.js' },
})
const bundle = 'data:text/javascript;base64,' + Buffer.from(outputFiles[0].contents).toString('base64')
const { createRenderer, createPinia, SessionActionDialog, WorkspaceFiles, WorkspaceChanges } = await import(bundle)

function mount(t, component, props) {
  const elements = []
  function node(tag) {
    const element = { tag, props: {}, style: {} }
    elements.push(element)
    return element
  }
  const renderer = createRenderer({
    createElement: node,
    createText: () => ({}),
    createComment: () => ({}),
    patchProp(element, key, _, value) {
      element.props[key] = value
    },
    insert(element, parent) {
      element.parent = parent
    },
    parentNode: element => element.parent,
    nextSibling: () => null,
    remove() {},
    setText() {},
    setElementText() {},
  })
  const app = renderer.createApp(component, props).use(createPinia())
  const instance = app.mount({})
  let mounted = true
  const unmount = () => {
    if (!mounted) return
    app.unmount()
    mounted = false
  }
  t.after(unmount)
  return { elements, instance, unmount }
}

for (const action of ['pin', 'rename', 'remove']) {
  test(`unmounting the session action dialog aborts ${action} HTTP requests`, async t => {
    const { promise, resolve } = Promise.withResolvers()
    const fetch = t.mock.method(globalThis, 'fetch', () => promise)
    const { elements, instance, unmount } = mount(t, SessionActionDialog)
    const pending = instance.perform(action, { id: 'session', title: 'Session', pinned: false })
    if (action !== 'pin') await pending
    const submitted = action === 'pin'
      ? pending
      : elements.find(element => element.tag === 'form').props.onSubmit({ preventDefault() {} })

    try {
      assert.equal(fetch.mock.callCount(), 1)
      const { method, signal } = fetch.mock.calls[0].arguments[1]
      assert.equal(method, action === 'remove' ? 'DELETE' : 'PATCH')
      assert.ok(signal, `${action} HTTP request did not receive an abort signal`)
      assert.equal(signal.aborted, false)
      unmount()
      assert.equal(signal.aborted, true)
    } finally {
      unmount()
      resolve(new globalThis.Response(null, { status: 204 }))
      await submitted
    }
  })
}

test('workspace Files and Changes use the same icon for each file extension', t => {
  // The actual shared UiNav checks the type of its host element.
  Object.defineProperty(globalThis, 'HTMLElement', { configurable: true, value: class {} })
  const expectedIcons = {
    'component.jsx': 'file-code-line',
    'component.TSX': 'file-code-line',
    'config.JSON': 'braces-line',
    'config.yaml': 'braces-line',
    'config.yml': 'braces-line',
    'config.toml': 'braces-line',
    'config.xml': 'braces-line',
    'README.md': 'markdown-line',
    'report.csv': 'file-excel-2-line',
    'report.pdf': 'file-pdf-2-line',
    'image.avif': 'image-line',
    'favicon.ico': 'image-line',
    'program.c': 'file-code-line',
    'program.cpp': 'file-code-line',
    unknown: 'file-text-line',
  }
  const entries = Object.keys(expectedIcons).map(name => ({ path: name, name, directory: false, status: 'M' }))
  const files = mount(t, WorkspaceFiles, { sessionId: 'session', files: { entries }, folder: '.', root: '.', busy: false })
  const changes = mount(t, WorkspaceChanges, { changes: { entries }, busy: false, commitBlocked: false })
  t.after(() => Reflect.deleteProperty(globalThis, 'HTMLElement'))
  function icons(view, rowClass, iconClass) {
    return Object.fromEntries(view.elements.filter(element => element.props.class === iconClass)
      .map(element => {
        assert.ok(element.parent.props.class.includes(rowClass))
        return [element.parent.props.title, element.props.name]
      }))
  }
  const fileIcons = icons(files, 'files-row', 'files-entry-icon')
  const changeIcons = icons(changes, 'change-file-row', 'change-file-icon')
  assert.deepEqual(fileIcons, expectedIcons)
  assert.deepEqual(changeIcons, fileIcons)
})
