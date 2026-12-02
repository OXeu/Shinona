import { t } from '../../shared/i18n'
import type { MessageKey } from '../../shared/i18n'
import { formatTime } from '../../shared/time'
import type { PinAgentSchedule, PinAgentScheduleRun } from './pinAgentScheduleApi'

type StatusPresentation = { label: MessageKey; tone: string }

const statuses: Readonly<Partial<Record<string, StatusPresentation>>> = {
  queued: { label: 'schedules.statusQueued', tone: 'info' },
  skipped: { label: 'schedules.statusSkipped', tone: 'warning' },
  succeeded: { label: 'schedules.statusSucceeded', tone: 'success' },
  failed: { label: 'schedules.statusFailed', tone: 'danger' },
  silenced: { label: 'schedules.statusSilenced', tone: 'muted' },
} satisfies Record<PinAgentScheduleRun['status'], StatusPresentation>

function statusPresentation(status: string) {
  return Object.hasOwn(statuses, status) ? statuses[status] : undefined
}

export function scheduleStatusTone(status: string) {
  return statusPresentation(status)?.tone ?? 'muted'
}

export function scheduleStatus(status: string) {
  const label = statusPresentation(status)?.label
  return label ? t(label) : status || t('schedules.neverRun')
}

export function scheduleSummary(schedule: PinAgentSchedule) {
  if (schedule.kind === 'cron') return t('schedules.cronSummary', { expression: schedule.cronExpr, timezone: schedule.timezone })
  if (schedule.runAt) return t('schedules.onceSummary', { time: formatTime(schedule.runAt) })
  return t('schedules.once')
}
