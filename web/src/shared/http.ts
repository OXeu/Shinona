export class HttpError extends Error {
  constructor(readonly status: number, message: string, readonly code?: string) {
    super(message)
  }
}

/**
 * Run an HTTP operation through the response body read with a caller signal and a deadline.
 * If the deadline aborts the request, report its TimeoutError even if the body read rejects with AbortError.
 */
export async function withRequestTimeout<T>(
  milliseconds: number, signal: AbortSignal | undefined, run: (signal: AbortSignal) => Promise<T>,
): Promise<T> {
  signal?.throwIfAborted()
  const controller = new AbortController()
  const requestSignal = signal && typeof AbortSignal.any === 'function'
    ? AbortSignal.any([signal, controller.signal])
    : controller.signal
  const fallbackParent = requestSignal === controller.signal ? signal : undefined
  const forwardAbort = () => controller.abort(fallbackParent?.reason)

  // Own the timer so fast requests can cancel it before the deadline.
  let deadlineReason: DOMException | undefined
  const timer = setTimeout(() => {
    deadlineReason = new DOMException('The operation timed out.', 'TimeoutError')
    controller.abort(deadlineReason)
  }, milliseconds)
  function cleanup() {
    clearTimeout(timer)
    fallbackParent?.removeEventListener('abort', forwardAbort)
    requestSignal.removeEventListener('abort', cleanup)
  }
  fallbackParent?.addEventListener('abort', forwardAbort, { once: true })
  requestSignal.addEventListener('abort', cleanup, { once: true })
  try {
    return await run(requestSignal)
  } catch (error) {
    if (deadlineReason && requestSignal.reason === deadlineReason) throw deadlineReason
    throw error
  } finally {
    cleanup()
  }
}

export async function request(
  path: string, body?: unknown, signal?: AbortSignal, method = body === undefined ? 'GET' : 'POST', cache?: RequestCache,
): Promise<Response> {
  return checkedFetch(path, {
    method,
    cache,
    headers: body === undefined ? undefined : { 'Content-Type': 'application/json' },
    body: body === undefined ? undefined : JSON.stringify(body),
    signal,
  })
}

export async function requestBinary(
  path: string, contentType: string, body: Uint8Array<ArrayBuffer>, signal?: AbortSignal,
  method = 'POST', extraHeaders?: HeadersInit,
): Promise<Response> {
  const headers = new Headers(extraHeaders)
  headers.set('Content-Type', contentType)
  return checkedFetch(path, {
    method,
    headers,
    body,
    signal,
  })
}

export async function apiForm<T>(path: string, body: FormData, signal?: AbortSignal): Promise<T> {
  const response = await checkedFetch('/api/v1' + path, { method: 'POST', body, signal })
  return await response.json() as T
}

export function requestConditional(path: string, etag: string | undefined, signal: AbortSignal, headers: HeadersInit): Promise<Response> {
  const requestHeaders = new Headers(headers)
  if (etag) requestHeaders.set('If-None-Match', etag)
  return checkedFetch(path, {
    cache: 'no-store',
    headers: requestHeaders,
    signal,
  }, true)
}

async function checkedFetch(path: string, options: RequestInit, conditional = false): Promise<Response> {
  const response = await fetch(path, options)
  if (!response.ok && !(conditional && response.status === 304)) {
    const code = response.headers.get('X-Shinona-Error-Code') ?? undefined
    let message = (await response.text()).trim()
    if (response.headers.get('Content-Type')?.startsWith('application/json')) {
      try {
        message = (JSON.parse(message) as { message?: string }).message ?? message
      } catch {
        // The proxy can return a non-JSON error response.
      }
    }
    throw new HttpError(response.status, message || 'Request failed.', code)
  }

  return response
}

export async function requestJSON<T>(
  path: string, body?: unknown, signal?: AbortSignal, method?: string, cache?: RequestCache,
): Promise<T> {
  const response = await request(path, body, signal, method, cache)
  if (response.status === 204) return undefined as T
  return await response.json() as T
}

export function apiJSON<T>(path: string, method: string, signal?: AbortSignal, body?: unknown): Promise<T> {
  return requestJSON<T>('/api/v1' + path, body, signal, method)
}
