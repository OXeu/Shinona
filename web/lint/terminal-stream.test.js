import assert from 'node:assert/strict'
import { ReadableStream } from 'node:stream/web'
import { test } from 'node:test'
import { setTimeout } from 'node:timers/promises'
import { TextEncoder } from 'node:util'

import {
  createTerminalInputQueue,
  decodeBase64,
  encodeBase64,
  readTerminalEvents,
  terminalChunkSize,
  terminalMaxBufferedBytes,
} from '../src/features/sessions/terminalStream.ts'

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

test('readTerminalEvents parses split chunks, CRLF, comments, multiline data, and ignores trailing incomplete frames', async () => {
  const encoder = new TextEncoder()
  const chunks = [
    ': initial ',
    'ping\r\nevent: state\r',
    '\ndata: {"state":"running"}\r\n\r\n',
    'event: output\ndata: line1\n',
    'data: line2\n\n: keepalive\n\nevent: output\ndata: truncated',
  ]
  const stream = new ReadableStream({
    start(controller) {
      for (const chunk of chunks) {
        controller.enqueue(encoder.encode(chunk))
      }
      controller.close()
    },
  })

  const events = []
  await readTerminalEvents(stream, event => events.push(event))

  assert.deepEqual(events, [
    { event: 'state', data: '{"state":"running"}' },
    { event: 'output', data: 'line1\nline2' },
  ])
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

test('readTerminalEvents handles default event name, event resets, leading spaces, and split UTF-8 bytes', async () => {
  const encoder = new TextEncoder()
  const raw = 'data:   two leading spaces\n\nevent: stale\n\ndata: fallback\n\n'
  const rawBytes = encoder.encode(raw)
  const utf8Bytes = encoder.encode('event: text\ndata: 中文\n\n')
  const combined = new Uint8Array(rawBytes.length + utf8Bytes.length)
  combined.set(rawBytes, 0)
  combined.set(utf8Bytes, rawBytes.length)

  const stream = new ReadableStream({
    start(controller) {
      for (const byte of combined) {
        controller.enqueue(new Uint8Array([byte]))
      }
      controller.close()
    },
  })

  const events = []
  await readTerminalEvents(stream, event => events.push(event))

  assert.deepEqual(events, [
    { event: 'message', data: '  two leading spaces' },
    { event: 'message', data: 'fallback' },
    { event: 'text', data: '中文' },
  ])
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
