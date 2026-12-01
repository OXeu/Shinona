import assert from 'node:assert/strict'
import { Buffer } from 'node:buffer'
import { test } from 'node:test'
import { setImmediate } from 'node:timers/promises'
import { fileURLToPath, URL } from 'node:url'
import { build } from 'esbuild'

const { outputFiles } = await build({
  stdin: {
    contents: `export { HttpError } from './src/shared/http'
      export { apiPeekJSON } from './src/shared/sandboxPeek'
      export { workspaceApi } from './src/features/workspace/workspaceApi'
      export { projectSandboxApi } from './src/features/settings/projectSandboxApi'
      export { sessionApi } from './src/features/sessions/sessionApi'
      export { settingsApi } from './src/features/settings/settingsApi'`,
    resolveDir: fileURLToPath(new URL('../', import.meta.url)),
  },
  platform: 'node',
  format: 'esm',
  bundle: true,
  write: false,
})
const bundle = 'data:text/javascript;base64,' + Buffer.from(outputFiles[0].contents).toString('base64')
const { HttpError, apiPeekJSON, workspaceApi, projectSandboxApi, sessionApi, settingsApi } = await import(bundle)

const path = '/sessions/session/workspace/commits'
const body = { message: 'Save changes', paths: ['index.ts'] }
const initialRequest = ['/api/v1' + path, 'POST', JSON.stringify(body)]
const peekRequest = (id) => ['/api/v1/sandbox/peek/' + encodeURIComponent(id), 'GET', undefined]
const pending = (peekId) => globalThis.Response.json({ peekId, status: 'pending' }, { status: 202 })
const noContent = () => new globalThis.Response(null, { status: 204 })
const failure = (status, code, message = code) => globalThis.Response.json({ message }, {
  status,
  headers: { 'X-Shinona-Error-Code': code },
})

function mockRequests(t, ...responses) {
  const requests = []
  t.mock.method(globalThis, 'fetch', async (path, { method, body }) => {
    requests.push([path, method, body])
    const response = responses.shift()
    assert.ok(response, `Unexpected request ${method} ${path}`)
    return response
  })
  return requests
}

test('sandbox peeks keep polling at the capped delay with bodyless GETs', async (t) => {
  const id = 'instance/1+id'
  const delays = []
  const requests = mockRequests(t, ...Array.from({ length: 7 }, () => pending(id)), globalThis.Response.json({ id: 'commit' }))

  const result = await apiPeekJSON(path, 'POST', undefined, body, { sleep: async (delay) => delays.push(delay) })

  assert.deepEqual(result, { id: 'commit' })
  assert.deepEqual(delays, [100, 200, 400, 800, 1500, 3000, 3000])
  assert.deepEqual(requests, [initialRequest, ...Array.from({ length: 7 }, () => peekRequest(id))])
})

test('a completed sandbox peek can return no content', async (t) => {
  const requests = mockRequests(t, pending('first'), noContent())
  assert.equal(await apiPeekJSON(path, 'POST', undefined, body, { sleep: async () => {} }), undefined)
  assert.deepEqual(requests, [initialRequest, peekRequest('first')])
})

test('a missing sandbox peek resends the original request and starts a fresh backoff', async (t) => {
  const delays = []
  const requests = mockRequests(t,
    pending('first'), pending('first'), failure(404, 'PEEK_NOT_FOUND'),
    pending('second'), pending('second'), globalThis.Response.json({ id: 'commit' }, { status: 201 }),
  )

  const result = await apiPeekJSON(path, 'POST', undefined, body, {
    delays: [10, 20, 40], sleep: async (delay) => delays.push(delay),
  })

  assert.deepEqual(result, { id: 'commit' })
  assert.deepEqual(delays, [10, 20, 40, 10, 20])
  assert.deepEqual(requests, [initialRequest, peekRequest('first'), peekRequest('first'),
    initialRequest, peekRequest('second'), peekRequest('second')])
})

for (const maxRestarts of [undefined, 1]) {
  const restarts = maxRestarts ?? 3
  test(`missing sandbox peeks stop after ${restarts} restarts`, async (t) => {
    const ids = Array.from({ length: restarts + 1 }, (_, index) => String(index))
    const requests = mockRequests(t, ...ids.flatMap((id) => [pending(id), failure(404, 'PEEK_NOT_FOUND', `Missing ${id}`)]))

    await assert.rejects(apiPeekJSON(path, 'POST', undefined, body, { maxRestarts, sleep: async () => {} }), (error) => {
      assert.ok(error instanceof HttpError)
      assert.equal(error.status, 404)
      assert.equal(error.code, 'PEEK_NOT_FOUND')
      assert.equal(error.message, `Missing ${restarts}`)
      return true
    })
    assert.deepEqual(requests, ids.flatMap((id) => [initialRequest, peekRequest(id)]))
  })
}

for (const [status, code] of [[409, 'WORKSPACE_BUSY'], [502, 'PROJECT_SANDBOX_CLEANUP_FAILED'], [404, 'SESSION_NOT_FOUND']]) {
  test(`sandbox peek forwards ${code} as an HTTP error`, async (t) => {
    const message = 'Sandbox operation failed.'
    const requests = mockRequests(t, pending('first'), failure(status, code, message))

    await assert.rejects(apiPeekJSON(path, 'POST', undefined, body, { sleep: async () => {} }), (error) => {
      assert.ok(error instanceof HttpError)
      assert.deepEqual({ status: error.status, code: error.code, message: error.message }, { status, code, message })
      return true
    })
    assert.deepEqual(requests, [initialRequest, peekRequest('first')])
  })
}

test('a missing peek error on the initial request is forwarded immediately', async (t) => {
  const requests = mockRequests(t, failure(404, 'PEEK_NOT_FOUND'))
  await assert.rejects(apiPeekJSON(path, 'POST', undefined, body), { status: 404, code: 'PEEK_NOT_FOUND' })
  assert.deepEqual(requests, [initialRequest])
})

for (const [response, expected] of [
  [globalThis.Response.json({ id: 'ok' }), { id: 'ok' }],
  [globalThis.Response.json({ id: 'created' }, { status: 201 }), { id: 'created' }],
  [noContent(), undefined],
]) {
  test(`an initial sandbox response with status ${response.status} resolves immediately`, async (t) => {
    const requests = mockRequests(t, response)
    const sleep = t.mock.fn()
    assert.deepEqual(await apiPeekJSON(path, 'POST', undefined, body, { sleep }), expected)
    assert.equal(sleep.mock.callCount(), 0)
    assert.deepEqual(requests, [initialRequest])
  })
}

test('sandbox peek rejects malformed pending responses on both requests', async (t) => {
  const requests = mockRequests(t, pending(' '), pending('first'), pending(123), new globalThis.Response('invalid', { status: 202 }))
  const options = { sleep: async () => {} }
  for (let attempt = 0; attempt < 3; attempt++) {
    await assert.rejects(apiPeekJSON(path, 'POST', undefined, body, options), (error) => {
      assert.ok(error instanceof HttpError)
      assert.equal(error.status, 202)
      assert.equal(error.message, 'Invalid sandbox peek response.')
      return true
    })
  }
  assert.deepEqual(requests, [initialRequest, initialRequest, peekRequest('first'), initialRequest])
})

test('aborting in sandbox peek backoff clears the timer without sending a poll', { timeout: 1_000 }, async (t) => {
  t.mock.timers.enable({ apis: ['setTimeout'] })
  const clearTimeout = t.mock.method(globalThis, 'clearTimeout')
  const controller = new globalThis.AbortController()
  const requests = mockRequests(t, pending('first'))
  const result = apiPeekJSON(path, 'POST', controller.signal, body)
  await setImmediate()

  controller.abort()
  await assert.rejects(result, (error) => error === controller.signal.reason && error.name === 'AbortError')
  assert.equal(clearTimeout.mock.callCount(), 1)
  t.mock.timers.tick(100)
  assert.deepEqual(requests, [initialRequest])
})

test('aborting in restart backoff preserves the abort reason and sends no new request', { timeout: 1_000 }, async (t) => {
  t.mock.timers.enable({ apis: ['setTimeout'] })
  const controller = new globalThis.AbortController()
  const requests = mockRequests(t, pending('first'), failure(404, 'PEEK_NOT_FOUND'))
  const result = apiPeekJSON(path, 'POST', controller.signal, body)
  await setImmediate()
  t.mock.timers.tick(100)
  await setImmediate()

  const reason = new Error('View closed.')
  controller.abort(reason)
  await assert.rejects(result, (error) => error === reason)
  t.mock.timers.tick(200)
  assert.deepEqual(requests, [initialRequest, peekRequest('first')])
})

const project = { kind: 'project', id: 'project' }
const config = { provider: 'ssh', template: '', timeoutSeconds: 30, onTimeout: 'kill' }
const selection = { config, effective: config, sandboxId: 'sandbox', state: 'RUNNING' }
const sandbox = '/projects/project/sandbox'
const workspace = '/sessions/session/workspace'
const query = '?provider=ssh&sandboxId=sandbox'
const sandboxOperations = [
  ['PUT', workspace + '/root', (signal) => workspaceApi.setRoot('session', 'src', signal)],
  ['GET', workspace + '/changes', (signal) => workspaceApi.changes('session', signal)],
  ['GET', workspace + '/history', (signal) => workspaceApi.history('session', signal)],
  ['GET', workspace + '/files?path=src', (signal) => workspaceApi.directory('session', 'src', signal)],
  ['GET', workspace + '/preview?path=file&diff=true&revision=abc',
    (signal) => workspaceApi.preview('session', 'file', true, 'abc', signal)],
  ['POST', path, (signal) => workspaceApi.commit('session', body.message, body.paths, { projectId: 'project', root: 'src' }, signal)],
  ['GET', sandbox, (signal) => projectSandboxApi.load(project, signal)],
  ['PUT', sandbox + '/config', (signal) => projectSandboxApi.save(project, config, selection, signal)],
  ['POST', sandbox, (signal) => projectSandboxApi.create(project, signal)],
  ['DELETE', sandbox + query, (signal) => projectSandboxApi.destroy(project, selection, signal)],
  ['POST', sandbox + '/recreate' + query, (signal) => projectSandboxApi.recreate(project, selection, signal)],
  ['DELETE', '/projects/project', (signal) => sessionApi.removeProject('project', signal)],
  ['POST', '/settings/ssh/connection-test', (signal) => settingsApi.testSSHServer({ id: 'server' }, signal)],
]

for (const [method, path, start] of sandboxOperations) {
  test(`${method} ${path} uses sandbox peek`, async (t) => {
    t.mock.timers.enable({ apis: ['setTimeout'] })
    const requests = mockRequests(t, pending('operation'), noContent())
    const result = start(new globalThis.AbortController().signal)
    await setImmediate()
    t.mock.timers.tick(100)

    assert.equal(await result, undefined)
    const [initial, poll] = requests
    assert.equal(requests.length, 2)
    assert.deepEqual(initial.slice(0, 2), ['/api/v1' + path, method])
    assert.deepEqual(poll, peekRequest('operation'))
  })
}
