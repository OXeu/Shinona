import { apiJSON } from '../../shared/http'

export interface WebPushSubscription {
  id: string
  ownerId: string
  endpoint: string
  userAgent: string
  lastUsedAt?: string
  createdAt: string
  updatedAt: string
}

export interface WebPushStatus {
  enabled: boolean
  publicKey: string
  subscriptions: WebPushSubscription[]
}

export interface WebPushSubscriptionInput {
  endpoint: string
  p256dh: string
  auth: string
  userAgent?: string
}

const base = '/notifications/web-push'
const subscriptions = base + '/subscriptions'

export const webPushApi = {
  status: (signal: AbortSignal) =>
    apiJSON<WebPushStatus>(base, 'GET', signal),
  subscribe: (body: WebPushSubscriptionInput, signal: AbortSignal) =>
    apiJSON<{ subscription: WebPushSubscription }>(subscriptions, 'POST', signal, body),
  unsubscribe: (endpoint: string, signal: AbortSignal) =>
    apiJSON<void>(base + '/unsubscribe', 'POST', signal, { endpoint }),
  remove: (id: string, signal: AbortSignal) =>
    apiJSON<void>(subscriptions + '/' + encodeURIComponent(id), 'DELETE', signal),
  test: (signal: AbortSignal) =>
    apiJSON<void>(base + '/test', 'POST', signal),
} as const
