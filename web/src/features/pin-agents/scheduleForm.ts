import { isTimeZone } from '../../shared/timezone'
import type { PinAgentSchedule, ScheduleInput } from './pinAgentScheduleApi'

export const cronPresets = [
  { value: '*/15 * * * *', key: 'schedules.every15Minutes' },
  { value: '0 * * * *', key: 'schedules.hourly' },
  { value: '0 9 * * *', key: 'schedules.daily' },
  { value: '0 9 * * 1-5', key: 'schedules.weekdays' },
  { value: '0 9 * * 1', key: 'schedules.weekly' },
] as const

export function localDateTime(value?: string) {
  if (!value) return ''
  const date = new Date(value)
  if (!Number.isFinite(date.getTime())) return ''
  const local = new Date(date.getTime() - date.getTimezoneOffset() * 60_000)
  return local.toISOString().slice(0, 16)
}

export function scheduleDraft(schedule?: PinAgentSchedule) {
  const {
    name = '', prompt = '', kind = 'cron' as const, cronExpr, timezone, runAt,
    sessionMode = 'main' as const, overlapPolicy = 'skip' as const,
    timeoutSeconds = 0, maxRuns = 0, notifyMode = 'on_error' as const, notifyChannels,
  } = schedule ?? {}
  return {
    name, prompt, kind, sessionMode, overlapPolicy, notifyMode,
    cronExpr: cronExpr || cronPresets[2].value,
    timezone: timezone || Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC',
    runAt: localDateTime(runAt),
    timing: 'date',
    delaySeconds: '60',
    timeoutSeconds: String(timeoutSeconds),
    maxRuns: String(maxRuns),
    notifyChannels: [...(notifyChannels ?? [])],
  }
}

export function isScheduleInteger(value: string, minimum: number) {
  const number = Number(value)
  return String(value).trim() !== '' && Number.isSafeInteger(number) && number >= minimum
}

export function scheduleInput(draft: ReturnType<typeof scheduleDraft>, previous?: PinAgentSchedule): ScheduleInput | undefined {
  const { kind, timezone, sessionMode, overlapPolicy, notifyMode, notifyChannels } = draft
  const name = draft.name.trim()
  const prompt = draft.prompt.trim()
  if (!name || !prompt || !isTimeZone(timezone.trim())) return
  if (Array.from(name).length > 80 || Array.from(prompt).length > 4000) return
  if (![draft.timeoutSeconds, draft.maxRuns].every(value => isScheduleInteger(value, 0))) return

  const timing = scheduleTiming(draft, previous)
  if (!timing) return
  const timeoutSeconds = Number(draft.timeoutSeconds)
  return {
    name, prompt, kind, timezone: timezone.trim(), sessionMode, overlapPolicy, notifyMode, notifyChannels,
    ...(timeoutSeconds === previous?.timeoutSeconds ? {} : { timeoutSeconds }),
    maxRuns: Number(draft.maxRuns),
    ...timing,
  }
}

function scheduleTiming(draft: ReturnType<typeof scheduleDraft>, previous?: PinAgentSchedule) {
  if (draft.kind === 'cron') {
    const cronExpr = draft.cronExpr.trim()
    return cronExpr ? { cronExpr } : undefined
  }

  if (draft.timing === 'delay') {
    return isScheduleInteger(draft.delaySeconds, 1) ? { delaySeconds: Number(draft.delaySeconds) } : undefined
  }

  if (previous?.kind === 'once' && draft.runAt === localDateTime(previous.runAt) && previous.runAt) return {}
  const runAt = futureRunAt(draft.runAt)
  return runAt ? { runAt } : undefined
}

export function futureRunAt(value: string) {
  const date = new Date(value)
  if (!(date.getTime() > Date.now()) || date.getUTCFullYear() > 9999) return
  const runAt = date.toISOString()
  return localDateTime(runAt) === value ? runAt : undefined
}
