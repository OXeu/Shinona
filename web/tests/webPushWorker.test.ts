import { readFileSync } from 'node:fs'
import { runInNewContext } from 'node:vm'
import { expect, it, vi } from 'vite-plus/test'

const origin = 'https://app.example.test'
const worker = readFileSync(new URL('../public/sw.js', import.meta.url), 'utf8')

function loadWorker(windows: Array<{ url: string; focus: () => unknown; navigate?: (url: string) => unknown }> = []) {
  const handlers = new Map<string, (event: object) => void>()
  const showNotification = vi.fn(async () => undefined)
  const openWindow = vi.fn(async () => undefined)
  const self = {
    addEventListener: (type: string, handler: (event: object) => void) => handlers.set(type, handler),
    location: { origin },
    registration: { showNotification },
    clients: { matchAll: async () => windows, openWindow },
  }
  runInNewContext(worker, { self, URL })
  async function dispatch(type: string, event: object) {
    const handler = handlers.get(type)
    if (!handler) throw new Error(`The worker did not register ${type}.`)
    const waitUntil = vi.fn()
    handler({ ...event, waitUntil })
    expect(waitUntil).toHaveBeenCalledOnce()
    await waitUntil.mock.calls[0]?.[0]
  }
  return { dispatch, showNotification, openWindow }
}

it('displays the JSON push payload and focuses the client already open at the destination', async () => {
  const url = origin + '/sessions/example'
  const focus = vi.fn(async () => undefined)
  const { dispatch, showNotification, openWindow } = loadWorker([{ url, focus }])
  await dispatch('push', { data: { json: () => ({ title: 'Review complete', body: 'Open the report', url: '/sessions/example' }) } })
  expect(showNotification).toHaveBeenCalledWith('Review complete', { body: 'Open the report', data: { url } })
  const close = vi.fn()
  await dispatch('notificationclick', { notification: { close, data: { url } } })
  expect(close).toHaveBeenCalledOnce()
  expect(focus).toHaveBeenCalledOnce()
  expect(openWindow).not.toHaveBeenCalled()
})

it('navigates an existing app window to the notification target', async () => {
  const focus = vi.fn(async () => undefined)
  const navigate = vi.fn(async () => ({ focus }))
  const { dispatch, openWindow } = loadWorker([{ url: origin + '/', focus, navigate }])
  await dispatch('notificationclick', { notification: { close: vi.fn(), data: { url: '/settings' } } })
  expect(navigate).toHaveBeenCalledWith(origin + '/settings')
  expect(focus).toHaveBeenCalledOnce()
  expect(openWindow).not.toHaveBeenCalled()
})

it('handles malformed payloads and opens the app home for external destinations', async () => {
  const { dispatch, showNotification, openWindow } = loadWorker()
  await dispatch('push', { data: { json: () => JSON.parse('{bad') } })
  expect(showNotification).toHaveBeenCalledWith('Shinona', { body: '', data: { url: origin + '/' } })
  await dispatch('notificationclick', { notification: { close: vi.fn(), data: { url: 'https://elsewhere.example.test/' } } })
  expect(openWindow).toHaveBeenCalledWith(origin + '/')
})
