import { t } from '../../shared/i18n'
import type { MessageKey } from '../../shared/i18n'
import { formatTime } from '../../shared/time'
import type { PinAgentSchedule } from './pinAgentScheduleApi'

const statuses: Readonly<Partial<Record<string, MessageKey>>> = {
  queued: 'schedules.statusQueued',
  skipped: 'schedules.statusSkipped',
  succeeded: 'schedules.statusSucceeded',
  failed: 'schedules.statusFailed',
  silenced: 'schedules.statusSilenced',
}

export function scheduleStatus(status: string) {
  const key = statuses[status]
  return key && Object.hasOwn(statuses, status) ? t(key) : status || t('schedules.neverRun')
}

export function scheduleSummary(schedule: PinAgentSchedule) {
  if (schedule.kind === 'cron') return t('schedules.cronSummary', { expression: schedule.cronExpr, timezone: schedule.timezone })
  if (schedule.runAt) return t('schedules.onceSummary', { time: formatTime(schedule.runAt) })
  return t('schedules.once')
}
