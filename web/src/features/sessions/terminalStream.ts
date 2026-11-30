export const terminalChunkSize = 16_384
export const terminalMaxBufferedBytes = 512 * 1024

export interface TerminalEvent {
  event: string
  data: string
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

export async function readTerminalEvents(
  stream: ReadableStream<Uint8Array>,
  onEvent: (event: TerminalEvent) => void,
): Promise<void> {
  const reader = stream.getReader()
  const decoder = new TextDecoder('utf-8')
  let buffer = ''
  let eventName = ''
  let dataLines: string[] = []

  const processLine = (rawLine: string) => {
    const line = rawLine.endsWith('\r') ? rawLine.slice(0, -1) : rawLine
    if (line === '') {
      if (dataLines.length > 0) {
        onEvent({ event: eventName || 'message', data: dataLines.join('\n') })
      }
      eventName = ''
      dataLines = []
      return
    }
    if (line.startsWith(':')) return
    const colon = line.indexOf(':')
    const field = colon === -1 ? line : line.slice(0, colon)
    let value = colon === -1 ? '' : line.slice(colon + 1)
    if (value.startsWith(' ')) value = value.slice(1)
    if (field === 'event') {
      eventName = value
    } else if (field === 'data') {
      dataLines.push(value)
    }
  }

  const consumeLines = () => {
    let newline = buffer.indexOf('\n')
    while (newline !== -1) {
      processLine(buffer.slice(0, newline))
      buffer = buffer.slice(newline + 1)
      newline = buffer.indexOf('\n')
    }
  }

  try {
    while (true) {
      const { done, value } = await reader.read()
      if (done) {
        buffer += decoder.decode()
        consumeLines()
        return
      }
      buffer += decoder.decode(value, { stream: true })
      consumeLines()
    }
  } finally {
    reader.releaseLock()
  }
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
