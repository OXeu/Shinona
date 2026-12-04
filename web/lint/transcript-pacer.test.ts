import assert from 'node:assert/strict'
import { Buffer } from 'node:buffer'
import { test } from 'node:test'
import { fileURLToPath, URL } from 'node:url'
import { build } from 'esbuild'

const { outputFiles } = await build({
  stdin: {
    contents: `export { TranscriptPacer } from './src/features/sessions/transcriptPacer'
      export { usePacedTranscript } from './src/features/sessions/usePacedTranscript'
      export { default as UiMarkdown } from './src/shared/ui/UiMarkdown'
      export { parseMarkdownDocument } from './src/shared/markdown'
      export {
        revealAlpha,
        segmentRevealText,
        sweepMaskStyle,
        visualLength,
      } from './src/shared/markdownReveal'
      export { createRenderer, h, nextTick, ref } from 'vue'`,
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
  usePacedTranscript,
  UiMarkdown,
  parseMarkdownDocument,
  revealAlpha,
  segmentRevealText,
  sweepMaskStyle,
  visualLength,
  createRenderer,
  h,
  nextTick,
  ref,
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

class MockElement {
  constructor(tag = 'div') {
    this.tag = tag
    this.props = {}
    this.children = []
    this.text = ''
    this.parent = null
  }
  appendChild(child) {
    child.parent = this
    this.children.push(child)
  }
}

function createDomRenderer() {
  return createRenderer({
    createElement: (tag) => new MockElement(tag),
    createText: (text) => {
      const node = new MockElement('#text')
      node.text = text
      return node
    },
    createComment: () => new MockElement('#comment'),
    setText(node, text) {
      node.text = text
    },
    setElementText(node, text) {
      node.children = text ? [new MockElement('#text')] : []
      if (node.children[0]) node.children[0].text = text
    },
    patchProp(el, key, _prev, next) {
      el.props[key] = next
    },
    insert(el, parent) {
      if (parent && el) parent.appendChild(el)
    },
    remove(el) {
      if (!el?.parent) return
      const idx = el.parent.children.indexOf(el)
      if (idx >= 0) el.parent.children.splice(idx, 1)
    },
    parentNode: (node) => node.parent,
    nextSibling: (node) => {
      if (!node?.parent) return null
      const siblings = node.parent.children
      return siblings[siblings.indexOf(node) + 1] ?? null
    },
  })
}

function collectNodes(root, predicate, out = []) {
  if (predicate(root)) out.push(root)
  for (const child of root.children) collectNodes(child, predicate, out)
  return out
}

function collectText(root) {
  if (root.tag === '#text') return root.text
  return root.children.map(collectText).join('')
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
  assert.equal(projected.reveals.size, 0)
})

test('running sweep waves keep full text intact and preserve monotonic alpha across polls', () => {
  const pacer = new TranscriptPacer()
  assert.equal(pacer.sync(makeSession([]), 0), false)

  const chunk1 = 'Sweep fade reveal words across twenty four hundred milliseconds. '.repeat(4)
  const poll1 = makeSession([makeTurn({ status: 'RUNNING', parts: [{ kind: 'text', text: chunk1 }] })])
  assert.equal(pacer.sync(poll1, 100), true)

  // Mid-wave before completion: full string stays intact (non-typewriter), reveal wave produces gradient masks.
  stepFrames(pacer, 100, 100 + RUNNING_PACE_MS / 2)
  let projected = pacer.project(poll1)
  assert.equal(projected.session.turns[0].parts[0].text, chunk1)
  const reveal1 = projected.reveals.get('turn-1')
  assert.equal(reveal1.revealing, true)
  const textReveal = reveal1.parts.get(0)
  assert.ok(textReveal && textReveal.waves.length === 1)
  const wave = textReveal.waves[0]
  assert.ok(wave.edge > 20 && wave.edge < wave.to)
  const maskStyle = sweepMaskStyle(textReveal, Math.max(0, Math.floor(wave.edge - 12)), Math.ceil(wave.edge))
  assert.ok(maskStyle && (maskStyle['--md-sweep']?.includes('linear-gradient(') || 'opacity' in maskStyle))

  // Sample alphas mid-wave and verify monotonic growth across a mid-wave poll update.
  const samplePositions = [20, 60, 110, 170, 230]
  const alphasBeforePoll2 = samplePositions.map((pos) => revealAlpha(textReveal, pos))
  const chunk2 = chunk1 + 'Appended tail words seamlessly revealed without flicker. '.repeat(4)
  const poll2 = makeSession([makeTurn({ status: 'RUNNING', parts: [{ kind: 'text', text: chunk2 }] })])
  assert.equal(pacer.sync(poll2, 1_300), true)
  const afterSyncReveal = pacer.project(poll2).reveals.get('turn-1').parts.get(0)
  for (let i = 0; i < samplePositions.length; i++) {
    assert.ok(
      revealAlpha(afterSyncReveal, samplePositions[i]) >= alphasBeforePoll2[i] - 1e-6,
      `alpha dropped at pos ${samplePositions[i]} on mid-wave poll`,
    )
  }

  // Advance into tail fade near chunk2 end, then poll chunk3 to ensure tail-fade positions never drop either.
  stepFrames(pacer, 1_300, 1_300 + RUNNING_PACE_MS - 180)
  const tailReveal = pacer.project(poll2).reveals.get('turn-1').parts.get(0)
  assert.ok(tailReveal, 'expected active tail fade near end of pace window')
  const tailPos = Math.max(0, tailReveal.waves.at(-1).to - 6)
  const tailAlphaBeforePoll3 = revealAlpha(tailReveal, tailPos)
  const chunk3 = chunk2 + 'Third chunk after tail fade.'
  const poll3 = makeSession([makeTurn({ status: 'RUNNING', parts: [{ kind: 'text', text: chunk3 }] })])
  assert.equal(pacer.sync(poll3, 3_600), true)
  const tailAlphaAfterPoll3 = revealAlpha(pacer.project(poll3).reveals.get('turn-1').parts.get(0), tailPos)
  assert.ok(tailAlphaAfterPoll3 >= tailAlphaBeforePoll3 - 1e-6, 'alpha dropped during tail-fade poll transition')

  const stillPending = stepFrames(pacer, 3_600, 3_600 + RUNNING_PACE_MS + 200)
  assert.equal(stillPending, false)
  projected = pacer.project(poll3)
  assert.equal(projected.session.turns[0].parts[0].text, chunk3)
  assert.equal(projected.reveals.size, 0)
})

test('strict sequential ordering hides all below-body parts until body wave and fade complete', () => {
  const pacer = new TranscriptPacer()
  assert.equal(pacer.sync(makeSession([]), 0), false)

  const text2 = 'First body paragraph finishing sweep and fade completely. '.repeat(3)
  const text6 = 'Second body paragraph revealed only after first finishes. '.repeat(2)
  const poll = makeSession([makeTurn({
    status: 'RUNNING',
    parts: [
      { kind: 'thinking', text: 'Initial thought', estimatedTokens: 50 },
      { kind: 'tool', tool: 'read', status: 'SUCCEEDED', output: 'file contents' },
      { kind: 'text', text: text2 },
      { kind: 'thinking', text: 'Follow-up thought', estimatedTokens: 400 },
      { kind: 'tool', tool: 'bash', status: 'SUCCEEDED', output: 'bash output' },
      { kind: 'ui', tool: 'arrow', text: 'Chart', output: '{"rows":[1]}' },
      { kind: 'text', text: text6 },
      { kind: 'tool', tool: 'write', status: 'RUNNING', output: 'wrote file' },
    ],
  })])

  assert.equal(pacer.sync(poll, 0), true)

  // Step through sweep into the trailing fade of text2: parts 3..7 must remain completely omitted.
  stepFrames(pacer, 0, Math.floor(RUNNING_PACE_MS * 0.45))
  let projected = pacer.project(poll)
  let view = projected.session.turns[0]
  assert.deepEqual(view.parts.map((part) => part.kind), ['thinking', 'tool', 'text'])
  assert.equal(view.parts[1].output, 'file contents')
  assert.equal(projected.reveals.get('turn-1').revealing, true)

  // Step frame-by-frame to find the exact tick where part 2 finishes its wave + tail fade.
  let time = Math.floor(RUNNING_PACE_MS * 0.45)
  let unlocked = false
  for (; time <= RUNNING_PACE_MS + 400; time += 20) {
    pacer.advance(time)
    projected = pacer.project(poll)
    view = projected.session.turns[0]
    const rev = projected.reveals.get('turn-1')
    const hasPart2Reveal = !!rev?.parts?.has(2)
    if (hasPart2Reveal) {
      assert.equal(view.parts.length, 3, `below-body parts appeared while text_2 still fading at t=${time}`)
      assert.equal(rev.revealing, true)
    } else if (!unlocked) {
      unlocked = true
      assert.deepEqual(view.parts.map((part) => part.kind), ['thinking', 'tool', 'text', 'thinking', 'tool', 'ui', 'text'])
      assert.equal(rev.enteringParts.has(3), true)
      assert.equal(rev.enteringParts.has(4), true)
      assert.equal(rev.enteringParts.has(5), true)
      // tool_7 remains hidden while text_6 sweeps, and thinking_3 tokens start pacing only once unlocked.
      assert.ok(view.parts[3].estimatedTokens < 400, `expected unlocked thinking_3 tokens < 400, got ${view.parts[3].estimatedTokens}`)
      break
    }
  }
  assert.equal(unlocked, true)

  // Finish remaining pace: tool_7 unlocks cleanly once text_6 completes.
  stepFrames(pacer, time, time + RUNNING_PACE_MS + 400)
  projected = pacer.project(poll)
  view = projected.session.turns[0]
  assert.equal(view.parts.length, 8)
  assert.equal(view.parts[7].tool, 'write')
  assert.equal(view.parts[3].estimatedTokens, 400)
  assert.equal(projected.reveals.get('turn-1')?.revealing ?? false, false)

  // Whitespace-only text part never blocks following thinking/tool parts.
  const blankPacer = new TranscriptPacer()
  blankPacer.sync(makeSession([]), 0)
  const blankPoll = makeSession([makeTurn({
    status: 'RUNNING',
    parts: [
      { kind: 'text', text: '   \n  ' },
      { kind: 'thinking', text: 'Allowed immediately', estimatedTokens: 80 },
      { kind: 'tool', tool: 'read', status: 'SUCCEEDED', output: 'ok' },
    ],
  })])
  assert.equal(blankPacer.sync(blankPoll, 0), true)
  const blankProjected = blankPacer.project(blankPoll)
  assert.equal(blankProjected.session.turns[0].parts.length, 3)
  assert.equal(blankProjected.reveals.get('turn-1')?.revealing, false)
})

test('running -> succeeded carries over wave cleanly and gates trailing ui until settled', () => {
  const pacer = new TranscriptPacer()
  assert.equal(pacer.sync(makeSession([]), 0), false)

  const fullOutput = 'Hello streaming world, '.repeat(10)
  const running = makeSession([makeTurn({ status: 'RUNNING', parts: [{ kind: 'text', text: fullOutput }] })])
  pacer.sync(running, 0)
  stepFrames(pacer, 0, RUNNING_PACE_MS / 2)
  const beforeEdge = pacer.project(running).reveals.get('turn-1').parts.get(0).waves[0].edge

  const settled = makeSession([makeTurn({
    status: 'SUCCEEDED',
    output: fullOutput,
    parts: [{ kind: 'text', text: fullOutput }],
  })])
  assert.equal(pacer.sync(settled, 1_200), true)
  let projected = pacer.project(settled)
  assert.equal(projected.session.turns[0].output, fullOutput)
  const rev = projected.reveals.get('turn-1')
  assert.equal(rev.revealing, true)
  assert.ok(rev.output.waves[0].edge >= beforeEdge)

  // Unrelated sync updates mid-catchup preserve reveal progress without snapping.
  assert.equal(pacer.sync(settled, 1_400), true)
  assert.equal(pacer.project(settled).reveals.get('turn-1').revealing, true)

  const stillPending = stepFrames(pacer, 1_400, 1_200 + SETTLE_CATCHUP_MS + 200)
  assert.equal(stillPending, false)
  projected = pacer.project(settled)
  assert.equal(projected.session.turns[0].output, fullOutput)
  assert.equal(projected.reveals.size, 0)

  // Empty output + unfolded text + trailing ui holds ui behind unfolded sweep, then clears reveals on completion.
  const uiPacer = new TranscriptPacer()
  uiPacer.sync(makeSession([]), 0)
  const unfoldedText = 'Unfolded answer paragraph '.repeat(6)
  uiPacer.sync(makeSession([makeTurn({
    status: 'RUNNING',
    parts: [{ kind: 'text', text: unfoldedText }],
  })]), 0)
  stepFrames(uiPacer, 0, 600)
  const uiSettled = makeSession([makeTurn({
    status: 'SUCCEEDED',
    output: '',
    parts: [
      { kind: 'text', text: unfoldedText },
      { kind: 'ui', tool: 'arrow', text: 'Summary', output: '{}' },
    ],
  })])
  assert.equal(uiPacer.sync(uiSettled, 600), true)
  const midUi = uiPacer.project(uiSettled)
  assert.equal(midUi.session.turns[0].parts.length, 1)
  assert.equal(midUi.reveals.get('turn-1').revealing, true)

  assert.equal(stepFrames(uiPacer, 600, 600 + SETTLE_CATCHUP_MS + 200), false)
  const doneUi = uiPacer.project(uiSettled)
  assert.equal(doneUi.session.turns[0].parts.length, 2)
  assert.equal(doneUi.reveals.size, 0)
})

test('markdown AST, CJK/emoji segmentation, and UiMarkdown sweep rendering behave cleanly', () => {
  const sample = [
    '# Heading',
    '',
    'Hello **boldword** and [link](https://example.com/a?x=1) with `code`.',
    '',
    '- bullet 🚀🎉 item',
    '',
    '> quote 中文分词测试',
    '',
    '```js',
    'const x = 1',
    '```',
    '',
    '| Col | Val |',
    '| --- | --- |',
    '| A | 1 |',
    '',
    '---',
  ].join('\n')
  const doc = parseMarkdownDocument(sample)
  assert.equal(visualLength(doc.plainText), doc.totalUnits)

  const segments = segmentRevealText('我们需要配合透明度 🚀🎉 animation.')
  assert.equal(hasLoneSurrogate(segments.join('')), false)
  assert.equal(segments.join(''), '我们需要配合透明度 🚀🎉 animation.')
  assert.ok(segments.includes('🚀') && segments.some((seg) => seg.includes('🎉')))

  const renderer = createDomRenderer()
  const mdText = ref('Hello **boldword** second paragraph.\n\nUnreached block.')
  const mdReveal = ref(undefined)
  const host = new MockElement('root')
  const app = renderer.createApp({
    setup() {
      return () => h(UiMarkdown, { text: mdText.value, reveal: mdReveal.value })
    },
  })
  app.mount(host)

  // Plain fast path emits zero .ui-md-sweep wrapper spans.
  assert.equal(collectNodes(host, (el) => el.props.class === 'ui-md-sweep').length, 0)
  assert.ok(collectNodes(host, (el) => el.tag === 'p').length === 2)

  // Mid-sweep reveal mounts only reached paragraph, preserves <strong>, and applies linear-gradient mask spans.
  mdReveal.value = {
    settled: 0,
    waves: [{ from: 0, to: 48, edge: 16, fadeSpan: 24 }],
  }
  return nextTick().then(() => {
    const paragraphs = collectNodes(host, (el) => el.tag === 'p')
    assert.equal(paragraphs.length, 1, 'unreached second paragraph must be omitted')
    const strongNodes = collectNodes(host, (el) => el.tag === 'strong')
    assert.equal(strongNodes.length, 1)
    assert.equal(collectText(strongNodes[0]), 'boldword')
    const sweepSpans = collectNodes(host, (el) => typeof el.props.class === 'string' && el.props.class.includes('ui-md-sweep'))
    assert.ok(sweepSpans.length > 0, 'expected .ui-md-sweep gradient elements during sweep')
    assert.ok(String(sweepSpans[0].props.style['--md-sweep']).includes('linear-gradient('))
    app.unmount()
  })
})

test('failed, stopped, instant reduced-motion, and usePacedTranscript rAF + hidden-tab snap', async (t) => {
  const pacer = new TranscriptPacer()
  assert.equal(pacer.sync(makeSession([]), 0), false)

  const failed = makeSession([makeTurn({ id: 'err', status: 'FAILED', parts: [{ kind: 'text', text: 'Partial before fail' }] })])
  assert.equal(pacer.sync(failed, 100), false)
  const stopped = makeSession([makeTurn({ id: 'stop', status: 'STOPPED', output: 'Stopped output' })])
  assert.equal(pacer.sync(stopped, 100), false)
  const instant = makeSession([makeTurn({ id: 'fast', status: 'RUNNING', parts: [{ kind: 'text', text: 'Instant text' }] })])
  assert.equal(pacer.sync(instant, 100, true), false)
  assert.equal(pacer.project(instant).session, instant)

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

  const renderer = createDomRenderer()
  const source = ref(makeSession([]))
  let paced
  const app = renderer.createApp({
    setup() {
      paced = usePacedTranscript(source)
      return () => null
    },
  })
  app.mount(new MockElement())
  t.after(() => {
    app.unmount()
    Reflect.deleteProperty(globalThis, 'document')
    Reflect.deleteProperty(globalThis, 'window')
    Reflect.deleteProperty(globalThis, 'performance')
    Reflect.deleteProperty(globalThis, 'requestAnimationFrame')
    Reflect.deleteProperty(globalThis, 'cancelAnimationFrame')
  })

  const targetText = 'Smoothly paced sweep answer '.repeat(8)
  frameTime = 100
  source.value = makeSession([makeTurn({ status: 'RUNNING', parts: [{ kind: 'text', text: targetText }] })])
  await nextTick()
  assert.ok(queuedFrame, 'expected requestAnimationFrame to be scheduled')

  // Frame under 12ms throttle must not advance; frame >= 12ms advances reveal waves smoothly.
  queuedFrame(108)
  const afterThrottled = paced.turnReveals.value.get('turn-1').parts.get(0).waves[0].edge
  assert.equal(afterThrottled, 0)
  assert.ok(queuedFrame, 'expected throttled frame to re-schedule')

  queuedFrame(420)
  const midWave = paced.turnReveals.value.get('turn-1').parts.get(0).waves[0]
  assert.ok(midWave.edge > 0 && midWave.edge < midWave.to)
  assert.equal(paced.displayedSession.value.turns[0].parts[0].text, targetText)

  // Hiding the tab snaps remaining reveal state cleanly and cancels rAF.
  document.hidden = true
  document.dispatchEvent(new globalThis.Event('visibilitychange'))
  assert.equal(queuedFrame, undefined)
  assert.equal(paced.turnReveals.value.size, 0)
  assert.equal(paced.displayedSession.value.turns[0].parts[0].text, targetText)
})
