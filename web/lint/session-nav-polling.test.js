import assert from 'node:assert/strict'
import { Buffer } from 'node:buffer'
import { readFileSync } from 'node:fs'
import { setImmediate } from 'node:timers/promises'
import { test } from 'node:test'
import { fileURLToPath, URL } from 'node:url'
import { build } from 'esbuild'
import { compileScript, parse } from 'vue/compiler-sfc'

const panelPath = fileURLToPath(new URL('../src/features/sessions/SessionNavPanel.vue', import.meta.url))
const panelDir = fileURLToPath(new URL('../src/features/sessions', import.meta.url))

const { outputFiles } = await build({
  stdin: {
    contents: `export { default as SessionNavPanel } from './src/features/sessions/SessionNavPanel.vue'
      export { useSessionStore } from './src/features/sessions/sessionStore'
      export { createPinia, setActivePinia } from 'pinia'
      export { createRenderer, h, nextTick } from 'vue'`,
    resolveDir: fileURLToPath(new URL('../', import.meta.url)),
  },
  platform: 'node',
  format: 'esm',
  bundle: true,
  write: false,
  plugins: [{
    name: 'test-session-nav-panel',
    setup(plugin) {
      plugin.onResolve({ filter: /\?sharedworker$/ }, ({ path }) => ({ path, namespace: 'shared-worker' }))
      plugin.onLoad({ filter: /.*/, namespace: 'shared-worker' }, () => ({
        contents: 'export default class { constructor() { throw new Error("Unexpected session list worker") } }',
      }))
      plugin.onResolve({ filter: /^vue-router$/ }, ({ path }) => ({ path, namespace: 'vue-router-stub' }))
      plugin.onLoad({ filter: /.*/, namespace: 'vue-router-stub' }, () => ({
        contents: 'export function useRouter() { return { replace: async () => {} } }',
      }))
      plugin.onResolve({ filter: /\.vue$/ }, ({ path }) => {
        if (path.endsWith('/SessionNavPanel.vue') || path === './SessionNavPanel.vue') {
          return { path: panelPath, namespace: 'nav-panel-sfc' }
        }
        return { path, namespace: 'vue-stub' }
      })
      plugin.onLoad({ filter: /.*/, namespace: 'vue-stub' }, () => ({
        contents: 'export default { render() { return null } }',
      }))
      plugin.onLoad({ filter: /.*/, namespace: 'nav-panel-sfc' }, () => {
        const source = readFileSync(panelPath, 'utf8')
        const { descriptor } = parse(source, { filename: panelPath })
        const compiled = compileScript(descriptor, {
          id: 'session-nav-panel',
          inlineTemplate: true,
        })
        return {
          contents: compiled.content,
          loader: 'ts',
          resolveDir: panelDir,
        }
      })
    },
  }],
  footer: { js: '//# sourceURL=session-nav-polling.test.bundle.js' },
})
const bundle = 'data:text/javascript;base64,' + Buffer.from(outputFiles[0].contents).toString('base64')
const { SessionNavPanel, useSessionStore, createPinia, setActivePinia, createRenderer, h, nextTick } = await import(bundle)

function mountNav(t, fetchImpl) {
  const document = new globalThis.EventTarget()
  document.hidden = false
  const window = new globalThis.EventTarget()
  Object.defineProperty(globalThis, 'document', { configurable: true, value: document })
  Object.defineProperty(globalThis, 'window', { configurable: true, value: window })
  Object.defineProperty(globalThis, 'location', { configurable: true, value: { href: 'https://shinona.example.test/' } })

  class Element {
    children = []
    appendChild(child) {
      this.children.push(child)
    }
  }
  const renderer = createRenderer({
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
  })

  const fetch = t.mock.method(globalThis, 'fetch', fetchImpl)
  const pinia = createPinia()
  setActivePinia(pinia)
  const store = useSessionStore()
  store.useAccount('alice')

  const app = renderer.createApp({
    render: () => h(SessionNavPanel, {
      sessions: [],
      now: Date.now(),
      modelValue: '',
      'onUpdate:modelValue': () => {},
    }),
  })
  app.use(pinia)
  app.mount(new Element())

  t.after(() => {
    app.unmount()
    setActivePinia(undefined)
    Reflect.deleteProperty(globalThis, 'document')
    Reflect.deleteProperty(globalThis, 'window')
    Reflect.deleteProperty(globalThis, 'location')
  })
  return { document, fetch, store }
}

function listResponse(sessions, etag = '"v1"') {
  return new globalThis.Response(JSON.stringify({ projects: [], sessions }), {
    headers: { 'Content-Type': 'application/json', ETag: etag },
  })
}

function sessionSummary(id, active, updatedAt = '2026-11-30T00:00:00Z') {
  return {
    id, projectId: null, title: id, defaultTitle: false,
    turnCount: 1, updatedAt, pinned: false, active, unread: false,
  }
}

test('session nav stops polling when idle, resumes when active, and revalidates on visibility', async (t) => {
  t.mock.timers.enable({ apis: ['setTimeout', 'Date'] })
  let activeOnServer = false
  let seq = 0
  const { document, fetch, store } = mountNav(t, async () => {
    seq++
    return listResponse([sessionSummary('s1', activeOnServer, `2026-11-30T00:00:0${seq}Z`)], `"v${seq}"`)
  })
  await setImmediate()
  assert.equal(fetch.mock.callCount(), 1)

  // Idle session list must not poll in the background.
  t.mock.timers.tick(30_000)
  await setImmediate()
  assert.equal(fetch.mock.callCount(), 1)

  // Local upsert marking a session active starts polling every 2.5s even while props.sessions is empty.
  activeOnServer = true
  store.upsert(sessionSummary('s1', true, '2026-11-30T00:00:09Z'))
  await nextTick()
  t.mock.timers.tick(2_499)
  await setImmediate()
  assert.equal(fetch.mock.callCount(), 1)
  t.mock.timers.tick(1)
  await setImmediate()
  assert.equal(fetch.mock.callCount(), 2)

  // Once the server reports all sessions idle, polling stops again.
  activeOnServer = false
  t.mock.timers.tick(2_500)
  await setImmediate()
  assert.equal(fetch.mock.callCount(), 3)
  t.mock.timers.tick(30_000)
  await setImmediate()
  assert.equal(fetch.mock.callCount(), 3)

  // Returning to the visible tab revalidates once and stays stopped while idle.
  document.hidden = true
  document.dispatchEvent(new globalThis.Event('visibilitychange'))
  await setImmediate()
  assert.equal(fetch.mock.callCount(), 3)
  document.hidden = false
  document.dispatchEvent(new globalThis.Event('visibilitychange'))
  await setImmediate()
  assert.equal(fetch.mock.callCount(), 4)
  t.mock.timers.tick(30_000)
  await setImmediate()
  assert.equal(fetch.mock.callCount(), 4)
})
