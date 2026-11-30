import assert from 'node:assert/strict'
import { Buffer } from 'node:buffer'
import { test } from 'node:test'
import { fileURLToPath, URL } from 'node:url'
import { build } from 'esbuild'

const { outputFiles } = await build({
  stdin: {
    contents: `export { TranscriptPacer } from './src/features/sessions/transcriptPacer'
      export { usePacedTranscript } from './src/features/sessions/usePacedTranscript'
      export { createRenderer, nextTick, ref } from 'vue'`,
    resolveDir: fileURLToPath(new URL('../', import.meta.url)),
  },
  platform: 'node',
  format: 'esm',
  bundle: true,
  write: false,
  footer: { js: '//# sourceURL=transcript-pacer.test.bundle.js' },
})
const bundle = 'data:text/javascript;base64,' + Buffer.from(outputFiles[0].contents).toString('base64')
const RUNNING_PACE_MS = 2_400
const SETTLE_CATCHUP_MS = 800
const {
  TranscriptPacer,
  usePacedTranscript, createRenderer, nextTick, ref,
} = await import(bundle)

function makeTurn(overrides = {}) {
  return {
    id: 'turn-1',
    sequence: 1,
    prompt: 'Hello',
    status: 'RUNNING',
    policy: 'SHARED',
    output: '',
    parts: [],
    createdAt: '2026-11-30T00:00:00Z',
    startedAt: '2026-11-30T00:00:00Z',
    updatedAt: '2026-11-30T00:00:01Z',
    model: 'gpt-test',
    attachments: [],
    steering: [],
    contextTokens: 0,
    contextWindow: 128_000,
    ...overrides,
  }
}

function makeSession(turns, overrides = {}) {
  return {
    id: 'session-1',
    projectId: null,
    title: 'Test',
    defaultTitle: false,
    turnCount: turns.length,
    updatedAt: '2026-11-30T00:00:01Z',
    pinned: false,
    active: turns.some((turn) => turn.status === 'RUNNING' || turn.status === 'QUEUED'),
    unread: false,
    turns,
    ...overrides,
  }
}

function stepFrames(pacer, startMs, endMs, stepMs = 40) {
  let pending = true
  for (let t = startMs + stepMs; t <= endMs; t += stepMs) {
    pending = pacer.advance(t)
  }
  return pending
}

function hasLoneSurrogate(text) {
  for (let i = 0; i < text.length; i++) {
    const code = text.charCodeAt(i)
    if (code >= 0xd800 && code <= 0xdbff) {
      const next = text.charCodeAt(i + 1)
      if (!(next >= 0xdc00 && next <= 0xdfff)) return true
      i++
    } else if (code >= 0xdc00 && code <= 0xdfff) {
      return true
    }
  }
  return false
}

test('initial session load snaps completed and already-running turns without replay', () => {
  const pacer = new TranscriptPacer()
  const initial = makeSession([
    makeTurn({ id: 'done', status: 'SUCCEEDED', output: 'Previously finished.' }),
    makeTurn({ id: 'active', sequence: 2, status: 'RUNNING', parts: [{ kind: 'text', text: 'Already streamed text' }] }),
  ])
  assert.equal(pacer.sync(initial, 1_000), false)
  const projected = pacer.project(initial)
  assert.equal(projected.session, initial)
  assert.equal(projected.revealingIds.size, 0)
})

test('running incremental updates pace smoothly across 2.4s and adapt across consecutive polls', () => {
  const pacer = new TranscriptPacer()
  const base = makeSession([])
  assert.equal(pacer.sync(base, 0), false)

  const chunk1 = 'A'.repeat(240)
  const poll1 = makeSession([makeTurn({ status: 'RUNNING', parts: [{ kind: 'text', text: chunk1 }] })])
  assert.equal(pacer.sync(poll1, 100), true)

  stepFrames(pacer, 100, 100 + RUNNING_PACE_MS / 2)
  const midText = pacer.project(poll1).session.turns[0].parts[0].text
  assert.ok(midText.length >= 100 && midText.length <= 140, `expected mid-progress ~120 chars, got ${midText.length}`)

  // Second poll appends more text across the next 2.5s window without dropping progress.
  const chunk2 = chunk1 + 'B'.repeat(240)
  const poll2 = makeSession([makeTurn({ status: 'RUNNING', parts: [{ kind: 'text', text: chunk2 }] })])
  assert.equal(pacer.sync(poll2, 2_600), true)
  const rightAfterPoll2 = pacer.project(poll2).session.turns[0].parts[0].text
  assert.ok(rightAfterPoll2.length >= midText.length && rightAfterPoll2.length < chunk2.length)

  const stillPending = stepFrames(pacer, 2_600, 2_600 + RUNNING_PACE_MS + 100)
  assert.equal(stillPending, false)
  assert.equal(pacer.project(poll2).session.turns[0].parts[0].text, chunk2)
})

test('thinking, tool output, and ui parts never block sequential visible text reveals', () => {
  const pacer = new TranscriptPacer()
  assert.equal(pacer.sync(makeSession([]), 0), false)

  const thinkingText = 'T'.repeat(2_000)
  const toolOutput = 'O'.repeat(2_000)
  const text1 = 'First answer block. '
  const text2 = 'Second answer block.'
  const poll = makeSession([makeTurn({
    status: 'RUNNING',
    parts: [
      { kind: 'thinking', text: thinkingText, estimatedTokens: 400 },
      { kind: 'tool', tool: 'bash', status: 'SUCCEEDED', output: toolOutput },
      { kind: 'text', text: text1 },
      { kind: 'ui', tool: 'arrow', text: 'Chart', output: '{"rows":[1,2,3]}' },
      { kind: 'text', text: text2 },
    ],
  })])

  assert.equal(pacer.sync(poll, 0), true)
  stepFrames(pacer, 0, 120)
  let view = pacer.project(poll).session.turns[0]
  // Unreached second text block is omitted cleanly until cursor passes text1; ui stays intact.
  assert.equal(view.parts.find((p) => p.kind === 'ui').output, '{"rows":[1,2,3]}')
  assert.equal(view.parts.filter((p) => p.kind === 'text').length, 1)

  stepFrames(pacer, 120, RUNNING_PACE_MS + 100)
  view = pacer.project(poll).session.turns[0]
  assert.equal(view.parts.filter((p) => p.kind === 'text').map((p) => p.text).join(''), text1 + text2)
  assert.equal(view.parts.find((p) => p.kind === 'thinking').text, thinkingText)
  assert.equal(view.parts.find((p) => p.kind === 'thinking').estimatedTokens, 400)
  assert.equal(view.parts.find((p) => p.kind === 'tool').output, toolOutput)
})

test('running -> succeeded carries over displayed prefix and holds revealingIds until settled', () => {
  const pacer = new TranscriptPacer()
  assert.equal(pacer.sync(makeSession([]), 0), false)

  const fullOutput = 'Hello streaming world, '.repeat(12)
  const running = makeSession([makeTurn({ status: 'RUNNING', parts: [{ kind: 'text', text: fullOutput }] })])
  pacer.sync(running, 0)
  stepFrames(pacer, 0, RUNNING_PACE_MS / 2)
  const beforeSettle = pacer.project(running).session.turns[0].parts[0].text
  assert.ok(beforeSettle.length > 50 && beforeSettle.length < fullOutput.length)

  const settled = makeSession([makeTurn({
    status: 'SUCCEEDED',
    output: fullOutput,
    parts: [{ kind: 'text', text: fullOutput }],
  })])
  assert.equal(pacer.sync(settled, 1_200), true)
  let projected = pacer.project(settled)
  assert.equal(projected.session.turns[0].output, beforeSettle)
  assert.equal(projected.revealingIds.has('turn-1'), true)

  // Unrelated sync updates before catch-up completes must not snap turn-1 prematurely.
  assert.equal(pacer.sync(settled, 1_400), true)
  assert.ok(pacer.project(settled).session.turns[0].output.length < fullOutput.length)

  const stillPending = stepFrames(pacer, 1_400, 1_200 + SETTLE_CATCHUP_MS + 100)
  assert.equal(stillPending, false)
  projected = pacer.project(settled)
  assert.equal(projected.session.turns[0].output, fullOutput)
  assert.equal(projected.revealingIds.size, 0)
})

test('failed, stopped, instant reduced-motion, and UTF-16 surrogates behave safely', () => {
  const pacer = new TranscriptPacer()
  assert.equal(pacer.sync(makeSession([]), 0), false)

  const emojis = '🚀🎉🔥✨'.repeat(30)
  const running = makeSession([makeTurn({ status: 'RUNNING', parts: [{ kind: 'text', text: emojis }] })])
  pacer.sync(running, 0)
  for (let t = 32; t <= RUNNING_PACE_MS + 64; t += 32) {
    pacer.advance(t)
    const slice = pacer.project(running).session.turns[0].parts[0].text
    assert.equal(hasLoneSurrogate(slice), false, `split UTF-16 surrogate pair at t=${t}`)
  }

  const failed = makeSession([makeTurn({ id: 'err', status: 'FAILED', parts: [{ kind: 'text', text: 'Partial before fail' }] })])
  pacer.sync(failed, 100)
  failed.turns[0].status = 'FAILED'
  assert.equal(pacer.sync(failed, 100), false)

  const stopped = makeSession([makeTurn({ id: 'stop', status: 'STOPPED', output: 'Stopped output' })])
  assert.equal(pacer.sync(stopped, 100), false)

  const instantSession = makeSession([makeTurn({ id: 'fast', status: 'RUNNING', parts: [{ kind: 'text', text: 'Instant text' }] })])
  assert.equal(pacer.sync(instantSession, 100, true), false)
  assert.equal(pacer.project(instantSession).session, instantSession)
})

test('usePacedTranscript drives throttled rAF updates and snaps on hidden tab', async (t) => {
  const document = new globalThis.EventTarget()
  document.hidden = false
  let frameTime = 0
  let queuedFrame
  const window = new globalThis.EventTarget()
  window.matchMedia = () => ({ matches: false, addEventListener() {}, removeEventListener() {} })

  Object.defineProperty(globalThis, 'document', { configurable: true, value: document })
  Object.defineProperty(globalThis, 'window', { configurable: true, value: window })
  Object.defineProperty(globalThis, 'performance', { configurable: true, value: { now: () => frameTime } })
  Object.defineProperty(globalThis, 'requestAnimationFrame', {
    configurable: true,
    value: (cb) => {
      queuedFrame = cb
      return 1
    },
  })
  Object.defineProperty(globalThis, 'cancelAnimationFrame', {
    configurable: true,
    value: () => {
      queuedFrame = undefined
    },
  })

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

  const source = ref(makeSession([]))
  let paced
  const app = renderer.createApp({
    setup() {
      paced = usePacedTranscript(source)
      return () => null
    },
  })
  app.mount(new Element())
  t.after(() => {
    app.unmount()
    Reflect.deleteProperty(globalThis, 'document')
    Reflect.deleteProperty(globalThis, 'window')
    Reflect.deleteProperty(globalThis, 'performance')
    Reflect.deleteProperty(globalThis, 'requestAnimationFrame')
    Reflect.deleteProperty(globalThis, 'cancelAnimationFrame')
  })

  const targetText = 'Smoothly paced answer '.repeat(8)
  frameTime = 100
  source.value = makeSession([makeTurn({ status: 'RUNNING', parts: [{ kind: 'text', text: targetText }] })])
  await nextTick()
  assert.ok(queuedFrame, 'expected requestAnimationFrame to be scheduled')

  // First 16ms frame is throttled (< 32ms); 40ms advances pacing cleanly.
  queuedFrame(116)
  assert.ok(queuedFrame, 'expected throttled frame to re-schedule')
  queuedFrame(600)
  const mid = paced.displayedSession.value.turns[0].parts[0].text
  assert.ok(mid.length > 0 && mid.length < targetText.length)

  // Hiding the tab snaps remaining output cleanly and cancels rAF.
  document.hidden = true
  document.dispatchEvent(new globalThis.Event('visibilitychange'))
  assert.equal(queuedFrame, undefined)
  assert.equal(paced.displayedSession.value.turns[0].parts[0].text, targetText)
})
