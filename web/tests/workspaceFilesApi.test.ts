import { afterEach, expect, it, vi } from 'vite-plus/test'

import {
  createWorkspaceDirectory, deleteWorkspacePath, fetchWorkspaceRawText, saveWorkspaceFile,
  uploadWorkspaceFile, workspaceArchiveUrl, workspaceRawUrl,
} from '../src/features/workspace/workspaceApi'

afterEach(() => vi.unstubAllGlobals())

it('uses the exact workspace file endpoints, bodies, response envelopes and abort signals', async () => {
  const request = vi.fn<(url: string, init: RequestInit) => Promise<Response>>()
  vi.stubGlobal('fetch', request)
  const { signal } = new AbortController()
  const sessionId = 'team/session'
  const path = 'reports/预算 #1.md'
  const encoded = 'reports%2F%E9%A2%84%E7%AE%97+%231.md'
  const base = '/api/v1/sessions/team%2Fsession/workspace'
  const folder = 'reports/new'
  const file = new File(['archive content'], 'upload.tar.gz')
  request.mockResolvedValueOnce(Response.json({ path }))
    .mockResolvedValueOnce(Response.json({ paths: [path] }, { status: 201 }))
    .mockResolvedValueOnce(Response.json({ paths: [file.name] }, { status: 201 }))
    .mockResolvedValueOnce(Response.json({ path: folder }, { status: 201 }))
    .mockResolvedValueOnce(new Response(null, { status: 204 }))
    .mockResolvedValueOnce(new Response('报告\n'))

  await expect(saveWorkspaceFile(sessionId, path, '报告\n', signal)).resolves.toEqual({ path })
  await expect(uploadWorkspaceFile(sessionId, '.', file, true, signal)).resolves.toEqual({ paths: [path] })
  await expect(uploadWorkspaceFile(sessionId, 'reports', file, false, signal)).resolves.toEqual({ paths: [file.name] })
  await expect(createWorkspaceDirectory(sessionId, folder, signal)).resolves.toEqual({ path: folder })
  await expect(deleteWorkspacePath(sessionId, path, signal)).resolves.toBeUndefined()
  await expect(fetchWorkspaceRawText(sessionId, path, signal)).resolves.toEqual({ text: '报告\n', truncated: false })

  expect(request.mock.calls.map(([url, init]) => [url, init.method, init.signal])).toEqual([
    [base + '/file', 'PUT', signal],
    [base + '/upload', 'POST', signal],
    [base + '/upload', 'POST', signal],
    [base + '/mkdir', 'POST', signal],
    [base + '/file?path=' + encoded, 'DELETE', signal],
    [base + '/raw?path=' + encoded, 'GET', signal],
  ])
  expect(request.mock.calls[0]?.[1].body).toBe(JSON.stringify({ path, content: '报告\n' }))
  expect(request.mock.calls[3]?.[1].body).toBe(JSON.stringify({ path: folder }))
  for (const [index, dir, extract] of [[1, '.', 'true'], [2, 'reports', 'false']] as const) {
    const options = request.mock.calls[index]?.[1]
    const form = options?.body as FormData
    expect([...form.keys()]).toEqual(['dir', 'extract', 'file'])
    expect(form.get('dir')).toBe(dir)
    expect(form.get('extract')).toBe(extract)
    expect(form.get('file')).toBe(file)
    expect(options?.headers).toBeUndefined()
  }
  expect(workspaceRawUrl(sessionId, path)).toBe(base + '/raw?path=' + encoded)
  expect(workspaceRawUrl(sessionId, path, true)).toBe(base + '/raw?path=' + encoded + '&download=1')
  expect(workspaceArchiveUrl(sessionId, '.')).toBe(base + '/archive?path=.')
})

it('preserves coded upload failures for localized feedback', async () => {
  vi.stubGlobal('fetch', vi.fn(async () => Response.json({ message: 'invalid' }, {
    status: 400,
    headers: { 'X-Shinona-Error-Code': 'INVALID_ARCHIVE' },
  })))
  await expect(uploadWorkspaceFile('s', '.', new File([], 'empty.zip'), true)).rejects.toMatchObject({
    status: 400, code: 'INVALID_ARCHIVE',
  })
})
