import assert from 'node:assert/strict'
import { Buffer } from 'node:buffer'
import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { test } from 'node:test'
import { fileURLToPath, URL } from 'node:url'

import { build } from 'esbuild'
import ts from 'typescript-eslint'
import { compileScript, parse } from 'vue/compiler-sfc'
import parser from 'vue-eslint-parser'

const webDir = fileURLToPath(new URL('../', import.meta.url))
const sessionsDir = join(webDir, 'src/features/sessions')
const mountedComponents = ['SessionActionDialog', 'WorkspaceFiles', 'WorkspaceChanges']

for (const name of ['AgentMessage', 'AgentRichContent', 'WorkspaceRepository']) {
  test(`${name} creates async components at module scope`, () => {
    const filename = join(sessionsDir, `${name}.vue`)
    const { descriptor, errors } = parse(readFileSync(filename, 'utf8'), { filename })
    assert.deepEqual(errors, [])
    assert.ok(!/\bdefineAsyncComponent\s*\(/u.test(descriptor.scriptSetup?.content ?? ''),
      `${name}.vue calls defineAsyncComponent inside <script setup>`)
  })
}

test('instance settings template handlers route draft writes through updateDraft', () => {
  const filePath = join(sessionsDir, 'InstanceSettings.vue')
  const { ast, visitorKeys } = parser.parseForESLint(readFileSync(filePath, 'utf8'), { filePath, parser: ts.parser })
  const directWrites = []
  parser.AST.traverseNodes(ast.templateBody, {
    visitorKeys,
    enterNode(node) {
      if (node.type === 'AssignmentExpression' && node.left.type === 'MemberExpression' && node.left.object.name === 'drafts') {
        directWrites.push(node.loc.start.line)
      }
    },
    leaveNode() {},
  })
  assert.deepEqual(directWrites, [], 'template lines that write drafts directly')
})

const { outputFiles } = await build({
  stdin: {
    contents: `export { createRenderer } from 'vue'
      export { createPinia } from 'pinia'
      ${mountedComponents.map(name => `export { default as ${name} } from './src/features/sessions/${name}.vue'`).join('\n')}`,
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
        const name = mountedComponents.find(name => path.endsWith(`/${name}.vue`))
        return name ? { path: join(sessionsDir, `${name}.vue`), namespace: 'session-sfc' } : { path, namespace: 'ui-stub' }
      })
      plugin.onLoad({ filter: /.*/, namespace: 'session-sfc' }, ({ path }) => {
        const { descriptor } = parse(readFileSync(path, 'utf8'), { filename: path })
        return {
          contents: compileScript(descriptor, { id: path, inlineTemplate: true }).content,
          loader: 'ts',
          resolveDir: sessionsDir,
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
    const element = { tag, props: {} }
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
  const names = ['component.TSX', 'config.JSON', 'README.md', 'image.avif', 'program.c', 'unknown']
  const entries = names.map(name => ({ path: name, name, directory: false, status: 'M' }))
  const files = mount(t, WorkspaceFiles, { files: { entries }, folder: '.', root: '.', busy: false })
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
  assert.deepEqual(Object.keys(fileIcons).sort(), [...names].sort())
  assert.deepEqual(changeIcons, fileIcons)
})
