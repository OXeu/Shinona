import { apiJSON } from '../../shared/http'

export interface PinAgentSchedule {
  id: string
  ownerId: string
  pinAgentId: string
  name: string
  prompt: string
  kind: 'cron' | 'once'
  cronExpr: string
  timezone: string
  runAt?: string
  sessionMode: 'main' | 'isolated'
  overlapPolicy: 'skip' | 'queue'
  enabled: boolean
  timeoutSeconds: number
  expiresAt?: string
  maxRuns: number
  runCount: number
  nextRunAt?: string
  lastRunAt?: string
  lastStatus: string
  lastError: string
  notifyMode: 'always' | 'on_error' | 'agent' | 'silent'
  notifyChannels: string[]
  createdAt: string
  updatedAt: string
}

export interface PinAgentScheduleRun {
  id: string
  ownerId: string
  pinAgentId: string
  scheduleId: string
  sessionId?: string
  runId?: string
  trigger: 'scheduled' | 'manual'
  status: 'queued' | 'skipped' | 'succeeded' | 'failed' | 'silenced'
  summary: string
  errorText: string
  startedAt?: string
  finishedAt?: string
  createdAt: string
}

export type ScheduleInput = Pick<PinAgentSchedule, 'name' | 'prompt' | 'kind'> & Partial<Pick<PinAgentSchedule,
  'cronExpr' | 'timezone' | 'runAt' | 'sessionMode' | 'overlapPolicy' | 'timeoutSeconds' | 'maxRuns' | 'notifyMode' | 'notifyChannels'
>> & { delaySeconds?: number }

type ScheduleResult = { schedule: PinAgentSchedule }
const schedules = (id: string) => '/pin-agents/' + encodeURIComponent(id) + '/schedules'
const schedule = (id: string, scheduleId: string) => schedules(id) + '/' + encodeURIComponent(scheduleId)

export const pinAgentScheduleApi = {
  list: (id: string, signal: AbortSignal) =>
    apiJSON<{ schedules: PinAgentSchedule[] }>(schedules(id), 'GET', signal),
  create: (id: string, body: ScheduleInput, signal: AbortSignal) =>
    apiJSON<ScheduleResult>(schedules(id), 'POST', signal, body),
  update: (id: string, scheduleId: string, body: Partial<ScheduleInput>, signal: AbortSignal) =>
    apiJSON<ScheduleResult>(schedule(id, scheduleId), 'PATCH', signal, body),
  toggle: (id: string, scheduleId: string, enabled: boolean, signal: AbortSignal) =>
    apiJSON<ScheduleResult>(schedule(id, scheduleId) + '/toggle', 'POST', signal, { enabled }),
  run: (id: string, scheduleId: string, signal: AbortSignal) =>
    apiJSON<{ run: PinAgentScheduleRun }>(schedule(id, scheduleId) + '/run', 'POST', signal),
  runs: (id: string, scheduleId: string, signal: AbortSignal) =>
    apiJSON<{ runs: PinAgentScheduleRun[] }>(schedule(id, scheduleId) + '/runs?limit=50', 'GET', signal),
  remove: (id: string, scheduleId: string, signal: AbortSignal) =>
    apiJSON<void>(schedule(id, scheduleId), 'DELETE', signal),
} as const
