import { afterEach, expect, it, vi } from 'vite-plus/test'

import { applySnapshotToProject, createProjectSnapshot, deleteSnapshot, listSnapshots } from '../src/features/settings/snapshotApi'
import { HttpError } from '../src/shared/http'

afterEach(() => vi.unstubAllGlobals())

it('lists account snapshots and creates, applies and deletes them using the REST contract', async () => {
  const request = vi.fn<(url: string, init: RequestInit) => Promise<Response>>()
  vi.stubGlobal('fetch', request)
  const { signal } = new AbortController()
  const input = { name: 'Development', description: 'Toolchain and dependencies' }
  const snapshot = {
    ...input, id: 'snapshot/one', projectId: '', ownerId: 'owner', provider: 'ssh', templateRef: 'image:one',
    sourceSandboxId: 'sandbox', sizeBytes: 1024, createdAt: '2026-12-02T08:00:00Z',
  }
  const second = { ...snapshot, id: 'snapshot/two', projectId: 'team/project', description: '' }
  request.mockResolvedValueOnce(Response.json({ snapshots: [snapshot] }))
    .mockResolvedValueOnce(Response.json({ snapshot }, { status: 201 }))
    .mockResolvedValueOnce(Response.json({ snapshot: second }, { status: 201 }))
    .mockResolvedValueOnce(new Response(null, { status: 204 }))
    .mockResolvedValueOnce(new Response(null, { status: 204 }))
    .mockResolvedValueOnce(new Response(null, { status: 204 }))

  await expect(listSnapshots(signal)).resolves.toEqual({ snapshots: [snapshot] })
  await expect(createProjectSnapshot('', input, signal)).resolves.toEqual({ snapshot })
  await expect(createProjectSnapshot('team/project', { name: input.name }, signal)).resolves.toEqual({ snapshot: second })
  await expect(applySnapshotToProject(null, snapshot.id, signal)).resolves.toBeUndefined()
  await expect(applySnapshotToProject(second.projectId, second.id, signal)).resolves.toBeUndefined()
  await expect(deleteSnapshot(snapshot.id, signal)).resolves.toBeUndefined()
  expect(request.mock.calls.map(([url, init]) => [url, init.method, init.body])).toEqual([
    ['/api/v1/snapshots', 'GET', undefined],
    ['/api/v1/projects/default/snapshots', 'POST', JSON.stringify(input)],
    ['/api/v1/projects/team%2Fproject/snapshots', 'POST', JSON.stringify({ name: input.name })],
    ['/api/v1/projects/default/snapshots/snapshot%2Fone/apply', 'POST', undefined],
    ['/api/v1/projects/team%2Fproject/snapshots/snapshot%2Ftwo/apply', 'POST', undefined],
    ['/api/v1/snapshots/snapshot%2Fone', 'DELETE', undefined],
  ])
  expect(request.mock.calls.every(([, options]) => options.signal === signal)).toBe(true)
})

it('preserves a coded snapshot error for localization', async () => {
  vi.stubGlobal('fetch', vi.fn(async () => Response.json({ message: 'quota reached' }, {
    status: 409,
    headers: { 'X-Shinona-Error-Code': 'SNAPSHOT_QUOTA' },
  })))
  const result = createProjectSnapshot(null, { name: 'Development' })
  await expect(result).rejects.toBeInstanceOf(HttpError)
  await expect(result).rejects.toMatchObject({ status: 409, code: 'SNAPSHOT_QUOTA' })
})
