import assert from 'node:assert/strict'
import { Buffer } from 'node:buffer'
import { setImmediate } from 'node:timers/promises'
import { test } from 'node:test'
import { fileURLToPath, URL } from 'node:url'
import { create, fromBinary, toBinary } from '@bufbuild/protobuf'
import { build } from 'esbuild'

const { outputFiles } = await build({
  stdin: {
    contents: `export { SessionUpdates } from './src/features/sessions/sessionUpdates'
      export { sessionApi } from './src/features/sessions/sessionApi'
      export { useSessionTranscript } from './src/features/sessions/useSessionTranscript'
      export { useSessionStore } from './src/features/sessions/sessionStore'
      export { createPinia, setActivePinia } from 'pinia'
      export { effectScope, nextTick } from 'vue'
      export {
        TranscriptPageSchema,
        TranscriptStopCode,
        TranscriptSyncRequestSchema,
        TranscriptSyncResponseSchema,
      } from './src/features/sessions/wire/session_transfer_pb'`,
    resolveDir: fileURLToPath(new URL('../', import.meta.url)),
  },
  platform: 'node',
  format: 'esm',
  bundle: true,
  write: false,
  plugins: [{
    name: 'test-shared-worker',
    setup(plugin) {
      plugin.onResolve({ filter: /\?sharedworker$/ }, ({ path }) => ({ path, namespace: 'shared-worker' }))
      plugin.onLoad({ filter: /.*/, namespace: 'shared-worker' }, () => ({
        contents: 'export default class { constructor() { throw new Error("Unexpected session list worker") } }',
      }))
    },
  }],
  footer: { js: '//# sourceURL=session-updates.test.bundle.js' },
})
const bundle = 'data:text/javascript;base64,' + Buffer.from(outputFiles[0].contents).toString('base64')
const {
  SessionUpdates, sessionApi, useSessionTranscript, useSessionStore, createPinia, setActivePinia, effectScope, nextTick,
  TranscriptPageSchema, TranscriptStopCode, TranscriptSyncRequestSchema, TranscriptSyncResponseSchema,
} = await import(bundle)

function browser(t) {
  const document = {
    hidden: false,
    get visibilityState() {
      return this.hidden ? 'hidden' : 'visible'
    },
  }
  Object.defineProperty(globalThis, 'document', { configurable: true, value: document })
  Object.defineProperty(globalThis, 'location', { configurable: true, value: { href: 'https://shinona.example.test/' } })
  t.after(() => {
    Reflect.deleteProperty(globalThis, 'document')
    Reflect.deleteProperty(globalThis, 'location')
  })
  return { document }
}

function transcriptResponse(title = '', fields = {}) {
  const active = fields.session?.active ?? true
  const stopCode = fields.stopCode ?? (active ? TranscriptStopCode.TRANSCRIPT_STOP_NONE : TranscriptStopCode.TRANSCRIPT_STOP_IDLE)
  const transcript = toBinary(TranscriptPageSchema, create(TranscriptPageSchema, {
    complete: true,
    session: { id: 'session', title, active },
    sandboxSettings: {},
    stopCode,
    ...fields,
  }))
  return new globalThis.Response(transcript, {
    headers: { 'Content-Type': 'application/protobuf' },
  })
}

function syncResponse(fields = {}) {
  const active = fields.session?.active ?? true
  const stopCode = fields.stopCode ?? (active ? TranscriptStopCode.TRANSCRIPT_STOP_NONE : TranscriptStopCode.TRANSCRIPT_STOP_IDLE)
  const body = toBinary(TranscriptSyncResponseSchema, create(TranscriptSyncResponseSchema, {
    complete: true,
    session: { id: 'session', active },
    sandboxSettings: {},
    stopCode,
    ...fields,
  }))
  return new globalThis.Response(body, {
    headers: { 'Content-Type': 'application/protobuf' },
  })
}

function sessionUpdates(t, overrides = {}) {
  const sync = t.mock.fn()
  const unauthorized = t.mock.fn()
  const updates = new SessionUpdates('session', {
    sync,
    unauthorized,
    missing: () => assert.fail('the fixture transcript must remain available'),
    failed: () => assert.fail('the fixture must not report a transient error'),
    ...overrides,
  })
  t.after(() => updates.close())
  return { sync, unauthorized, updates }
}

function sessionTranscript(t, trackInSessionList) {
  setActivePinia(createPinia())
  const scope = effectScope()
  t.after(() => { scope.stop(); setActivePinia(undefined) })
  const transcript = scope.run(() => useSessionTranscript(() => 'session', {
    missing: () => assert.fail('the fixture transcript must remain available'),
    unauthorized: () => assert.fail('the fixture must stay signed in'),
    loadError: (message) => assert.equal(message, ''),
  }, trackInSessionList))
  return { transcript, store: useSessionStore() }
}

test('idle transcript stops polling immediately and stays idle on wake', async (t) => {
  t.mock.timers.enable({ apis: ['setTimeout', 'Date'] })
  browser(t)
  const fetch = t.mock.method(globalThis, 'fetch', async () => transcriptResponse('Settled', {
    session: { id: 'session', title: 'Settled', active: false },
    stopCode: TranscriptStopCode.TRANSCRIPT_STOP_IDLE,
  }))
  const { sync, updates } = sessionUpdates(t)
  await updates.refresh()
  assert.equal(sync.mock.callCount(), 1)
  assert.equal(fetch.mock.callCount(), 1)

  t.mock.timers.tick(30_000)
  await setImmediate()
  updates.wake()
  await setImmediate()
  assert.equal(fetch.mock.callCount(), 1)
})

test('active transcript polls incrementally with runningRevision and stops when idle', async (t) => {
  t.mock.timers.enable({ apis: ['setTimeout', 'Date'] })
  browser(t)
  const earlier = { id: 'earlier', sequence: 1, status: 'RUNNING', updatedAt: '2026-11-30T00:00:00Z', parts: [{ kind: 'text', text: 'Watching' }] }
  const later = { id: 'later', sequence: 10, status: 'STOPPED', updatedAt: '2026-11-30T00:00:01Z' }
  const requests = []
  let step = 0
  const fetch = t.mock.method(globalThis, 'fetch', async (_, init) => {
    step++
    if (step === 1) {
      return transcriptResponse('', {
        turns: [later], earlierTurn: earlier, nextBeforeSequence: later.sequence,
        runningRevision: 'rev-1',
      })
    }
    const decoded = fromBinary(TranscriptSyncRequestSchema, init.body)
    requests.push(decoded)
    if (step === 2) {
      return syncResponse({
        turnIds: [later.id], earlierTurnId: earlier.id, nextBeforeSequence: later.sequence,
        runningRevision: 'rev-1',
      })
    }
    if (step === 3) {
      const updated = { ...earlier, parts: [{ kind: 'text', text: 'Watching closely' }] }
      return syncResponse({
        turnIds: [later.id], earlierTurnId: earlier.id, nextBeforeSequence: later.sequence,
        changedTurns: [updated], runningRevision: 'rev-2',
      })
    }
    const finished = { ...earlier, status: 'SUCCEEDED', output: 'Done.', updatedAt: '2026-11-30T00:00:02Z' }
    return syncResponse({
      session: { id: 'session', active: false },
      turnIds: [later.id], earlierTurnId: earlier.id, nextBeforeSequence: later.sequence,
      changedTurns: [finished], runningRevision: '', stopCode: TranscriptStopCode.TRANSCRIPT_STOP_IDLE,
    })
  })

  const { sync, updates } = sessionUpdates(t)
  await updates.refresh()
  assert.equal(sync.mock.calls[0].arguments[0].earlierTurn.id, earlier.id)

  t.mock.timers.tick(2_499)
  await setImmediate()
  assert.equal(fetch.mock.callCount(), 1)

  t.mock.timers.tick(1)
  await setImmediate()
  assert.equal(fetch.mock.callCount(), 2)
  assert.equal(requests[0].includeEarlierTurn, true)
  assert.equal(requests[0].runningRevision, 'rev-1')
  assert.deepEqual(requests[0].knownTurns.map(({ id }) => id), [later.id, earlier.id])

  t.mock.timers.tick(2_500)
  await setImmediate()
  assert.equal(fetch.mock.callCount(), 3)
  assert.equal(requests[1].runningRevision, 'rev-1')
  assert.equal(sync.mock.calls.at(-1).arguments[0].earlierTurn.parts[0].text, 'Watching closely')

  t.mock.timers.tick(2_500)
  await setImmediate()
  assert.equal(fetch.mock.callCount(), 4)
  assert.equal(requests[2].runningRevision, 'rev-2')
  const [page] = sync.mock.calls.at(-1).arguments
  assert.deepEqual(page.turns.map(({ id }) => id), [later.id])
  assert.equal(page.nextBeforeSequence, later.sequence)
  assert.equal(page.earlierTurn.output, 'Done.')

  t.mock.timers.tick(30_000)
  updates.wake()
  await setImmediate()
  assert.equal(fetch.mock.callCount(), 4)
})

test('loading older history keeps a displaced running turn live and displays it once', async (t) => {
  t.mock.timers.enable({ apis: ['setTimeout', 'Date'] })
  browser(t)
  const earlier = { id: 'running', sequence: 3, status: 'RUNNING', parts: [{ kind: 'text', text: 'Working' }] }
  const later = { id: 'stopped', sequence: 4, status: 'STOPPED' }
  const previous = { id: 'previous', sequence: 2, status: 'SUCCEEDED' }
  t.mock.method(globalThis, 'fetch', async (path, init) => {
    if (path.endsWith('beforeSequence=4')) return transcriptResponse('', { turns: [previous, earlier] })
    if (init?.method === 'POST') {
      const updated = { ...earlier, parts: [{ kind: 'text', text: 'Working again' }] }
      return syncResponse({
        turnIds: [later.id], earlierTurnId: earlier.id, changedTurns: [updated], nextBeforeSequence: later.sequence,
      })
    }
    return transcriptResponse('', { turns: [later], earlierTurn: earlier, nextBeforeSequence: later.sequence })
  })
  const { transcript } = sessionTranscript(t)
  await setImmediate()
  assert.equal(transcript.runningTurn.value.id, earlier.id)
  assert.equal(transcript.hasOlder.value, true)
  await transcript.loadOlder()
  assert.equal(transcript.hasOlder.value, false)

  t.mock.timers.tick(2_500)
  await setImmediate()
  const shown = transcript.chatSession.value.turns
  assert.deepEqual(shown.map(({ id }) => id), [previous.id, earlier.id, later.id])
  assert.equal(shown[1].parts[0].text, 'Working again')
  assert.equal(transcript.hasOlder.value, false)
})

test('a displaced turn stays separate until pagination fills the gap and queued history survives sync', async (t) => {
  t.mock.timers.enable({ apis: ['setTimeout', 'Date'] })
  browser(t)
  const earlier = { id: 'running', sequence: 1, status: 'RUNNING' }
  const stopped = { id: 'stopped', sequence: 2, status: 'STOPPED' }
  const queued = { id: 'queued', sequence: 3, status: 'QUEUED' }
  const later = { id: 'later', sequence: 4, status: 'STOPPED' }
  t.mock.method(globalThis, 'fetch', async (path, init) => {
    if (path.endsWith('beforeSequence=3')) return transcriptResponse('', { turns: [earlier, stopped] })
    if (path.endsWith('beforeSequence=4')) return transcriptResponse('', { turns: [queued], nextBeforeSequence: 3 })
    if (init?.method === 'POST') {
      const updated = { ...earlier, output: 'Still running' }
      return syncResponse({
        turnIds: [later.id], earlierTurnId: earlier.id, changedTurns: [updated], nextBeforeSequence: 4,
      })
    }
    return transcriptResponse('', { turns: [later], earlierTurn: earlier, nextBeforeSequence: 4 })
  })
  const { transcript } = sessionTranscript(t)
  await setImmediate()
  assert.deepEqual(transcript.chatSession.value.turns.map(({ id }) => id), [later.id])
  assert.equal(transcript.chatSession.value.earlierTurn.id, earlier.id)
  await transcript.loadOlder()

  t.mock.timers.tick(2_500)
  await setImmediate()
  assert.equal(transcript.hasOlder.value, true)
  assert.deepEqual(transcript.chatSession.value.turns.map(({ id }) => id), [queued.id, later.id])
  assert.equal(transcript.chatSession.value.earlierTurn.output, 'Still running')
  await transcript.loadOlder()
  const { earlierTurn, turns } = transcript.chatSession.value
  assert.equal(transcript.hasOlder.value, false)
  assert.equal(earlierTurn, undefined)
  assert.deepEqual(turns.map(({ id }) => id), [earlier.id, stopped.id, queued.id, later.id])
  assert.equal(turns[0].output, 'Still running')
})

test('focusing an active unread session skips read markers until the session becomes idle', async (t) => {
  t.mock.timers.enable({ apis: ['setTimeout', 'Date'] })
  const { document } = browser(t)
  const turn = { id: 'turn', sequence: 1, status: 'RUNNING' }
  let failReadMarker = true
  const fetch = t.mock.method(globalThis, 'fetch', async (path, init) => {
    if (path.endsWith('/read-marker')) {
      const status = failReadMarker ? 503 : 204
      failReadMarker = false
      return new globalThis.Response(null, { status })
    }
    if (init?.method === 'POST') {
      return syncResponse({
        session: { id: 'session', active: false, unread: true, turnCount: 1 },
        turnIds: [turn.id], changedTurns: [{ ...turn, status: 'STOPPED' }],
        stopCode: TranscriptStopCode.TRANSCRIPT_STOP_IDLE,
      })
    }
    return transcriptResponse('', { turns: [turn], session: { id: 'session', active: true, unread: true, turnCount: 1 } })
  })
  const { transcript } = sessionTranscript(t)
  await setImmediate()
  transcript.resumeVisible()
  transcript.resumeVisible()
  assert.equal(fetch.mock.callCount(), 1)

  t.mock.timers.tick(2_500)
  await setImmediate()
  assert.equal(fetch.mock.callCount(), 3)
  assert.equal(fetch.mock.calls[2].arguments[1].method, 'PUT')
  assert.equal(transcript.session.value.unread, true)

  document.hidden = true
  transcript.resumeVisible()
  await setImmediate()
  assert.equal(fetch.mock.callCount(), 3)

  document.hidden = false
  transcript.resumeVisible()
  transcript.resumeVisible()
  await setImmediate()
  assert.equal(fetch.mock.callCount(), 4)
  assert.equal(fetch.mock.calls[3].arguments[1].method, 'PUT')
  assert.equal(transcript.session.value.unread, false)
})

test('missing stop code stops polling and invokes missing', async (t) => {
  t.mock.timers.enable({ apis: ['setTimeout', 'Date'] })
  browser(t)
  let step = 0
  const fetch = t.mock.method(globalThis, 'fetch', async () => {
    step++
    if (step === 1) return transcriptResponse()
    return syncResponse({
      session: undefined,
      stopCode: TranscriptStopCode.TRANSCRIPT_STOP_NOT_FOUND,
    })
  })
  const missing = t.mock.fn(async () => {})
  const { updates } = sessionUpdates(t, { missing })
  await updates.refresh()
  t.mock.timers.tick(2_500)
  await setImmediate()
  assert.equal(missing.mock.callCount(), 1)
  t.mock.timers.tick(30_000)
  updates.wake()
  await setImmediate()
  assert.equal(fetch.mock.callCount(), 2)
})

test('unauthorized sync stops refreshing even while hidden', async (t) => {
  t.mock.timers.enable({ apis: ['setTimeout', 'Date'] })
  const { document } = browser(t)
  let step = 0
  const fetch = t.mock.method(globalThis, 'fetch', async () => {
    step++
    if (step === 1) return transcriptResponse()
    return new globalThis.Response(null, { status: 401 })
  })
  const { unauthorized, updates } = sessionUpdates(t)
  await updates.refresh()
  t.mock.timers.tick(2_500)
  await setImmediate()
  assert.equal(unauthorized.mock.callCount(), 1)
  assert.equal(updates.signal.aborted, true)
  document.hidden = true
  updates.wake()
  document.hidden = false
  updates.wake()
  await setImmediate()
  assert.equal(fetch.mock.callCount(), 2)
})

for (const status of [400, 413]) {
  test(`non-retryable sync status ${status} pauses updates until explicit retry`, async (t) => {
    t.mock.timers.enable({ apis: ['setTimeout', 'Date'] })
    browser(t)
    let step = 0
    const fetch = t.mock.method(globalThis, 'fetch', async () => {
      step++
      if (step === 1) return transcriptResponse()
      if (step === 2) return new globalThis.Response(null, { status })
      return syncResponse({ stopCode: TranscriptStopCode.TRANSCRIPT_STOP_IDLE, session: { id: 'session', active: false } })
    })
    const failed = t.mock.fn()
    const { updates } = sessionUpdates(t, { failed })
    await updates.refresh()
    t.mock.timers.tick(2_500)
    await setImmediate()
    assert.deepEqual(failed.mock.calls[0].arguments, [false])
    t.mock.timers.tick(30_000)
    updates.wake()
    await setImmediate()
    assert.equal(fetch.mock.callCount(), 2)
    updates.retryNow()
    await setImmediate()
    assert.equal(fetch.mock.callCount(), 3)
  })
}

test('transient sync failures retry with backoff and resume on wake or retryNow', async (t) => {
  t.mock.timers.enable({ apis: ['setTimeout', 'Date'] })
  browser(t)
  let fail = true
  const fetch = t.mock.method(globalThis, 'fetch', async () => fail
    ? new globalThis.Response(null, { status: 503 })
    : transcriptResponse('Recovered', { session: { id: 'session', title: 'Recovered', active: false } }))
  const failed = t.mock.fn()
  const { sync, updates } = sessionUpdates(t, { failed })
  await updates.refresh()
  assert.deepEqual(failed.mock.calls.at(-1).arguments, [true])

  for (const delay of [1_000, 2_000, 4_000, 8_000, 16_000, 30_000]) {
    t.mock.timers.tick(delay)
    await setImmediate()
  }
  assert.equal(fetch.mock.callCount(), 7)
  assert.deepEqual(failed.mock.calls.at(-1).arguments, [false])

  fail = false
  updates.retryNow()
  await setImmediate()
  assert.equal(fetch.mock.callCount(), 8)
  assert.equal(sync.mock.calls[0].arguments[0].title, 'Recovered')
})

test('a response started before hiding the tab cannot replace the resumed transcript', async (t) => {
  const { document } = browser(t)
  const previousResponse = Promise.withResolvers()
  t.after(() => previousResponse.resolve(transcriptResponse()))
  let pending = true
  const fetch = t.mock.method(globalThis, 'fetch', async () => {
    if (!pending) return transcriptResponse('Current transcript')
    pending = false
    return previousResponse.promise
  })
  const { sync, updates } = sessionUpdates(t)
  const previous = updates.refresh()
  const previousSignal = fetch.mock.calls[0].arguments[1].signal

  document.hidden = true
  updates.wake()
  assert.equal(previousSignal.aborted, true)
  assert.equal(updates.signal.aborted, false)

  document.hidden = false
  updates.wake()
  await setImmediate()
  assert.equal(fetch.mock.callCount(), 2)
  previousResponse.resolve(transcriptResponse('Stale transcript'))
  await previous
  assert.equal(sync.mock.callCount(), 1)
  assert.equal(sync.mock.calls[0].arguments[0].title, 'Current transcript')
})

test('external summary update in store wakes an idle open transcript', async (t) => {
  t.mock.timers.enable({ apis: ['setTimeout', 'Date'] })
  browser(t)
  let step = 0
  const fetch = t.mock.method(globalThis, 'fetch', async () => {
    step++
    if (step === 1) {
      return transcriptResponse('Idle', {
        session: { id: 'session', title: 'Idle', active: false, updatedAt: 't1' },
      })
    }
    return syncResponse({
      session: { id: 'session', title: 'Idle', active: true, updatedAt: 't2' },
      stopCode: TranscriptStopCode.TRANSCRIPT_STOP_NONE,
    })
  })
  const { transcript, store } = sessionTranscript(t)
  await setImmediate()
  assert.deepEqual(store.recent.map(({ id }) => id), ['session'])
  assert.equal(fetch.mock.callCount(), 1)
  t.mock.timers.tick(10_000)
  assert.equal(fetch.mock.callCount(), 1)

  store.upsert({
    id: 'session', projectId: null, title: 'Idle', defaultTitle: false,
    turnCount: 1, updatedAt: 't2', pinned: false, active: true, unread: false,
  })
  await nextTick()
  await setImmediate()
  assert.equal(fetch.mock.callCount(), 2)
  assert.equal(transcript.session.value.active, true)
})

test('Pin Agent transcripts stay out of recent sessions after load, queue, and revert', async (t) => {
  browser(t)
  t.mock.method(globalThis, 'fetch', async () => transcriptResponse('Pin Agent', {
    session: { id: 'session', title: 'Pin Agent', active: false },
  }))
  const { transcript, store } = sessionTranscript(t, () => false)
  await setImmediate()
  assert.equal(transcript.session.value.title, 'Pin Agent')
  assert.deepEqual(store.recent, [])

  const updates = transcript.updates()
  const previous = transcript.session.value
  const summary = { ...previous, turnCount: 0, active: false }
  transcript.rememberQueued(updates, { id: 'queued', sequence: 1, status: 'QUEUED' })
  assert.equal(transcript.session.value.active, true)
  assert.equal(transcript.session.value.turnCount, 1)
  assert.deepEqual(store.recent, [])

  transcript.applyRevert(updates, previous, summary)
  assert.equal(transcript.session.value.active, false)
  assert.deepEqual(transcript.session.value.turns, [])
  assert.deepEqual(store.recent, [])
})

test('sessionApi.sync falls back to GET transcript when sync references an unknown turn', async (t) => {
  browser(t)
  const fetch = t.mock.method(globalThis, 'fetch', async (_, init) => {
    if (init?.method === 'POST') {
      return syncResponse({ turnIds: ['unknown-turn'], changedTurns: [] })
    }
    return transcriptResponse('Fallback', {
      turns: [{ id: 'unknown-turn', sequence: 1, status: 'SUCCEEDED' }],
      session: { id: 'session', title: 'Fallback', active: false },
    })
  })
  const page = await sessionApi.sync('session', {
    id: 'session', projectId: null, title: 'Initial', defaultTitle: false,
    turnCount: 0, updatedAt: '', pinned: false, active: true, unread: false, turns: [],
  }, '', new globalThis.AbortController().signal)
  assert.equal(fetch.mock.callCount(), 2)
  assert.equal(page.session.title, 'Fallback')
  assert.equal(page.session.turns[0].id, 'unknown-turn')
  assert.equal(page.stopCode, 'idle')
})

test('transcript sync keeps the snapshot on 204 and clears validators on invalidate and retry', async (t) => {
  t.mock.timers.enable({ apis: ['setTimeout', 'Date'] })
  browser(t)
  const header = 'X-Shinona-Sync-Tag'
  const page = transcriptResponse('Initial', { runningRevision: 'rev-1' })
  page.headers.set(header, 'page-tag')
  const replies = [
    page,
    new globalThis.Response(null, { status: 204 }),
    new globalThis.Response(null, { status: 204 }),
    syncResponse({ runningRevision: 'rev-2' }),
    syncResponse({ runningRevision: 'rev-3' }),
  ]
  replies[3].headers.set(header, 'sync-tag')
  const requests = []
  const fetch = t.mock.method(globalThis, 'fetch', async (_, init) => {
    const tag = new globalThis.Headers(init.headers).get(header)
    const revision = init.body ? fromBinary(TranscriptSyncRequestSchema, init.body).runningRevision : null
    requests.push([tag, revision])
    return replies.shift()
  })
  const { sync, updates } = sessionUpdates(t)
  await updates.refresh()

  for (let poll = 0; poll < 2; poll++) {
    t.mock.timers.tick(2_500)
    await setImmediate()
    assert.equal(fetch.mock.callCount(), poll + 2)
    assert.equal(sync.mock.callCount(), 1)
    assert.deepEqual(requests.at(-1), ['page-tag', 'rev-1'])
  }

  updates.invalidate()
  await updates.refresh()
  assert.deepEqual(requests.at(-1), [null, ''])
  assert.equal(sync.mock.callCount(), 2)

  updates.retryNow()
  await setImmediate()
  assert.deepEqual(requests.at(-1), [null, ''])
  assert.equal(sync.mock.callCount(), 3)
})

test('a sync response supplies the validator for the next poll', async (t) => {
  browser(t)
  const header = 'X-Shinona-Sync-Tag'
  const replies = [transcriptResponse(), syncResponse(), new globalThis.Response(null, { status: 204 })]
  replies[1].headers.set(header, 'sync-tag')
  const tags = []
  t.mock.method(globalThis, 'fetch', async (_, init) => {
    tags.push(new globalThis.Headers(init.headers).get(header))
    return replies.shift()
  })
  const { sync, updates } = sessionUpdates(t)
  await updates.refresh()
  await updates.refresh()
  await updates.refresh()
  assert.deepEqual(tags, [null, null, 'sync-tag'])
  assert.equal(sync.mock.callCount(), 2)
})

test('an unchanged idle transcript stays stopped', async (t) => {
  t.mock.timers.enable({ apis: ['setTimeout', 'Date'] })
  browser(t)
  const header = 'X-Shinona-Sync-Tag'
  const page = transcriptResponse('Idle', { session: { id: 'session', active: false } })
  page.headers.set(header, 'idle-tag')
  const fetch = t.mock.method(globalThis, 'fetch', async (_, init) => {
    if (init.method === 'GET') return page
    assert.equal(new globalThis.Headers(init.headers).get(header), 'idle-tag')
    return new globalThis.Response(null, { status: 204 })
  })
  const { sync, updates } = sessionUpdates(t)
  await updates.refresh()
  await updates.refresh()
  t.mock.timers.tick(30_000)
  updates.wake()
  await setImmediate()
  assert.equal(sync.mock.callCount(), 1)
  assert.equal(fetch.mock.callCount(), 2)
})
