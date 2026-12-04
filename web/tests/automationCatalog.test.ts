import { expect, it } from 'vite-plus/test'

import en from '../src/shared/i18n/locales/en_US.json'
import zhCN from '../src/shared/i18n/locales/zh_CN.json'
import zhHK from '../src/shared/i18n/locales/zh_HK.json'
import { channelKindLabels, severityLabels } from '../src/features/notifications/presentation'
import { cronPresets } from '../src/features/pin-agents/scheduleForm'

it('includes localized automation controls, presets, statuses and variable labels', () => {
  const keys = [
    ...Object.values(channelKindLabels), ...Object.values(severityLabels), ...cronPresets.map(({ key }) => key),
    'composer.pluginSchedule', 'composer.pluginNotify', 'systemMessage.badgeSchedule',
    'notifications.unreadCount', 'notifications.lastSent', 'notifications.deleteConfirm', 'notifications.markAllRead',
    'schedules.historyFor', 'schedules.cronSummary', 'schedules.nextRun', 'schedules.runResult', 'schedules.statusSilenced',
  ] satisfies Array<keyof typeof en>
  const placeholders = (message: string) => message.match(/\{\w+\}/gu)?.sort() ?? []
  for (const key of keys) {
    for (const catalog of [en, zhCN, zhHK]) {
      expect(catalog[key].trim(), key).not.toBe('')
      expect(placeholders(catalog[key]), key).toEqual(placeholders(en[key]))
    }
  }
})
