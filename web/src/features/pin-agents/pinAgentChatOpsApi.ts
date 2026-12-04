import { apiJSON } from '../../shared/http'

export interface ChatOpsChannel {
  id: string
  ownerId: string
  pinAgentId: string
  name: string
  provider: 'telegram' | 'feishu' | 'slack'
  transportMode: 'webhook' | 'long_poll'
  hasBotToken: boolean
  hasSigningSecret: boolean
  appId: string
  allowedUsers: string[]
  allowedChats: string[]
  adminUsers: string[]
  permissionOverride: 'READ_ONLY' | 'WORKSPACE'
  enabled: boolean
  pollOffset: number
  lastError: string
  lastMessageAt?: string
  createdAt: string
  updatedAt: string
}

type ChatOpsInput = Pick<ChatOpsChannel, 'name' | 'provider'>
  & Partial<Pick<ChatOpsChannel, 'transportMode' | 'appId' | 'allowedUsers' | 'allowedChats' | 'adminUsers'
    | 'permissionOverride' | 'enabled'>>
  & { botToken: string; signingSecret?: string }

type ChatOpsPatch = Partial<ChatOpsInput> & { clearSigningSecret?: boolean }
type ChatOpsResult = { channel: ChatOpsChannel }
export type IssuedChatOps = ChatOpsResult & { callbackUrl: string }

const channels = (id: string) => '/pin-agents/' + encodeURIComponent(id) + '/chatops'
const channel = (id: string, channelId: string) => channels(id) + '/' + encodeURIComponent(channelId)

export const pinAgentChatOpsApi = {
  list: (id: string, signal: AbortSignal) =>
    apiJSON<{ channels: ChatOpsChannel[]; longPollEnabled: boolean }>(channels(id), 'GET', signal),
  create: (id: string, body: ChatOpsInput, signal: AbortSignal) =>
    apiJSON<IssuedChatOps>(channels(id), 'POST', signal, body),
  update: (id: string, channelId: string, body: ChatOpsPatch, signal: AbortSignal) =>
    apiJSON<ChatOpsResult>(channel(id, channelId), 'PATCH', signal, body),
  rotate: (id: string, channelId: string, signal: AbortSignal) =>
    apiJSON<IssuedChatOps>(channel(id, channelId) + '/rotate', 'POST', signal),
  remove: (id: string, channelId: string, signal: AbortSignal) =>
    apiJSON<void>(channel(id, channelId), 'DELETE', signal),
} as const
