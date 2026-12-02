import type { pinAgentApi } from './pinAgentApi'

export type PinAgentAction = 'config' | 'a2a' | 'webhooks' | 'schedules' | 'chatops' | 'delete'
export type IssuedWebhook = Awaited<ReturnType<typeof pinAgentApi.createWebhook>>

export const webhookSecretLabels = {
  none: 'pinAgents.webhooks.secretModeNone',
  bearer: 'pinAgents.webhooks.secretModeBearer',
  hmac: 'pinAgents.webhooks.secretModeHmac',
} as const

export const chatOpsTransportLabels = {
  webhook: 'notifications.kindWebhook',
  long_poll: 'pinAgents.chatops.longPoll',
} as const

export const chatOpsPermissionLabels = {
  READ_ONLY: 'composer.readOnly',
  WORKSPACE: 'composer.workspaceAccess',
} as const
