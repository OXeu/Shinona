import type { pinAgentApi } from './pinAgentApi'

export type PinAgentAction = 'config' | 'a2a' | 'webhooks' | 'schedules' | 'delete'
export type IssuedWebhook = Awaited<ReturnType<typeof pinAgentApi.createWebhook>>

export const webhookSecretLabels = {
  none: 'pinAgents.webhooks.secretModeNone',
  bearer: 'pinAgents.webhooks.secretModeBearer',
  hmac: 'pinAgents.webhooks.secretModeHmac',
} as const
