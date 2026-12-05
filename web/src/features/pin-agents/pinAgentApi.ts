import { apiJSON } from '../../shared/http'
import type { Project } from '../sessions/sessionModels'

export interface PinAgent {
  id: string
  sessionId: string
  projectId: string | null
  name: string
  description: string
  systemPrompt: string
  model: string
  thinking: string
  enabledTools: string[]
  enabledPlugins: string[]
  mcpServers: string[]
  cardUrl: string
  a2aEndpointUrl: string
  active: boolean
  unread: boolean
  turnCount: number
  createdAt: string
  updatedAt: string
}

type AgentSettings = Pick<PinAgent,
  'name' | 'description' | 'systemPrompt' | 'model' | 'thinking' | 'enabledTools' | 'enabledPlugins' | 'mcpServers'
> & { projectId: string }

export type PinAgentPatch = Partial<AgentSettings>
export type PinAgentDraft = PinAgentPatch & Pick<AgentSettings, 'name'> & {
  createProject?: boolean
  projectName?: string
}

export interface A2APeer {
  id: string
  name: string
  description: string
  cardUrl: string
  endpoint: string
  hasAuthToken: boolean
  enabled: boolean
  lastError: string
  createdAt: string
  updatedAt: string
}

export interface A2ATarget {
  kind: 'agent' | 'peer'
  id: string
  name: string
  description: string
  cardUrl: string
  endpoint: string
  enabled: boolean
}

export interface PinWebhook {
  id: string
  pinAgentId: string
  name: string
  secretMode: 'none' | 'bearer' | 'hmac'
  timeoutSeconds: number
  expiresAt: string | null
  maxCalls: number
  callCount: number
  lastTriggeredAt: string | null
  createdAt: string
  updatedAt: string
}

type WebhookPatch = Partial<Pick<PinWebhook, 'name' | 'timeoutSeconds' | 'maxCalls'>>
type WebhookDraft = WebhookPatch & Pick<PinWebhook, 'name'> & Partial<Pick<PinWebhook, 'secretMode'>>

type WebhookDates = Pick<PinWebhook, 'expiresAt' | 'lastTriggeredAt'>
type WebhookResponse = Omit<PinWebhook, keyof WebhookDates> & Partial<WebhookDates>

interface IssuedWebhook {
  webhook: WebhookResponse
  url: string
  secret?: string
}

function normalizeWebhook(hook: WebhookResponse): PinWebhook {
  return { ...hook, expiresAt: hook.expiresAt ?? null, lastTriggeredAt: hook.lastTriggeredAt ?? null }
}

function normalizeWebhookResult<T extends { webhook: WebhookResponse }>(result: T) {
  return { ...result, webhook: normalizeWebhook(result.webhook) }
}

type PeerPatch = Partial<Pick<A2APeer, 'name' | 'enabled'> & { authToken: string; refresh: boolean }>

const agents = '/pin-agents'
const peers = '/a2a/peers'
const agent = (id: string) => agents + '/' + encodeURIComponent(id)
const peer = (id: string) => peers + '/' + encodeURIComponent(id)
const webhooks = (id: string) => agent(id) + '/webhooks'
const webhook = (id: string, hookId: string) => webhooks(id) + '/' + encodeURIComponent(hookId)

export const pinAgentApi = {
  list: (signal: AbortSignal) =>
    apiJSON<{ pinAgents: PinAgent[] }>(agents, 'GET', signal),
  create: (body: PinAgentDraft, signal: AbortSignal) =>
    apiJSON<{ pinAgent: PinAgent; a2aToken: string; project?: Project }>(agents, 'POST', signal, body),
  get: (id: string, signal: AbortSignal) =>
    apiJSON<{ pinAgent: PinAgent }>(agent(id), 'GET', signal),
  update: (id: string, body: PinAgentPatch, signal: AbortSignal) =>
    apiJSON<{ pinAgent: PinAgent }>(agent(id), 'PATCH', signal, body),
  remove: (id: string, signal: AbortSignal) =>
    apiJSON<void>(agent(id), 'DELETE', signal),
  rotateA2AToken: (id: string, signal: AbortSignal) =>
    apiJSON<{ a2aToken: string; cardUrl: string; endpointUrl: string }>(agent(id) + '/a2a/rotate-token', 'POST', signal),
  listPeers: (signal: AbortSignal) =>
    apiJSON<{ peers: A2APeer[] }>(peers, 'GET', signal),
  addPeer: (body: { cardUrl: string; authToken?: string; name?: string }, signal: AbortSignal) =>
    apiJSON<{ peer: A2APeer }>(peers, 'POST', signal, body),
  updatePeer: (id: string, body: PeerPatch, signal: AbortSignal) =>
    apiJSON<{ peer: A2APeer }>(peer(id), 'PATCH', signal, body),
  removePeer: (id: string, signal: AbortSignal) =>
    apiJSON<void>(peer(id), 'DELETE', signal),
  listTargets: (id: string, signal: AbortSignal) =>
    apiJSON<{ targets: A2ATarget[] }>(agent(id) + '/a2a/targets', 'GET', signal),
  setTarget: (id: string, targetId: string, enabled: boolean, signal?: AbortSignal) =>
    apiJSON<{ targets: A2ATarget[] }>(agent(id) + '/a2a/targets/' + encodeURIComponent(targetId), 'PUT', signal, { enabled }),
  listWebhooks: (id: string, signal: AbortSignal) =>
    apiJSON<{ webhooks: WebhookResponse[] }>(webhooks(id), 'GET', signal)
      .then(({ webhooks }) => ({ webhooks: webhooks.map(normalizeWebhook) })),
  createWebhook: (id: string, body: WebhookDraft, signal: AbortSignal) =>
    apiJSON<IssuedWebhook>(webhooks(id), 'POST', signal, body).then(normalizeWebhookResult),
  updateWebhook: (id: string, hookId: string, body: WebhookPatch, signal: AbortSignal) =>
    apiJSON<{ webhook: WebhookResponse }>(webhook(id, hookId), 'PATCH', signal, body).then(normalizeWebhookResult),
  rotateWebhook: (id: string, hookId: string, signal: AbortSignal) =>
    apiJSON<IssuedWebhook>(webhook(id, hookId) + '/rotate', 'POST', signal).then(normalizeWebhookResult),
  removeWebhook: (id: string, hookId: string, signal: AbortSignal) =>
    apiJSON<void>(webhook(id, hookId), 'DELETE', signal),
} as const
