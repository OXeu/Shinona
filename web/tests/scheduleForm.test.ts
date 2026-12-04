import { expect, it } from 'vite-plus/test'

import type { PinAgentSchedule } from '../src/features/pin-agents/pinAgentScheduleApi'
import { cronPresets, localDateTime, scheduleDraft, scheduleInput } from '../src/features/pin-agents/scheduleForm'
import { systemMessageIcon, systemMessageTone } from '../src/features/sessions/systemMessage'

function draft() {
  return { ...scheduleDraft(), name: ' Daily review ', prompt: ' Summarize updates ', timezone: 'Asia/Hong_Kong' }
}

it('provides recurring presets and sends only the active timing fields', () => {
  expect(cronPresets.map(({ value }) => value)).toEqual([
    '*/15 * * * *', '0 * * * *', '0 9 * * *', '0 9 * * 1-5', '0 9 * * 1',
  ])
  const body = scheduleInput({ ...draft(), cronExpr: ' */7 * * * * ', runAt: '2035-02-02T09:00', notifyChannels: ['channel-id'] })
  expect(body).toMatchObject({
    name: 'Daily review', prompt: 'Summarize updates', kind: 'cron', cronExpr: '*/7 * * * *',
    timeoutSeconds: 0, maxRuns: 0, timezone: 'Asia/Hong_Kong', notifyChannels: ['channel-id'],
  })
  expect(body).not.toHaveProperty('runAt')
  expect(body).not.toHaveProperty('delaySeconds')
})

it('accepts a positive delay or converts a local timestamp to an absolute run time', () => {
  const once = { ...draft(), kind: 'once' as const }
  const delayed = scheduleInput({ ...once, timing: 'delay', delaySeconds: '90' })
  expect(delayed).toMatchObject({ kind: 'once', delaySeconds: 90 })
  expect(delayed).not.toHaveProperty('runAt')
  expect(delayed).not.toHaveProperty('cronExpr')
  const runAt = '2099-02-02T09:00'
  const absolute = scheduleInput({ ...once, timing: 'date', runAt })
  expect(absolute?.runAt).toBe(new Date(runAt).toISOString())
  expect(localDateTime(absolute?.runAt)).toBe(runAt)
})

it('keeps an unchanged one-shot timestamp and expiry out of a patch', () => {
  const schedule: PinAgentSchedule = {
    id: 'schedule', ownerId: 'owner', pinAgentId: 'agent', name: 'Review', prompt: 'Review log',
    kind: 'once', cronExpr: '', timezone: 'Asia/Hong_Kong', runAt: '2024-01-01T10:00:15.234Z',
    sessionMode: 'main', overlapPolicy: 'skip', enabled: false, timeoutSeconds: 600, maxRuns: 1, runCount: 1,
    lastStatus: 'succeeded', lastError: '', notifyMode: 'on_error', notifyChannels: [],
    createdAt: '2024-01-01T09:00:00Z', updatedAt: '2024-01-01T11:00:00Z',
  }
  const saved = scheduleInput({ ...scheduleDraft(schedule), name: 'Updated review' }, schedule)
  expect(saved).toMatchObject({ name: 'Updated review', kind: 'once', maxRuns: 1 })
  expect(saved).not.toHaveProperty('runAt')
  expect(saved).not.toHaveProperty('timeoutSeconds')
  expect(scheduleInput({ ...scheduleDraft(schedule), timeoutSeconds: '1200' }, schedule)).toHaveProperty('timeoutSeconds', 1200)
})

it('rejects invalid time zones, missing prompts and invalid run limits or once timings', () => {
  expect(scheduleInput({ ...draft(), timezone: 'Unknown/City' })).toBeUndefined()
  expect(scheduleInput({ ...draft(), timezone: '+05:00' })).toBeUndefined()
  expect(scheduleInput({ ...draft(), prompt: ' ' })).toBeUndefined()
  expect(scheduleInput({ ...draft(), maxRuns: '-1' })).toBeUndefined()
  expect(scheduleInput({ ...draft(), timeoutSeconds: '2.5' })).toBeUndefined()
  expect(scheduleInput({ ...draft(), kind: 'once', delaySeconds: '0', timing: 'delay' })).toBeUndefined()
  expect(scheduleInput({ ...draft(), kind: 'once', runAt: '2024-01-01T09:00' })).toBeUndefined()
})

it('assigns scheduled system messages a clock icon and their own tone', () => {
  const event = { kind: 'schedule', scheduleName: 'Daily review' }
  expect(systemMessageTone(event)).toBe('schedule')
  expect(systemMessageIcon(event)).toBe('time-line')
})
