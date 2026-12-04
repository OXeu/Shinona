import assert from 'node:assert/strict'
import { Buffer } from 'node:buffer'
import { readFileSync } from 'node:fs'
import { dirname } from 'node:path'
import { test } from 'node:test'
import { setImmediate, setTimeout } from 'node:timers/promises'
import { fileURLToPath, URL } from 'node:url'
import { build } from 'esbuild'
import { compileScript, parse } from 'vue/compiler-sfc'

const modules = [
  new URL('../src/features/terminal/terminalStream.ts', import.meta.url),
  new URL('../src/features/terminal/terminalApi.ts', import.meta.url),
  new URL('../src/shared/base64.ts', import.meta.url),
  new URL('../src/shared/http.ts', import.meta.url),
]
const surfacePath = fileURLToPath(new URL('../src/features/terminal/TerminalSurface.vue', import.meta.url))
const surfaceStubs = {
  '@xterm/xterm': `export class Terminal {
    static current
    constructor(options) { this.options = options; Terminal.current = this }
    writes = []
    text = ''
    resets = 0
    loadAddon() {}
    open() {}
    dispose() {}
    onBinary() {}
    onData(callback) { this.send = callback }
    write(data, callback) { this.writes.push({ data, callback }) }
    flushWrite() {
      const { data, callback } = this.writes.shift()
      this.text += typeof data === 'string' ? data : new TextDecoder().decode(data)
      callback?.()
    }
    reset() {
      this.resets++
      this.text = ''
    }
  }`,
  '@xterm/addon-fit': 'export class FitAddon { proposeDimensions() {} }',
  '@xterm/xterm/css/xterm.css': '',
  '../../shared/ui/elements': `export const UiBox = {
    props: ['elementRef'],
    setup(props) {
      props.elementRef({})
      return () => null
    },
  }`,
}
const { outputFiles } = await build({
  stdin: {
    contents: [
      ...modules.map(url => 'export * from ' + JSON.stringify(fileURLToPath(url))),
      `export { default as TerminalSurface } from ${JSON.stringify(surfacePath)}`,
      'export { Terminal } from "@xterm/xterm"',
      'export { createRenderer } from "vue"',
    ].join('\n'),
    resolveDir: import.meta.dirname,
  },
  platform: 'node',
  format: 'esm',
  bundle: true,
  write: false,
  plugins: [{
    name: 'test-terminal-surface',
    setup(plugin) {
      plugin.onResolve({ filter: /^(?:@xterm\/|\.\.\/\.\.\/shared\/ui\/elements$)/ }, ({ path }) => (
        Object.hasOwn(surfaceStubs, path) ? { path, namespace: 'terminal-surface-stub' } : undefined
      ))
      plugin.onLoad({ filter: /.*/, namespace: 'terminal-surface-stub' }, ({ path }) => ({ contents: surfaceStubs[path] }))
      plugin.onLoad({ filter: /\/TerminalSurface\.vue$/ }, ({ path }) => {
        const { descriptor } = parse(readFileSync(path, 'utf8'), { filename: path })
        const { content } = compileScript(descriptor, { id: 'terminal-surface', inlineTemplate: true })
        return { contents: content, loader: 'ts', resolveDir: dirname(surfacePath) }
      })
    },
  }],
  footer: { js: '//# sourceURL=terminal-stream.test.bundle.js' },
})
const {
  createRenderer,
  createTerminalInputQueue,
  createTerminalPoller,
  decodeBase64,
  encodeBase64,
  HttpError,
  Terminal,
  TerminalSurface,
  terminalApi,
  terminalChunkSize,
  terminalMaxBufferedBytes,
} = await import('data:text/javascript;base64,' + Buffer.from(outputFiles[0].contents).toString('base64'))

function mountTerminalSurface(t) {
  t.mock.timers.enable({ apis: ['setTimeout'] })
  const document = new globalThis.EventTarget()
  document.visibilityState = 'visible'
  document.documentElement = { dataset: {} }
  const window = new EventTarget()
  const media = new EventTarget() as EventTarget & { matches: boolean }
  media.matches = false
  Object.defineProperty(window, 'matchMedia', { value: () => media })
  let observeTheme: (() => void) | undefined
  const browser = {
    document,
    window,
    MutationObserver: class {
      constructor(callback: () => void) { observeTheme = callback }
      observe() {}
      disconnect() { observeTheme = undefined }
    },
    ResizeObserver: class {
      observe() {}
      disconnect() {}
    },
    cancelAnimationFrame() {},
  }
  for (const [key, value] of Object.entries(browser)) {
    Object.defineProperty(globalThis, key, { configurable: true, value })
  }
  const polls = []
  const inputs = []
  t.mock.method(globalThis, 'fetch', (path, { body }) => {
    const url = new URL(path, 'https://example.test')
    if (url.pathname.endsWith('/poll')) {
      const { promise, resolve, reject } = Promise.withResolvers()
      polls.push({ offset: Number(url.searchParams.get('offset')), resolve, reject })
      return promise
    }
    if (url.pathname.endsWith('/input')) {
      const input = JSON.parse(body)
      inputs.push(input)
      return globalThis.Response.json({ state: 'running', offset: input.offset })
    }
    assert.equal(url.pathname, '/api/terminal/v1/resize')
    return new globalThis.Response(null, { status: 204 })
  })

  const renderer = createRenderer({ createComment: () => ({}), insert() {}, remove() {} })
  let disconnected = false
  const app = renderer.createApp(TerminalSurface, {
    sessionId: 'session', terminalId: 'tab', active: true, onDisconnected: () => { disconnected = true },
  })
  const { connect } = app.mount({})
  t.after(() => {
    app.unmount()
    for (const key of Object.keys(browser)) Reflect.deleteProperty(globalThis, key)
  })

  async function respond(frame) {
    polls.at(-1).resolve(globalThis.Response.json({ state: 'running', ...frame }))
    await setImmediate()
  }

  async function setVisible(visible) {
    document.visibilityState = visible ? 'visible' : 'hidden'
    document.dispatchEvent(new globalThis.Event('visibilitychange'))
    await setImmediate()
  }

  function setDarkMode(dark: boolean) {
    media.matches = dark
    media.dispatchEvent(new Event('change'))
    return setImmediate()
  }

  function setTheme(theme?: 'light' | 'dark') {
    document.documentElement.dataset.theme = theme
    observeTheme?.()
    return setImmediate()
  }

  return { connect, isDisconnected: () => disconnected, inputs, polls, respond, screen: Terminal.current, setVisible, setDarkMode, setTheme }
}

test('the mounted terminal updates its ANSI palette when the system or root theme changes', async t => {
  const { screen, setDarkMode, setTheme } = mountTerminalSurface(t)
  const light = screen.options.theme
  assert.equal(light.background, '#ffffff')
  await setDarkMode(true)
  assert.equal(screen.options.theme.background, '#09090b')
  assert.notEqual(screen.options.theme.blue, light.blue)
  await setTheme('light')
  assert.deepEqual(screen.options.theme, light)
  await setTheme()
  assert.equal(screen.options.theme.background, '#09090b')
})

test('manual reconnect resets after queued writes and before polling from offset zero', async t => {
  const { connect, isDisconnected, polls, respond, screen, setVisible } = mountTerminalSurface(t)
  await respond({ offset: 3, data: 'b2xk' })
  for (const delay of [100, 500, 1_000, 2_000]) {
    t.mock.timers.tick(delay)
    polls.at(-1).reject(new Error('network error'))
    await setImmediate()
  }
  assert.equal(isDisconnected(), true)
  const count = polls.length
  connect()
  assert.equal(polls.length, count)
  await setVisible(false)
  await setVisible(true)
  assert.equal(polls.length, count)

  screen.flushWrite()
  assert.equal(screen.text, 'old')
  assert.equal(screen.resets, 0)
  screen.flushWrite()
  assert.equal(screen.text, '')
  assert.equal(screen.resets, 1)
  assert.equal(polls.length, count + 1)
  assert.equal(polls.at(-1).offset, 0)
  await respond({ offset: 3, data: 'bmV3' })
  screen.flushWrite()
  assert.equal(screen.text, 'new')
})

for (const truncated of [false, true]) {
  test(`flooded terminal accepts Ctrl+C after bounded replay (truncated=${truncated})`, async t => {
    const { inputs, respond, screen } = mountTerminalSurface(t)
    const historyBytes = 256 * 1024
    await respond({ offset: historyBytes - 2, data: 'YQ==', more: true })
    screen.send('\x03')
    assert.deepEqual(inputs, [])
    t.mock.timers.tick(0)
    const offset = truncated ? historyBytes - 1 : historyBytes
    await respond({ offset, data: 'Yg==', more: true, truncated })
    t.mock.timers.tick(0)
    await respond({ offset: historyBytes + 1, data: 'Yw==', more: true })

    screen.flushWrite()
    screen.send('\x03')
    assert.deepEqual(inputs, [])
    screen.flushWrite()
    screen.send('\x03')
    assert.deepEqual(inputs, [{ session: 'session', terminal: 'tab', data: 'Aw==', offset: historyBytes + 1 }])
    await setImmediate()
  })
}

test('base64 helpers round-trip all byte values and large payloads', () => {
  const allBytes = new Uint8Array(new ArrayBuffer(256))
  for (let i = 0; i < 256; i++) {
    allBytes[i] = i
  }
  assert.deepEqual(decodeBase64(encodeBase64(allBytes)), allBytes)

  const large = new Uint8Array(new ArrayBuffer(20 * 1024))
  for (let i = 0; i < large.length; i++) {
    large[i] = (i * 31) & 0xff
  }
  assert.deepEqual(decodeBase64(encodeBase64(large)), large)
})

test('createTerminalInputQueue serializes FIFO writes, coalesces small chunks, and splits oversized payloads', async () => {
  const sent = []
  let releaseFirst
  const firstPending = new Promise(resolve => {
    releaseFirst = resolve
  })
  let overflowCount = 0
  let errorCount = 0

  const queue = createTerminalInputQueue({
    chunkSize: terminalChunkSize,
    maxBuffered: terminalMaxBufferedBytes,
    send: async bytes => {
      sent.push(Array.from(bytes))
      if (sent.length === 1) await firstPending
    },
    onOverflow: () => overflowCount++,
    onError: () => errorCount++,
  })

  queue.push(new Uint8Array([1, 2]))
  queue.push(new Uint8Array([3, 4]))
  queue.push(new Uint8Array([5, 6]))

  assert.equal(sent.length, 1)
  assert.deepEqual(sent[0], [1, 2])

  releaseFirst()
  await setTimeout(10)
  assert.equal(sent.length, 2)
  assert.deepEqual(sent[1], [3, 4, 5, 6])

  const oversized = new Uint8Array(new ArrayBuffer(terminalChunkSize + 5))
  oversized.fill(7)
  queue.push(oversized)
  await setTimeout(10)

  assert.equal(sent.length, 4)
  assert.equal(sent[2].length, terminalChunkSize)
  assert.equal(sent[3].length, 5)
  assert.equal(overflowCount, 0)
  assert.equal(errorCount, 0)
})

test('createTerminalInputQueue rejects overflow without mutating queue and suppresses aborted errors on reset', async () => {
  const sent = []
  let aborted = false
  let overflowCount = 0
  let errorCount = 0

  const queue = createTerminalInputQueue({
    chunkSize: 8,
    maxBuffered: 10,
    send: (bytes, signal) => new Promise((resolve, reject) => {
      sent.push(bytes.length)
      signal.addEventListener('abort', () => {
        aborted = true
        const error = new Error('aborted')
        error.name = 'AbortError'
        reject(error)
      }, { once: true })
      if (sent.length > 1) resolve()
    }),
    onOverflow: () => overflowCount++,
    onError: () => errorCount++,
  })

  queue.push(new Uint8Array(6))
  queue.push(new Uint8Array(5))
  assert.equal(overflowCount, 1)

  queue.reset()
  await setTimeout(10)
  assert.equal(aborted, true)
  assert.equal(errorCount, 0)

  queue.push(new Uint8Array(4))
  await setTimeout(10)
  assert.deepEqual(sent, [6, 4])

  queue.dispose()
  queue.push(new Uint8Array(2))
  assert.deepEqual(sent, [6, 4])
})

test('createTerminalInputQueue drops pending chunks on error, resets in-flight queues, and recovers', async () => {
  let failNext = true
  let releaseSecond
  const secondGate = new Promise(resolve => {
    releaseSecond = resolve
  })
  const sent = []
  const errors = []

  const queue = createTerminalInputQueue({
    chunkSize: 8,
    maxBuffered: 16,
    send: async bytes => {
      sent.push(Array.from(bytes))
      if (failNext) {
        failNext = false
        throw new Error('temporary 500')
      }
      if (sent.length === 2) await secondGate
    },
    onOverflow: () => assert.fail('unexpected overflow'),
    onError: error => errors.push(error.message),
  })

  queue.push(new Uint8Array([1]))
  queue.push(new Uint8Array([2]))
  await setTimeout(10)
  assert.deepEqual(sent, [[1]])
  assert.deepEqual(errors, ['temporary 500'])

  queue.push(new Uint8Array([3]))
  queue.push(new Uint8Array([4]))
  queue.reset()
  releaseSecond()
  await setTimeout(10)
  assert.deepEqual(sent, [[1], [3]])

  queue.push(new Uint8Array([5]))
  await setTimeout(10)
  assert.deepEqual(sent, [[1], [3], [5]])
})

function polling(t) {
  t.mock.timers.enable({ apis: ['setTimeout'] })
  const calls = []
  const events = []
  const poller = createTerminalPoller({
    poll(offset, signal) {
      const { promise, resolve, reject } = Promise.withResolvers()
      calls.push({ offset, signal, resolve, reject })
      return promise
    },
    onResponse: response => events.push(response),
    onUnauthorized: () => events.push('unauthorized'),
    onSettled: state => events.push(state ?? 'settled'),
    onDisconnected: () => events.push('disconnected'),
  })
  t.after(() => poller.stop())

  async function advance(delay) {
    const count = calls.length
    if (delay > 0) {
      t.mock.timers.tick(delay - 1)
      assert.equal(calls.length, count)
      t.mock.timers.tick(1)
    } else {
      t.mock.timers.tick(0)
    }
    assert.equal(calls.length, count + 1)
    return calls.at(-1)
  }

  async function respond(frame = {}) {
    const call = calls.at(-1)
    call.resolve({ state: 'running', offset: call.offset, ...frame })
    await setImmediate()
  }

  async function reject(error) {
    calls.at(-1).reject(error)
    await setImmediate()
  }

  return { poller, calls, events, advance, respond, reject }
}

test('polling backs off through consecutive empty frames and resets on output and activity', async t => {
  const { poller, events, advance, respond } = polling(t)
  poller.setActive(true)
  for (const delay of [100, 200, 400, 800, 1_500, 2_500, 2_500]) {
    await respond()
    await advance(delay)
  }
  const output = { state: 'running', offset: 3, data: 'YWJj' }
  await respond(output)
  assert.deepEqual(events.at(-1), output)
  assert.equal((await advance(100)).offset, 3)
  await respond()
  await advance(100)
  await respond()
  poller.notifyActivity()
  await advance(100)
  await respond()
  await advance(100)
})

test('polling uses the starting cadence and drains backlog immediately', async t => {
  const { poller, advance, respond } = polling(t)
  poller.setActive(true)
  await respond({ state: 'starting' })
  await advance(150)
  await respond({ state: 'starting', offset: 1, data: 'YQ==', more: true })
  assert.equal((await advance(0)).offset, 1)
  await respond({ state: 'starting' })
  await advance(150)
})

test('deactivation cancels timers and requests and reactivation resumes from the saved offset', async t => {
  const { poller, calls, events, respond } = polling(t)
  assert.equal(calls.length, 0)
  poller.setActive(true)
  const output = { state: 'running', offset: 1, data: 'YQ==' }
  await respond(output)
  poller.setActive(false)
  t.mock.timers.tick(3_000)
  assert.equal(calls.length, 1)
  poller.setActive(true)
  const interrupted = calls[1]
  assert.equal(interrupted.offset, 1)
  poller.setActive(false)
  assert.equal(interrupted.signal.aborted, true)
  poller.setActive(true)
  assert.equal(calls[2].offset, 1)
  interrupted.resolve({ state: 'running', offset: 2, data: 'Yg==' })
  await setImmediate()
  assert.deepEqual(events, [output])
  assert.equal(calls[2].signal.aborted, false)
})

test('piggyback replies advance the shared offset and discard stale or duplicate poll output', async t => {
  const { poller, calls, events, advance, respond } = polling(t)
  poller.setActive(true)
  await respond({ offset: 1, data: 'YQ==' })
  await advance(100)
  for (const delay of [100, 200, 400]) {
    await respond()
    await advance(delay)
  }
  const interrupted = calls.at(-1)
  events.length = 0
  assert.equal(poller.beforeInput(), 1)
  assert.equal(interrupted.signal.aborted, true)
  t.mock.timers.tick(5_000)
  assert.equal(calls.length, 5)

  const echo = { state: 'running', offset: 3, data: 'YmM=' }
  poller.applyInputResponse(echo)
  interrupted.resolve({ state: 'running', offset: 4, data: 'YmNk' })
  await setImmediate()
  assert.deepEqual(events, [echo])
  assert.equal((await advance(100)).offset, 3)
  await respond({ state: 'exited', offset: 2, data: 'Yg==' })
  assert.deepEqual(events, [echo])
  assert.equal((await advance(100)).offset, 3)
  await respond(echo)
  assert.equal(events.at(-1).data, undefined)
  assert.equal(poller.beforeInput(), 3)
  poller.applyInputResponse({ state: 'running', offset: 4, data: 'ZA==', more: true })
  assert.equal((await advance(0)).offset, 4)
})

test('polling resumes after an unsuccessful input and stays paused while inactive', async t => {
  const { poller, calls, advance, respond } = polling(t)
  poller.setActive(true)
  assert.equal(poller.beforeInput(), 0)
  poller.resumeAfterInput()
  assert.equal((await advance(100)).offset, 0)
  await respond()

  poller.beforeInput()
  poller.setActive(false)
  poller.resumeAfterInput()
  t.mock.timers.tick(5_000)
  assert.equal(calls.length, 2)
  poller.setActive(true)
  assert.equal(calls[2].offset, 0)
})

for (const state of ['exited', 'failed']) {
  test(`polling drains all output before reporting ${state}`, async t => {
    const { poller, calls, events, advance, respond } = polling(t)
    poller.setActive(true)
    const first = { state, offset: 1, data: 'YQ==', more: true }
    const last = { state, offset: 2, data: 'Yg==' }
    await respond(first)
    assert.deepEqual(events, [first])
    assert.equal((await advance(0)).offset, 1)
    await respond(last)
    assert.deepEqual(events, [first, last, state])
    poller.setActive(false)
    poller.setActive(true)
    t.mock.timers.tick(5_000)
    assert.equal(calls.length, 2)
  })
}

for (const [status, outcome] of [[401, 'unauthorized'], [404, 'settled']]) {
  test(`polling stops on HTTP ${status}`, async t => {
    const { poller, calls, events, reject } = polling(t)
    poller.setActive(true)
    await reject(new HttpError(status, 'failed'))
    assert.deepEqual(events, [outcome])
    t.mock.timers.tick(5_000)
    assert.equal(calls.length, 1)
  })
}

test('transient poll failures retry and successful polls and input replies reset the retry count', async t => {
  const { poller, calls, events, advance, respond, reject } = polling(t)
  poller.setActive(true)
  await reject(new HttpError(409, 'busy'))
  await advance(500)
  await respond()
  await advance(100)
  await reject(new HttpError(500, 'unavailable'))
  await advance(500)
  await reject(new HttpError(503, 'unavailable'))
  poller.beforeInput()
  poller.applyInputResponse({ state: 'running', offset: 0 })
  await advance(100)

  for (const delay of [500, 1_000, 2_000]) {
    await reject(new Error('network error'))
    await advance(delay)
  }
  await reject(new Error('network error'))
  assert.deepEqual(events.map(event => event.state ?? event), ['running', 'running', 'disconnected'])
  t.mock.timers.tick(5_000)
  assert.equal(calls.length, 8)
})

test('terminal API encodes poll cursors and input and accepts optional creation dimensions', async t => {
  const calls = []
  const reply = { state: 'running', offset: 5, data: 'YQ==' }
  t.mock.method(globalThis, 'fetch', async (path, options) => {
    calls.push({ path, ...options })
    if (path.endsWith('/create')) return globalThis.Response.json({ id: 'tab', number: 1 }, { status: 201 })
    return globalThis.Response.json(reply)
  })
  const { signal } = new globalThis.AbortController()

  assert.deepEqual(await terminalApi.poll('session &', 'tab?', 4, signal), reply)
  const { path, method, cache, signal: pollSignal } = calls[0]
  const url = new URL(path, 'https://example.test')
  assert.equal(url.pathname, '/api/terminal/v1/poll')
  assert.deepEqual(Object.fromEntries(url.searchParams), { session: 'session &', terminal: 'tab?', offset: '4' })
  assert.deepEqual([method, cache, pollSignal], ['GET', 'no-store', signal])
  assert.deepEqual(await terminalApi.input('session', 'tab', 'YQ==', 0, signal), reply)
  assert.equal(calls[1].path, '/api/terminal/v1/input')
  assert.equal(calls[1].method, 'POST')
  assert.deepEqual(JSON.parse(calls[1].body), { session: 'session', terminal: 'tab', data: 'YQ==', offset: 0 })

  await terminalApi.create('session', signal, { cols: 120, rows: 36 })
  assert.deepEqual(JSON.parse(calls[2].body), { session: 'session', cols: 120, rows: 36 })
  await terminalApi.create('session', signal)
  assert.deepEqual(JSON.parse(calls[3].body), { session: 'session' })
})
