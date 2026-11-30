import { HttpError } from '../../shared/http'
import type { TerminalPollResponse, TerminalState } from './terminalApi'

export const terminalChunkSize = 16_384
export const terminalMaxBufferedBytes = 512 * 1024

const maxPollDelay = 2_500
export const terminalPollDelays = [100, 200, 400, 800, 1_500, maxPollDelay] as const
export const terminalStartingPollDelay = 150
export const terminalPollRetryDelays = [500, 1_000, 2_000] as const

const [fastPollDelay] = terminalPollDelays

interface TerminalPollerOptions {
  poll: (offset: number, signal: AbortSignal) => Promise<TerminalPollResponse>
  onResponse: (response: TerminalPollResponse) => void
  onUnauthorized: () => void
  onSettled: (state?: Extract<TerminalState, 'exited' | 'failed'>) => void
  onDisconnected: () => void
}

export function createTerminalPoller(options: TerminalPollerOptions) {
  let active = false
  let stopped = false
  let inputPending = false
  let offset = 0
  let idleStep = 0
  let failures = 0
  let timer: { id: ReturnType<typeof setTimeout>; delay: number } | undefined
  let request: AbortController | undefined

  function cancelPoll() {
    clearTimeout(timer?.id)
    timer = undefined
    request?.abort()
    request = undefined
  }

  function stop() {
    stopped = true
    cancelPoll()
  }

  function canPoll() {
    return active && !stopped && !inputPending && !request
  }

  function schedule(delay: number) {
    if (!canPoll()) return
    clearTimeout(timer?.id)
    const id = setTimeout(() => {
      timer = undefined
      void poll()
    }, delay)
    timer = { id, delay }
  }

  function nextPollDelay(response: TerminalPollResponse) {
    if (response.data) idleStep = 0
    if (response.more) return 0
    if (response.state === 'starting') return terminalStartingPollDelay
    if (response.data) return fastPollDelay
    const delay = terminalPollDelays[idleStep] ?? maxPollDelay
    idleStep = Math.min(idleStep + 1, terminalPollDelays.length - 1)
    return delay
  }

  function applyResponse(response: TerminalPollResponse) {
    failures = 0
    if (response.offset < offset) return
    const frame = response.offset === offset && response.data ? { ...response, data: undefined } : response
    offset = frame.offset
    options.onResponse(frame)
    if (!frame.more && (frame.state === 'exited' || frame.state === 'failed')) {
      stop()
      options.onSettled(frame.state)
    }
    return frame
  }

  function handlePollError(error: unknown) {
    const status = error instanceof HttpError ? error.status : undefined
    if (status === 401) {
      stop()
      options.onUnauthorized()
      return
    }
    if (status === 404) {
      stop()
      options.onSettled()
      return
    }
    const delay = terminalPollRetryDelays[failures]
    if (delay === undefined) {
      stop()
      options.onDisconnected()
      return
    }
    failures++
    schedule(delay)
  }

  async function poll() {
    if (!canPoll()) return
    const controller = new AbortController()
    request = controller
    let response: TerminalPollResponse
    try {
      response = await options.poll(offset, controller.signal)
    } catch (error) {
      if (request !== controller) return
      request = undefined
      handlePollError(error)
      return
    }
    if (request !== controller) return
    request = undefined
    const frame = applyResponse(response)
    schedule(frame ? nextPollDelay(frame) : fastPollDelay)
  }

  function notifyActivity() {
    idleStep = 0
    if (!timer || timer.delay > fastPollDelay) schedule(fastPollDelay)
  }

  return {
    setActive(value: boolean) {
      if (active === value || stopped) return
      active = value
      if (!active) {
        cancelPoll()
        return
      }
      idleStep = 0
      void poll()
    },
    beforeInput() {
      inputPending = true
      cancelPoll()
      return offset
    },
    applyInputResponse(response: TerminalPollResponse) {
      if (!inputPending || stopped) return
      inputPending = false
      idleStep = 0
      const frame = applyResponse(response)
      schedule(frame?.more ? 0 : fastPollDelay)
    },
    resumeAfterInput() {
      if (!inputPending) return
      inputPending = false
      notifyActivity()
    },
    notifyActivity,
    stop,
  }
}

export interface TerminalInputQueueOptions {
  send: (bytes: Uint8Array<ArrayBuffer>, signal: AbortSignal) => Promise<void>
  onOverflow: () => void
  onError: (error: unknown) => void
  chunkSize?: number
  maxBuffered?: number
}

export interface TerminalInputQueue {
  push: (bytes: Uint8Array<ArrayBuffer>) => void
  reset: () => void
  dispose: () => void
}

const encodeSliceSize = 4096

export function encodeBase64(bytes: Uint8Array): string {
  let binary = ''
  for (let start = 0; start < bytes.length; start += encodeSliceSize) {
    const slice = bytes.subarray(start, Math.min(start + encodeSliceSize, bytes.length))
    binary += String.fromCharCode(...slice)
  }
  return btoa(binary)
}

export function decodeBase64(encoded: string): Uint8Array<ArrayBuffer> {
  const binary = atob(encoded)
  const bytes = new Uint8Array(new ArrayBuffer(binary.length))
  for (let i = 0; i < binary.length; i++) {
    bytes[i] = binary.charCodeAt(i)
  }
  return bytes
}

function takeNextBatch(
  chunks: Uint8Array<ArrayBuffer>[],
  chunkSize: number,
): { batch: Uint8Array<ArrayBuffer>; remaining: number } {
  const first = chunks[0]
  if (!first) return { batch: new Uint8Array(new ArrayBuffer(0)), remaining: 0 }
  if (first.length > chunkSize) {
    const batch = first.slice(0, chunkSize)
    chunks[0] = first.slice(chunkSize)
    return { batch, remaining: batch.length }
  }
  const second = chunks[1]
  if (!second || first.length + second.length > chunkSize) {
    chunks.shift()
    return { batch: first, remaining: first.length }
  }
  let total = 0
  let count = 0
  while (count < chunks.length) {
    const candidate = chunks[count]
    if (!candidate || total + candidate.length > chunkSize) break
    total += candidate.length
    count++
  }
  const combined = new Uint8Array(new ArrayBuffer(total))
  let offset = 0
  for (let i = 0; i < count; i++) {
    const part = chunks.shift()
    if (!part) break
    combined.set(part, offset)
    offset += part.length
  }
  return { batch: combined, remaining: total }
}

export function createTerminalInputQueue(options: TerminalInputQueueOptions): TerminalInputQueue {
  const chunkSize = options.chunkSize ?? terminalChunkSize
  const maxBuffered = options.maxBuffered ?? terminalMaxBufferedBytes
  let chunks: Uint8Array<ArrayBuffer>[] = []
  let queuedBytes = 0
  let inFlightBytes = 0
  let generation = 0
  let draining = false
  let disposed = false
  let activeController: AbortController | undefined

  const clear = () => {
    generation++
    activeController?.abort()
    activeController = undefined
    chunks = []
    queuedBytes = 0
    inFlightBytes = 0
    draining = false
  }

  async function drain(runGeneration: number): Promise<void> {
    try {
      while (!disposed && runGeneration === generation && chunks.length > 0) {
        const { batch, remaining } = takeNextBatch(chunks, chunkSize)
        queuedBytes -= remaining
        inFlightBytes = batch.length
        const controller = new AbortController()
        activeController = controller
        try {
          await options.send(batch, controller.signal)
        } catch (error) {
          if (disposed || runGeneration !== generation || controller.signal.aborted) {
            return
          }
          chunks = []
          queuedBytes = 0
          options.onError(error)
          return
        } finally {
          if (runGeneration === generation) {
            inFlightBytes = 0
            activeController = undefined
          }
        }
      }
    } finally {
      if (runGeneration === generation) {
        draining = false
      }
    }
  }

  return {
    push(bytes: Uint8Array<ArrayBuffer>) {
      if (disposed || bytes.length === 0) return
      if (queuedBytes + inFlightBytes + bytes.length > maxBuffered) {
        options.onOverflow()
        return
      }
      chunks.push(bytes)
      queuedBytes += bytes.length
      if (!draining) {
        draining = true
        void drain(generation)
      }
    },
    reset() {
      if (!disposed) clear()
    },
    dispose() {
      disposed = true
      clear()
    },
  }
}
