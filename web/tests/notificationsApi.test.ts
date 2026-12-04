import { afterEach, expect, it, vi } from 'vite-plus/test'

import { notificationsApi } from '../src/features/notifications/notificationsApi'
import { pinAgentScheduleApi } from '../src/features/pin-agents/pinAgentScheduleApi'
import { HttpError } from '../src/shared/http'

afterEach(() => vi.unstubAllGlobals())

it('uses the exact notification paths, methods, bodies and response envelopes', async () => {
  const request = vi.fn<(url: string, init: RequestInit) => Promise<Response>>()
  vi.stubGlobal('fetch', request)
  const { signal } = new AbortController()
  const draft = { name: 'Team', kind: 'slack' as const, endpoint: 'https://example.test/notify', secret: 'example' }
  const preferences = {
    quietHoursEnabled: true, quietStart: '22:00', quietEnd: '08:00', timezone: 'Asia/Hong_Kong', minExternalSeverity: 'warn' as const,
  }
  const responses = [
    { channels: [] },
    { channel: { id: 'a/b', hasSecret: true } },
    { channel: { id: 'a/b', hasSecret: false } },
    undefined,
    { channel: { id: 'a/b', lastSentAt: '2026-12-01T10:00:00Z' } },
    { preferences },
    { preferences },
    { notifications: [], unreadCount: 2 },
    { notifications: [], unreadCount: 2 },
    undefined,
    undefined,
    undefined,
  ]
  for (const response of responses) {
    request.mockResolvedValueOnce(response ? Response.json(response) : new Response(null, { status: 204 }))
  }

  expect(await notificationsApi.listChannels(signal)).toEqual(responses[0])
  expect(await notificationsApi.createChannel(draft, signal)).toEqual(responses[1])
  expect(await notificationsApi.updateChannel('a/b', { clearSecret: true }, signal)).toEqual(responses[2])
  expect(await notificationsApi.deleteChannel('a/b', signal)).toBeUndefined()
  expect(await notificationsApi.testChannel('a/b', signal)).toEqual(responses[4])
  expect(await notificationsApi.getPreferences(signal)).toEqual(responses[5])
  expect(await notificationsApi.updatePreferences(preferences, signal)).toEqual(responses[6])
  expect(await notificationsApi.list(false, signal)).toEqual(responses[7])
  expect(await notificationsApi.list(true, signal)).toEqual(responses[8])
  expect(await notificationsApi.markRead('note/1', signal)).toBeUndefined()
  expect(await notificationsApi.markAllRead(signal)).toBeUndefined()
  expect(await notificationsApi.remove('note/1', signal)).toBeUndefined()

  expect(request.mock.calls.map(([url, init]) => [url, init.method, init.body])).toEqual([
    ['/api/v1/notifications/channels', 'GET', undefined],
    ['/api/v1/notifications/channels', 'POST', JSON.stringify(draft)],
    ['/api/v1/notifications/channels/a%2Fb', 'PUT', JSON.stringify({ clearSecret: true })],
    ['/api/v1/notifications/channels/a%2Fb', 'DELETE', undefined],
    ['/api/v1/notifications/channels/a%2Fb/test', 'POST', undefined],
    ['/api/v1/notifications/preferences', 'GET', undefined],
    ['/api/v1/notifications/preferences', 'PUT', JSON.stringify(preferences)],
    ['/api/v1/notifications?unread=false&limit=50', 'GET', undefined],
    ['/api/v1/notifications?unread=true&limit=50', 'GET', undefined],
    ['/api/v1/notifications/note%2F1/read', 'POST', undefined],
    ['/api/v1/notifications/read-all', 'POST', undefined],
    ['/api/v1/notifications/note%2F1', 'DELETE', undefined],
  ])
  expect(request.mock.calls.every(([, options]) => options.signal === signal)).toBe(true)
})

it('preserves coded HTTP errors for localization', async () => {
  vi.stubGlobal('fetch', vi.fn(async () => Response.json({ message: 'invalid' }, {
    status: 400,
    headers: { 'X-Shinona-Error-Code': 'PIN_AGENT_INVALID' },
  })))
  const result = notificationsApi.testChannel('channel', new AbortController().signal)
  await expect(result).rejects.toBeInstanceOf(HttpError)
  await expect(result).rejects.toMatchObject({ status: 400, code: 'PIN_AGENT_INVALID' })
})

it('scopes every schedule request to the Pin Agent and encodes both IDs', async () => {
  const request = vi.fn(async (_url: string, init: RequestInit) =>
    init.method === 'DELETE' ? new Response(null, { status: 204 }) : Response.json({}))
  vi.stubGlobal('fetch', request)
  const { signal } = new AbortController()
  const id = 'agent/id'
  const scheduleId = 'plan/id'
  const draft = { name: 'Review', prompt: 'Summarize updates', kind: 'once' as const, delaySeconds: 100 }
  await pinAgentScheduleApi.list(id, signal)
  await pinAgentScheduleApi.create(id, draft, signal)
  await pinAgentScheduleApi.update(id, scheduleId, { maxRuns: 1 }, signal)
  await pinAgentScheduleApi.toggle(id, scheduleId, false, signal)
  await pinAgentScheduleApi.run(id, scheduleId, signal)
  await pinAgentScheduleApi.runs(id, scheduleId, signal)
  await pinAgentScheduleApi.remove(id, scheduleId, signal)

  const list = '/api/v1/pin-agents/agent%2Fid/schedules'
  const item = list + '/plan%2Fid'
  expect(request.mock.calls.map(([url, init]) => [url, init.method, init.body])).toEqual([
    [list, 'GET', undefined],
    [list, 'POST', JSON.stringify(draft)],
    [item, 'PATCH', JSON.stringify({ maxRuns: 1 })],
    [item + '/toggle', 'POST', JSON.stringify({ enabled: false })],
    [item + '/run', 'POST', undefined],
    [item + '/runs?limit=50', 'GET', undefined],
    [item, 'DELETE', undefined],
  ])
})
