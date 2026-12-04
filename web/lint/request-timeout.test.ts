import assert from 'node:assert/strict'
import { Buffer } from 'node:buffer'
import { getEventListeners } from 'node:events'
import { test } from 'node:test'
import { fileURLToPath, URL } from 'node:url'
import { build } from 'esbuild'

const { outputFiles } = await build({
  stdin: {
    contents: `export { withRequestTimeout } from './src/shared/http'
      export { listSessions } from './src/features/sessions/sessionListApi'`,
    resolveDir: fileURLToPath(new URL('../', import.meta.url)),
  },
  platform: 'node',
  format: 'esm',
  bundle: true,
  write: false,
})
const bundle = 'data:text/javascript;base64,' + Buffer.from(outputFiles[0].contents).toString('base64')
const { withRequestTimeout, listSessions } = await import(bundle)

const listDelay = 15_000
const allProjects = { kind: 'all' }
const snapshot = { projects: [], sessions: [] }

function trackTimeouts(t, missing) {
  for (const name of missing) {
    const descriptor = Object.getOwnPropertyDescriptor(globalThis.AbortSignal, name)
    Object.defineProperty(globalThis.AbortSignal, name, { ...descriptor, value: undefined })
    t.after(() => Object.defineProperty(globalThis.AbortSignal, name, descriptor))
  }
  t.mock.timers.enable({ apis: ['setTimeout'] })
  const setTimeout = t.mock.method(globalThis, 'setTimeout')
  const clearTimeout = t.mock.method(globalThis, 'clearTimeout')
  return {
    assertCleared(delay) {
      assert.equal(setTimeout.mock.callCount(), 1)
      const [scheduled] = setTimeout.mock.calls
      assert.equal(scheduled.arguments[1], delay)
      assert.ok(clearTimeout.mock.calls.some(({ arguments: [timer] }) => timer === scheduled.result))
    },
  }
}

for (const missing of [[], ['any'], ['timeout'], ['any', 'timeout']]) {
  const mode = missing.length ? `without AbortSignal.${missing.join(' or AbortSignal.')}` : 'with native AbortSignal methods'

  test(`withRequestTimeout forwards caller abort and cleans up before the operation settles ${mode}`, async (t) => {
    const timers = trackTimeouts(t, missing)
    const parent = new globalThis.AbortController()
    const reason = new Error('Caller canceled')
    const operation = Promise.withResolvers()
    const start = t.mock.fn(() => operation.promise)
    const pending = withRequestTimeout(25, parent.signal, start)
    const [signal] = start.mock.calls[0].arguments
    assert.equal(signal.aborted, false)

    parent.abort(reason)
    assert.equal(signal.reason, reason)
    timers.assertCleared(25)
    assert.equal(getEventListeners(parent.signal, 'abort').length, 0)
    assert.equal(getEventListeners(signal, 'abort').length, 0)
    t.mock.timers.tick(25)
    assert.equal(signal.reason, reason)
    operation.reject(reason)
    await assert.rejects(pending, (error) => error === reason)

    await assert.rejects(withRequestTimeout(25, parent.signal, start), (error) => error === reason)
    assert.equal(start.mock.callCount(), 1)
    timers.assertCleared(25)
  })

  test(`withRequestTimeout preserves the deadline reason when a body read rejects with AbortError ${mode}`, async (t) => {
    const timers = trackTimeouts(t, missing)
    const parent = new globalThis.AbortController()
    const operation = Promise.withResolvers()
    const readBody = t.mock.fn(() => operation.promise)
    const pending = withRequestTimeout(25, parent.signal, readBody)
    const [signal] = readBody.mock.calls[0].arguments

    t.mock.timers.tick(25)
    assert.equal(signal.reason?.name, 'TimeoutError')
    assert.equal(parent.signal.aborted, false)
    timers.assertCleared(25)
    assert.equal(getEventListeners(parent.signal, 'abort').length, 0)
    assert.equal(getEventListeners(signal, 'abort').length, 0)

    operation.reject(new globalThis.DOMException('The operation was aborted.', 'AbortError'))
    await assert.rejects(pending, (error) => error === signal.reason)
  })

  test(`listSessions clears resources after a successful request ${mode}`, async (t) => {
    const timers = trackTimeouts(t, missing)
    const parent = new globalThis.AbortController()
    const fetch = t.mock.method(globalThis, 'fetch', async () =>
      globalThis.Response.json(snapshot, { headers: { ETag: 'current' } }))

    assert.deepEqual(await listSessions(allProjects, 'owner', undefined, parent.signal), { ...snapshot, etag: 'current' })
    const [, { signal }] = fetch.mock.calls[0].arguments
    timers.assertCleared(listDelay)
    assert.equal(getEventListeners(parent.signal, 'abort').length, 0)
    assert.equal(getEventListeners(signal, 'abort').length, 0)
    t.mock.timers.tick(listDelay)
    assert.equal(signal.aborted, false)
  })

  test(`listSessions honors caller aborts while reading the response body ${mode}`, async (t) => {
    const timers = trackTimeouts(t, missing)
    const parent = new globalThis.AbortController()
    const reason = new Error('Caller canceled')
    const reading = Promise.withResolvers()
    t.mock.method(globalThis, 'fetch', async (_, { signal }) => ({
      ok: true, status: 200, headers: new globalThis.Headers(),
      json: () => new Promise((_, reject) => {
        signal.addEventListener('abort', () => reject(signal.reason), { once: true })
        reading.resolve()
      }),
    }))

    const pending = listSessions(allProjects, 'owner', undefined, parent.signal)
    const rejected = assert.rejects(pending, (error) => error === reason)
    await Promise.race([reading.promise, rejected])
    parent.abort(reason)
    await rejected
    timers.assertCleared(listDelay)
    assert.equal(getEventListeners(parent.signal, 'abort').length, 0)
  })

  test(`listSessions times out a pending request and clears resources ${mode}`, async (t) => {
    const timers = trackTimeouts(t, missing)
    const parent = new globalThis.AbortController()
    const fetch = t.mock.method(globalThis, 'fetch', (_, { signal }) => new Promise((_, reject) => {
      signal.addEventListener('abort', () => reject(signal.reason), { once: true })
    }))

    const pending = listSessions(allProjects, 'owner', undefined, parent.signal)
    void pending.catch(() => {})
    assert.equal(fetch.mock.callCount(), 1)
    t.mock.timers.tick(listDelay)
    const [, { signal }] = fetch.mock.calls[0].arguments
    assert.equal(signal.reason?.name, 'TimeoutError')
    await assert.rejects(pending, { name: 'TimeoutError' })
    timers.assertCleared(listDelay)
    assert.equal(parent.signal.aborted, false)
    assert.equal(getEventListeners(parent.signal, 'abort').length, 0)
  })
}

test('withRequestTimeout clears the deadline on failure without a caller signal', async (t) => {
  const timers = trackTimeouts(t, ['any', 'timeout'])
  const failure = new Error('Request failed')
  const start = t.mock.fn(async () => { throw failure })
  await assert.rejects(withRequestTimeout(25, undefined, start), (error) => error === failure)

  const [signal] = start.mock.calls[0].arguments
  timers.assertCleared(25)
  assert.equal(getEventListeners(signal, 'abort').length, 0)
  t.mock.timers.tick(25)
  assert.equal(signal.aborted, false)
})
