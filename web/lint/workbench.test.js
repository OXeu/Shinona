import assert from 'node:assert/strict'
import { Buffer } from 'node:buffer'
import { readFileSync } from 'node:fs'
import { setImmediate } from 'node:timers/promises'
import { test } from 'node:test'
import { fileURLToPath, URL } from 'node:url'
import { build } from 'esbuild'
import { compileScript, parse } from 'vue/compiler-sfc'

const rightPanelPath = fileURLToPath(new URL('../src/features/sessions/RightSidePanel.vue', import.meta.url))
const repoPanelPath = fileURLToPath(new URL('../src/features/sessions/WorkspaceRepository.vue', import.meta.url))
const sessionsDir = fileURLToPath(new URL('../src/features/sessions', import.meta.url))

const realVueFiles = new Map([
  ['RightSidePanel.vue', rightPanelPath],
  ['WorkspaceRepository.vue', repoPanelPath],
])

const { outputFiles } = await build({
  stdin: {
    contents: `export { default as RightSidePanel } from './src/features/sessions/RightSidePanel.vue'
      export { provideWorkbench } from './src/features/sessions/workbench'
      export { useMediaQuery } from './src/shared/ui/useMediaQuery'
      export { createRenderer, getCurrentInstance, h, nextTick, ref } from 'vue'`,
    resolveDir: fileURLToPath(new URL('../', import.meta.url)),
  },
  platform: 'node',
  format: 'esm',
  bundle: true,
  write: false,
  plugins: [{
    name: 'test-workbench-panels',
    setup(plugin) {
      plugin.onResolve({ filter: /\.module\.less$/ }, ({ path }) => ({ path, namespace: 'less-module-stub' }))
      plugin.onLoad({ filter: /.*/, namespace: 'less-module-stub' }, () => ({
        contents: 'export default { session: "(max-width: 52rem)", composer: "(max-width: 767px)" }',
      }))
      plugin.onResolve({ filter: /\.less$/ }, ({ path }) => ({ path, namespace: 'less-stub' }))
      plugin.onLoad({ filter: /.*/, namespace: 'less-stub' }, () => ({ contents: '' }))
      plugin.onResolve({ filter: /\.vue$/ }, ({ path }) => {
        for (const [suffix, target] of realVueFiles) {
          if (path.endsWith('/' + suffix) || path === './' + suffix) {
            return { path: target, namespace: 'real-sfc' }
          }
        }
        return { path, namespace: 'vue-stub' }
      })
      plugin.onLoad({ filter: /.*/, namespace: 'vue-stub' }, () => ({
        contents: 'export default { render() { return this.$slots.default ? this.$slots.default() : null }, methods: { resetCommit() {} } }',
      }))
      plugin.onLoad({ filter: /.*/, namespace: 'real-sfc' }, ({ path }) => {
        const source = readFileSync(path, 'utf8')
        const { descriptor } = parse(source, { filename: path })
        const compiled = compileScript(descriptor, {
          id: path.endsWith('RightSidePanel.vue') ? 'right-side-panel' : 'workspace-repository',
          inlineTemplate: true,
        })
        return {
          contents: compiled.content,
          loader: 'ts',
          resolveDir: sessionsDir,
        }
      })
    },
  }],
  footer: { js: '//# sourceURL=workbench.test.bundle.js' },
})
const bundle = 'data:text/javascript;base64,' + Buffer.from(outputFiles[0].contents).toString('base64')
const { RightSidePanel, provideWorkbench, useMediaQuery, createRenderer, getCurrentInstance, h, nextTick, ref } = await import(bundle)

function mockBrowser(t, compactMatches) {
  const document = new globalThis.EventTarget()
  document.hidden = false
  const window = new globalThis.EventTarget()
  const listeners = new Set()
  const media = {
    media: '(max-width: 52rem)',
    matches: compactMatches,
    addEventListener: (_, listener) => listeners.add(listener),
    removeEventListener: (_, listener) => listeners.delete(listener),
  }
  window.matchMedia = () => media
  Object.defineProperty(globalThis, 'document', { configurable: true, value: document })
  Object.defineProperty(globalThis, 'window', { configurable: true, value: window })
  Object.defineProperty(globalThis, 'location', { configurable: true, value: { href: 'https://shinona.example.test/' } })

  const fetch = t.mock.method(globalThis, 'fetch', async () => new globalThis.Response(JSON.stringify({
    branch: 'main', additions: 0, deletions: 0, entries: [], truncated: false,
    selection: { root: '.', projectId: '' },
  }), { headers: { 'Content-Type': 'application/json' } }))

  const cleanup = () => {
    Reflect.deleteProperty(globalThis, 'document')
    Reflect.deleteProperty(globalThis, 'window')
    Reflect.deleteProperty(globalThis, 'location')
  }
  return { fetch, cleanup }
}

function createMemoryRenderer() {
  class Element {
    children = []
    style = {}
    appendChild(child) {
      this.children.push(child)
    }
  }
  return {
    root: new Element(),
    renderer: createRenderer({
      createElement: () => new Element(),
      createText: () => new Element(),
      createComment: () => new Element(),
      setText() {},
      setElementText() {},
      patchProp() {},
      insert(el, parent) {
        if (parent && el) parent.appendChild(el)
      },
      remove() {},
      parentNode: () => null,
      nextSibling: () => null,
    }),
  }
}

function mountWorkbenchPanel(t, compactMatches) {
  const { fetch, cleanup } = mockBrowser(t, compactMatches)
  const { root, renderer } = createMemoryRenderer()
  const sessionId = ref('cdc0ab92-005b-4613-aa58-411ff7b0099a')
  const active = ref(true)
  const runningTurnId = ref('turn-1')
  let initialMediaMatch
  let workbench

  const app = renderer.createApp({
    setup() {
      initialMediaMatch = useMediaQuery('(max-width: 52rem)').value
      provideWorkbench(() => true, () => sessionId.value)
      const instance = getCurrentInstance()
      const [key] = Object.getOwnPropertySymbols(instance.provides)
      workbench = instance.provides[key]
      return () => h(RightSidePanel, {
        sessionId: sessionId.value,
        projectId: null,
        active: active.value,
        runningTurnId: runningTurnId.value,
      })
    },
  })
  app.mount(root)
  t.after(() => {
    app.unmount()
    cleanup()
  })
  return { active, fetch, initialMediaMatch, runningTurnId, sessionId, workbench }
}

for (const compactMatches of [false, true]) {
  test(`workspace changes are not requested until the sidebar opens (compact=${compactMatches})`, async (t) => {
    const { active, fetch, initialMediaMatch, runningTurnId, workbench } = mountWorkbenchPanel(t, compactMatches)
    assert.equal(initialMediaMatch, compactMatches)
    await nextTick()
    await setImmediate()
    assert.equal(workbench.workspaceOpen.value, false)
    assert.equal(fetch.mock.callCount(), 0)

    // Turn state updates while the sidebar remains closed must stay silent.
    runningTurnId.value = 'turn-2'
    active.value = false
    await nextTick()
    await setImmediate()
    assert.equal(fetch.mock.callCount(), 0)

    // Opening the sidebar mounts the repository panel and loads workspace changes once.
    workbench.toggleWorkspace()
    await nextTick()
    await setImmediate()
    assert.equal(workbench.workspaceOpen.value, true)
    assert.equal(fetch.mock.callCount(), 1)
    assert.match(fetch.mock.calls[0].arguments[0], /\/api\/v1\/sessions\/cdc0ab92-005b-4613-aa58-411ff7b0099a\/workspace\/changes$/)

    // Closing the sidebar pauses further change requests when turn state changes.
    workbench.toggleWorkspace()
    await nextTick()
    active.value = true
    runningTurnId.value = 'turn-3'
    await nextTick()
    await setImmediate()
    assert.equal(workbench.workspaceOpen.value, false)
    assert.equal(fetch.mock.callCount(), 1)
  })
}
