import assert from 'node:assert/strict'
import { afterEach, beforeEach, test } from 'node:test'
import { createPinia } from 'pinia'
import { useToastHost } from '@oxeu/center-common/ui/toast-host.ts'
import { useToastNotifications } from '@oxeu/center-common/ui/toast-state.ts'

import { notify } from '../src/shared/notifications.ts'

const state = useToastNotifications()

beforeEach(({ mock }) => {
  mock.timers.enable({ apis: ['Date', 'setTimeout'] })
})

afterEach(() => {
  for (const { id } of state.toasts) state.dismiss(id)
  state.setPaused(false)
})

test('rapid notifications expire independently, even when a success follows an error', ({ mock }) => {
  notify.success('First success')
  mock.timers.tick(50)
  notify.error('Transient error')
  mock.timers.tick(50)
  notify.success('Latest success')

  mock.timers.tick(3_900)
  assert.deepEqual(state.toasts.map(({ title }) => title), ['Transient error', 'Latest success'])
  mock.timers.tick(100)
  assert.deepEqual(state.toasts.map(({ title }) => title), ['Transient error'])
  mock.timers.tick(1_950)
  assert.deepEqual(state.toasts, [])
})

test('a repeated error refreshes its timer and a paused notification keeps its remaining time', ({ mock }) => {
  notify.error('Temporary error')
  mock.timers.tick(5_000)
  notify.error('Temporary error')
  assert.equal(state.toasts[0]?.count, 2)
  mock.timers.tick(1_000)
  state.setPaused(true)
  mock.timers.tick(8_000)
  assert.equal(state.toasts.length, 1)
  state.setPaused(false)
  mock.timers.tick(4_999)
  assert.equal(state.toasts.length, 1)
  mock.timers.tick(1)
  assert.deepEqual(state.toasts, [])
})

test('clearing all toasts resets a stuck pause state so later notifications still auto-dismiss', ({ mock }) => {
  notify.success('First toast')
  state.setPaused(true)
  state.dismiss(state.toasts[0]!.id)
  notify.error('Next toast')
  mock.timers.tick(6_000)
  assert.deepEqual(state.toasts, [])
})

test('the shared toast host follows nested drawers and restores the previous dialog', () => {
  const host = useToastHost(createPinia())
  const drawer = new EventTarget() as unknown as HTMLDialogElement
  const confirmation = new EventTarget() as unknown as HTMLDialogElement
  const closeDrawer = host.attach(drawer)
  const closeConfirmation = host.attach(confirmation)
  assert.equal(host.target, confirmation)
  closeConfirmation()
  assert.equal(host.target, drawer)
  closeDrawer()
  assert.equal(host.target, 'body')
})
