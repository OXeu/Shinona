import type { t } from '../../shared/i18n'
import type { IconName } from '../../shared/ui/icons'

export interface SystemMessageData {
  kind: string
  title?: string
  reason?: string
  source?: string
  webhookId?: string
  webhookName?: string
  scheduleName?: string
  caller?: string
  callerAgentId?: string
  taskId?: string
  method?: string
  path?: string
  contentType?: string
  callCount?: number
  maxCalls?: number
}

export const SYSTEM_MESSAGE_COLLAPSE_CHARS = 420
const summaryLimit = 180

export function shouldCollapseSystemText(text: string): boolean {
  return text.trim().length > SYSTEM_MESSAGE_COLLAPSE_CHARS
}

export function collapsedSystemSummary(text: string): string {
  const firstLine = text.split(/\r\n?|\n/u).find(line => line.trim())?.trim() ?? ''
  const characters = Array.from(firstLine)
  if (characters.length <= summaryLimit) return firstLine
  return `${characters.slice(0, summaryLimit - 1).join('').trimEnd()}…`
}

export function systemMessageIcon(msg: SystemMessageData): IconName {
  switch (systemMessageTone(msg)) {
    case 'webhook': return 'webhook-line'
    case 'warning': return 'alarm-warning-line'
    case 'a2a': return 'links-line'
    case 'schedule': return 'time-line'
    case 'notice': return 'notification-3-line'
  }
}

export function systemMessageTone(msg: SystemMessageData): 'webhook' | 'warning' | 'a2a' | 'schedule' | 'notice' {
  switch (msg.kind) {
    case 'webhook': return 'webhook'
    case 'webhook-destroyed': return 'warning'
    case 'a2a': return 'a2a'
    case 'schedule': return 'schedule'
    default: return 'notice'
  }
}

export function systemMessageMetaItems(msg: SystemMessageData, translate: typeof t): string[] {
  const { callCount: count, maxCalls: max } = msg
  let calls: string | undefined
  if (count !== undefined) {
    calls = max ? translate('systemMessage.callsRatio', { count, max }) : translate('systemMessage.callsUnlimited', { count })
  }
  return [msg.method, msg.path, msg.contentType, calls, msg.callerAgentId, msg.taskId]
    .filter((item): item is string => Boolean(item))
}
