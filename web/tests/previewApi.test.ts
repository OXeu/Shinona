import { afterEach, expect, it, vi } from 'vitest'

import { listPreviewPorts, requestPreviewAccess } from '../src/features/workspace/previewApi'
import { HttpError } from '../src/shared/http'

afterEach(() => vi.unstubAllGlobals())

it('lists ports and requests access using the session preview contract', async () => {
  const request = vi.fn<(url: string, init: RequestInit) => Promise<Response>>()
  vi.stubGlobal('fetch', request)
  const { signal } = new AbortController()
  const ports = [{ port: 5173, address: '0.0.0.0', protocol: 'tcp', process: 'node' }]
  const access = {
    mode: 'isolated_origin', url: 'https://preview.example.test/', port: 5173, expiresAt: '2026-12-03T08:00:00Z',
  }
  request.mockResolvedValueOnce(Response.json({ ports })).mockResolvedValueOnce(Response.json({ access }))

  await expect(listPreviewPorts('team/session', signal)).resolves.toEqual({ ports })
  await expect(requestPreviewAccess('team/session', 5173, signal)).resolves.toEqual({ access })
  expect(request.mock.calls.map(([url, init]) => [url, init.method, init.body, init.signal])).toEqual([
    ['/api/v1/sessions/team%2Fsession/preview/ports', 'GET', undefined, signal],
    ['/api/v1/sessions/team%2Fsession/preview/access', 'POST', JSON.stringify({ port: 5173 }), signal],
  ])
})

it('preserves the error code when the sandbox does not support preview', async () => {
  vi.stubGlobal('fetch', vi.fn(async () => Response.json({ message: 'unavailable' }, {
    status: 501,
    headers: { 'X-Shinona-Error-Code': 'PREVIEW_UNSUPPORTED' },
  })))
  const result = listPreviewPorts('session')
  await expect(result).rejects.toBeInstanceOf(HttpError)
  await expect(result).rejects.toMatchObject({ status: 501, code: 'PREVIEW_UNSUPPORTED' })
})
