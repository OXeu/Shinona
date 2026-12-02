export const severityLabels = {
  info: 'notifications.severityInfo',
  warn: 'notifications.severityWarn',
  urgent: 'notifications.severityUrgent',
} as const

export const channelKindLabels = {
  webhook: 'notifications.kindWebhook',
  feishu: 'notifications.kindFeishu',
  telegram: 'notifications.kindTelegram',
  slack: 'notifications.kindSlack',
  discord: 'notifications.kindDiscord',
} as const
