import assert from 'node:assert/strict'
import { afterEach, beforeEach, test } from 'node:test'

import { notificationHost, notificationView, notify, useDialogNotificationHost } from '../src/shared/notifications.ts'

const openDelay = 450
const closingDelay = 340
const exitDelay = 220

beforeEach(({ mock }) => {
  mock.timers.enable({ apis: ['Date', 'setTimeout'] })
})

afterEach(({ mock }) => {
  notificationView.dismiss(undefined, { immediate: true })
  mock.timers.tick(exitDelay)
})

for (const phase of ['enter', 'open']) {
  test(`rapid notifications auto-dismiss when replacing a toast in the ${phase} phase`, ({ mock }) => {
    const { timers } = mock

    notify.success('First success')
    if (phase === 'open') timers.tick(openDelay)
    assert.equal(notificationView.state().toasts[0].phase, phase)

    timers.tick(50)
    notify.error('Error during the burst')
    assert.equal(notificationView.state().toasts[0].duration, 6000)
    timers.tick(50)
    notify.success('Latest success')
    assert.deepEqual(notificationView.state().toasts.map(({ title, duration }) => [title, duration]), [['Latest success', 4000]])

    if (phase === 'enter') timers.tick(openDelay - 100)
    timers.tick(3999)
    assert.equal(notificationView.state().toasts[0].phase, 'open')

    timers.tick(1)
    assert.deepEqual(notificationView.state().toasts.map((toast) => toast.phase), ['closing'])

    timers.tick(closingDelay)
    timers.tick(exitDelay)
    assert.deepEqual(notificationView.state().toasts, [])
  })
}

test('an error auto-dismisses and exits even when another toast appears during closing', ({ mock }) => {
  const { timers } = mock

  notify.error('Transient error')
  timers.tick(openDelay)
  timers.tick(5999)
  assert.equal(notificationView.state().toasts[0].phase, 'open')

  timers.tick(1)
  assert.equal(notificationView.state().toasts[0].phase, 'closing')

  notify.success('Success while the error is closing')
  assert.deepEqual(notificationView.state().toasts.map((toast) => toast.phase), ['closing', 'enter'])
  timers.tick(closingDelay)
  timers.tick(exitDelay)
  assert.deepEqual(notificationView.state().toasts.map((toast) => toast.type), ['success'])

  timers.tick(4000)
  timers.tick(closingDelay)
  timers.tick(exitDelay)
  assert.deepEqual(notificationView.state().toasts, [])
})

test('opening and closing dialog hosts resume paused notifications', ({ mock }) => {
  const { timers } = mock

  notify.success('Paused before a dialog opens')
  timers.tick(openDelay)
  timers.tick(1000)
  notificationView.pause(notificationView.state().toasts[0].id)
  timers.tick(4000)
  assert.equal(notificationView.state().toasts[0].phase, 'open')

  const dialog = new globalThis.EventTarget()
  const releaseHost = useDialogNotificationHost(dialog)
  try {
    assert.equal(notificationHost.value, dialog)
    timers.tick(2999)
    assert.equal(notificationView.state().toasts[0].phase, 'open')
    timers.tick(1)
    assert.equal(notificationView.state().toasts[0].phase, 'closing')
    timers.tick(closingDelay)
    timers.tick(exitDelay)
    assert.deepEqual(notificationView.state().toasts, [])

    notify.success('Paused before a dialog closes')
    timers.tick(openDelay)
    notificationView.pause(notificationView.state().toasts[0].id)
  } finally {
    releaseHost()
  }

  assert.equal(notificationHost.value, undefined)
  timers.tick(4000)
  assert.equal(notificationView.state().toasts[0].phase, 'closing')
  timers.tick(closingDelay)
  timers.tick(exitDelay)
  assert.deepEqual(notificationView.state().toasts, [])
})
