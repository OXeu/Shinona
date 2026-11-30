export class HttpError extends Error {
  constructor(readonly status: number, message: string, readonly code?: string) {
    super(message)
  }
}

export function navigateToOAuth(raw: string) {
  const url = new URL(raw)
  if (url.protocol !== 'https:' || url.username || url.password) {
    throw new Error('Invalid OAuth destination.')
  }
  location.assign(url.href)
}

export async function request(
  path: string, body?: unknown, signal?: AbortSignal, method = body === undefined ? 'GET' : 'POST',
): Promise<Response> {
  return checkedFetch(path, {
    method,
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

export function requestConditional(path: string, etag: string | undefined, signal: AbortSignal, headers: HeadersInit): Promise<Response> {
  const requestHeaders = new Headers(headers)
  if (etag) requestHeaders.set('If-None-Match', etag)
  return checkedFetch(path, {
    cache: 'no-store',
    headers: requestHeaders,
    signal,
  }, true)
}

export function requestEventStream(path: string, signal: AbortSignal): Promise<Response> {
  return checkedFetch(path, {
    cache: 'no-store',
    headers: { Accept: 'text/event-stream' },
    signal,
  })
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

export async function requestJSON<T>(path: string, body?: unknown, signal?: AbortSignal, method?: string): Promise<T> {
  const response = await request(path, body, signal, method)
  if (response.status === 204) return undefined as T
  return await response.json() as T
}

export function apiJSON<T>(path: string, method: string, signal?: AbortSignal, body?: unknown): Promise<T> {
  return requestJSON<T>('/api/v1' + path, body, signal, method)
}
