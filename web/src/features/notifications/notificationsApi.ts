import { apiJSON } from '../../shared/http'

type NotificationSeverity = 'info' | 'warn' | 'urgent'
type NotificationChannelKind = 'webhook' | 'feishu' | 'telegram' | 'slack' | 'discord' | 'email_resend' | 'email_smtp'

export interface NotificationChannel {
  id: string
  ownerId: string
  name: string
  kind: NotificationChannelKind
  endpoint: string
  hasSecret: boolean
  target: string
  enabled: boolean
  lastError: string
  lastSentAt?: string
  createdAt: string
  updatedAt: string
}

export interface AppNotification {
  id: string
  ownerId: string
  pinAgentId?: string
  sessionId?: string
  scheduleId?: string
  scheduleRunId?: string
  severity: NotificationSeverity
  title: string
  body: string
  source: string
  channels: string[]
  deliveryStatus: string
  silenced: boolean
  readAt?: string
  createdAt: string
}

export interface NotificationPreferences {
  ownerId: string
  quietHoursEnabled: boolean
  quietStart: string
  quietEnd: string
  timezone: string
  minExternalSeverity: NotificationSeverity
  updatedAt: string
}

export type NotificationPreferencesInput = Omit<NotificationPreferences, 'ownerId' | 'updatedAt'>

export type NotificationChannelInput = Pick<NotificationChannel, 'name' | 'kind'>
  & Partial<Pick<NotificationChannel, 'endpoint' | 'target' | 'enabled'>>
  & { secret?: string }

type ChannelPatch = Partial<NotificationChannelInput> & { clearSecret?: boolean }
type ChannelResult = { channel: NotificationChannel }
type PreferencesResult = { preferences: NotificationPreferences }

const base = '/notifications'
const channels = base + '/channels'
const preferences = base + '/preferences'
const channel = (id: string) => channels + '/' + encodeURIComponent(id)
const notification = (id: string) => base + '/' + encodeURIComponent(id)

export const notificationsApi = {
  listChannels: (signal: AbortSignal) =>
    apiJSON<{ channels: NotificationChannel[] }>(channels, 'GET', signal),
  createChannel: (body: NotificationChannelInput, signal: AbortSignal) =>
    apiJSON<ChannelResult>(channels, 'POST', signal, body),
  updateChannel: (id: string, body: ChannelPatch, signal: AbortSignal) =>
    apiJSON<ChannelResult>(channel(id), 'PUT', signal, body),
  deleteChannel: (id: string, signal: AbortSignal) =>
    apiJSON<void>(channel(id), 'DELETE', signal),
  testChannel: (id: string, signal: AbortSignal) =>
    apiJSON<ChannelResult>(channel(id) + '/test', 'POST', signal),
  getPreferences: (signal: AbortSignal) =>
    apiJSON<PreferencesResult>(preferences, 'GET', signal),
  updatePreferences: (body: NotificationPreferencesInput, signal: AbortSignal) =>
    apiJSON<PreferencesResult>(preferences, 'PUT', signal, body),
  list: (unread: boolean, signal: AbortSignal) =>
    apiJSON<{ notifications: AppNotification[]; unreadCount: number }>(`${base}?unread=${unread}&limit=50`, 'GET', signal),
  markRead: (id: string, signal: AbortSignal) =>
    apiJSON<void>(notification(id) + '/read', 'POST', signal),
  markAllRead: (signal: AbortSignal) =>
    apiJSON<void>(base + '/read-all', 'POST', signal),
  remove: (id: string, signal: AbortSignal) =>
    apiJSON<void>(notification(id), 'DELETE', signal),
} as const
