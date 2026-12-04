import { afterEach, expect, it, vi } from 'vite-plus/test'

import { parseChatOpsIds } from '../src/features/pin-agents/chatOpsForm'
import { pinAgentChatOpsApi } from '../src/features/pin-agents/pinAgentChatOpsApi'

afterEach(() => vi.unstubAllGlobals())

it('uses the ChatOps collection, item and rotate routes with the correct envelopes', async () => {
  const request = vi.fn<(url: string, init: RequestInit) => Promise<Response>>()
  vi.stubGlobal('fetch', request)
  const { signal } = new AbortController()
  const draft = {
    name: 'Team bot', provider: 'telegram' as const, transportMode: 'long_poll' as const, botToken: 'example',
    allowedUsers: ['123'], allowedChats: ['-42'], adminUsers: ['123'], permissionOverride: 'READ_ONLY' as const, enabled: true,
  }
  const patch = { allowedChats: [], clearSigningSecret: true }
  const channel = { id: 'bridge/id', name: draft.name, hasBotToken: true }
  const list = { channels: [channel], longPollEnabled: true }
  const issued = { channel, callbackUrl: 'https://example.test/first' }
  const updated = { channel: { ...channel, allowedChats: [] } }
  const rotated = { channel, callbackUrl: 'https://example.test/next' }
  for (const body of [list, issued, updated, rotated]) request.mockResolvedValueOnce(Response.json(body))
  request.mockResolvedValueOnce(new Response(null, { status: 204 }))

  const agentId = 'agent/id'
  const collectionPath = '/api/v1/pin-agents/agent%2Fid/chatops'
  const itemPath = collectionPath + '/bridge%2Fid'
  expect(await pinAgentChatOpsApi.list(agentId, signal)).toEqual(list)
  expect(await pinAgentChatOpsApi.create(agentId, draft, signal)).toEqual(issued)
  expect(await pinAgentChatOpsApi.update(agentId, channel.id, patch, signal)).toEqual(updated)
  expect(await pinAgentChatOpsApi.rotate(agentId, channel.id, signal)).toEqual(rotated)
  expect(await pinAgentChatOpsApi.remove(agentId, channel.id, signal)).toBeUndefined()
  expect(request.mock.calls.map(([url, init]) => [url, init.method, init.body])).toEqual([
    [collectionPath, 'GET', undefined],
    [collectionPath, 'POST', JSON.stringify(draft)],
    [itemPath, 'PATCH', JSON.stringify(patch)],
    [itemPath + '/rotate', 'POST', undefined],
    [itemPath, 'DELETE', undefined],
  ])
  expect(request.mock.calls.every(([, options]) => options.signal === signal)).toBe(true)
})

it('trims and deduplicates comma-separated and multiline allowlists without altering IDs', () => {
  expect(parseChatOpsIds('  OU_140,\r\n-100123\n OU_140 ,\r\n 0004,,ou_140 ')).toEqual([
    'OU_140', '-100123', '0004', 'ou_140',
  ])
  expect(parseChatOpsIds(' ,\r\n\t ')).toEqual([])
})
