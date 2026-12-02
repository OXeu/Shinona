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
  email_resend: 'notifications.kindResendEmail',
  email_smtp: 'notifications.kindSmtpEmail',
} as const
