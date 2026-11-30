import { HttpError, request } from './http'

const peekDelays = [100, 200, 400, 800, 1_500, 3_000]

interface SandboxPeekOptions {
  delays?: readonly number[]
  sleep?: (delay: number, signal?: AbortSignal) => Promise<void>
  maxRestarts?: number
}

function waitForPeek(delay: number, signal?: AbortSignal): Promise<void> {
  return new Promise((resolve, reject) => {
    signal?.throwIfAborted()
    const timer = setTimeout(() => {
      signal?.removeEventListener('abort', abort)
      resolve()
    }, delay)
    function abort() {
      clearTimeout(timer)
      reject(signal?.reason)
    }
    signal?.addEventListener('abort', abort, { once: true })
  })
}

async function readPeekId(response: Response): Promise<string> {
  const pending = await response.json().catch((error: unknown) => {
    if (!(error instanceof SyntaxError)) throw error
  }) as { peekId?: unknown } | null | undefined
  if (typeof pending?.peekId !== 'string' || !pending.peekId.trim()) {
    throw new HttpError(202, 'Invalid sandbox peek response.')
  }
  return pending.peekId
}

export async function apiPeekJSON<T>(
  path: string, method: string, signal?: AbortSignal, body?: unknown, options: SandboxPeekOptions = {},
): Promise<T> {
  const { delays = peekDelays, sleep = waitForPeek, maxRestarts = 3 } = options
  const lastDelay = delays.at(-1) ?? 3_000
  for (let restarts = 0; ; restarts++) {
    signal?.throwIfAborted()
    let response = await request('/api/v1' + path, body, signal, method)
    let delayIndex = 0
    while (true) {
      if (response.status === 204) return undefined as T
      if (response.status !== 202) return await response.json() as T

      const peekId = await readPeekId(response)
      await sleep(delays[delayIndex] ?? lastDelay, signal)
      signal?.throwIfAborted()
      if (delayIndex < delays.length) delayIndex++
      const peekPath = '/api/v1/sandbox/peek/' + encodeURIComponent(peekId)
      try {
        response = await request(peekPath, undefined, signal, 'GET', 'no-store')
      } catch (error) {
        if (!(error instanceof HttpError) || error.status !== 404 || error.code !== 'PEEK_NOT_FOUND' || restarts >= maxRestarts) {
          throw error
        }
        await sleep(delays[delayIndex] ?? lastDelay, signal)
        break
      }
    }
  }
}
