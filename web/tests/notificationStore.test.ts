import { createPinia, setActivePinia } from 'pinia'
import { afterEach, beforeEach, expect, it, vi } from 'vite-plus/test'

import { useNotificationStore } from '../src/features/notifications/notificationStore'
import { notificationsApi } from '../src/features/notifications/notificationsApi'
import type { AppNotification } from '../src/features/notifications/notificationsApi'

const timestamp = '2026-01-01T00:00:00Z'
function entry(id: string, readAt?: string): AppNotification {
  return {
    id, ownerId: 'owner', severity: 'info', title: 'Run complete', body: 'Summary', source: 'schedule',
    channels: [], deliveryStatus: 'in_app_only', silenced: false, createdAt: timestamp, readAt,
  }
}

beforeEach(() => setActivePinia(createPinia()))
afterEach(() => vi.restoreAllMocks())

it('fetches the unread filter from the server and ignores an older list response', async () => {
  const slow = Promise.withResolvers<{ notifications: AppNotification[]; unreadCount: number }>()
  const unread = entry('older-unread')
  const list = vi.spyOn(notificationsApi, 'list')
    .mockReturnValueOnce(slow.promise)
    .mockResolvedValueOnce({ notifications: [unread], unreadCount: 32 })
  const store = useNotificationStore()
  store.useAccount('owner')
  const initial = store.refresh()
  await store.selectUnread(true)
  slow.resolve({ notifications: [entry('newer-read', timestamp)], unreadCount: 1 })
  await initial

  expect(list.mock.calls.map(([filter]) => filter)).toEqual([false, true])
  expect(list.mock.calls[0][1].aborted).toBe(true)
  expect(store.entries).toEqual([unread])
  expect(store.unreadCount).toBe(32)
  expect(store.loaded).toBe(true)
  expect(store.loading).toBe(false)
})

it('marks read, deletes and marks all read while retaining the server-side unread count', async () => {
  const first = entry('first')
  const second = entry('second')
  const read = entry('already-read', timestamp)
  vi.spyOn(notificationsApi, 'list')
    .mockResolvedValueOnce({ notifications: [first, second, read], unreadCount: 100 })
    .mockResolvedValueOnce({ notifications: [{ ...first, readAt: timestamp }, second, read], unreadCount: 99 })
    .mockResolvedValueOnce({ notifications: [{ ...first, readAt: timestamp }, second], unreadCount: 99 })
    .mockResolvedValueOnce({ notifications: [second], unreadCount: 99 })
    .mockResolvedValueOnce({ notifications: [], unreadCount: 0 })
  const markRead = vi.spyOn(notificationsApi, 'markRead').mockResolvedValue(undefined)
  const remove = vi.spyOn(notificationsApi, 'remove').mockResolvedValue(undefined)
  const markAllRead = vi.spyOn(notificationsApi, 'markAllRead').mockResolvedValue(undefined)
  const store = useNotificationStore()
  store.useAccount('owner')
  await store.refresh()
  await store.markRead(first)
  expect(store.entries[0].readAt).toBeTruthy()
  expect(store.unreadCount).toBe(99)
  await store.remove(read)
  expect(store.entries.map(({ id }) => id)).toEqual(['first', 'second'])
  expect(store.unreadCount).toBe(99)
  await store.selectUnread(true)
  await store.markAllRead()
  expect(store.entries).toEqual([])
  expect(store.unreadCount).toBe(0)
  expect(markRead).toHaveBeenCalledWith('first', expect.any(AbortSignal))
  expect(remove).toHaveBeenCalledWith('already-read', expect.any(AbortSignal))
  expect(markAllRead).toHaveBeenCalledWith(expect.any(AbortSignal))
})

it('preserves unread entries on failure and isolates an in-flight mutation across accounts', async () => {
  const old = entry('old')
  const fresh = { ...entry('fresh'), ownerId: 'next-owner' }
  const list = vi.spyOn(notificationsApi, 'list')
    .mockResolvedValueOnce({ notifications: [old], unreadCount: 1 })
    .mockResolvedValueOnce({ notifications: [old], unreadCount: 1 })
    .mockResolvedValueOnce({ notifications: [fresh], unreadCount: 8 })
  const slow = Promise.withResolvers<void>()
  const remove = vi.spyOn(notificationsApi, 'remove').mockRejectedValueOnce(new Error('offline')).mockReturnValueOnce(slow.promise)

  const store = useNotificationStore()
  store.useAccount('owner')
  await store.refresh()
  await expect(store.remove(old)).rejects.toThrow('offline')
  expect(store.entries).toEqual([old])
  expect(store.unreadCount).toBe(1)

  const pending = store.remove(old)
  store.useAccount('next-owner')
  expect(store.entries).toEqual([])
  expect(store.unreadCount).toBe(0)
  await store.refresh()
  slow.resolve()
  await pending

  expect(remove.mock.calls[1][1].aborted).toBe(true)
  expect(store.entries).toEqual([fresh])
  expect(store.unreadCount).toBe(8)
  expect(store.busy).toBe(false)
  expect(list).toHaveBeenCalledTimes(3)
})

it('allows retrying a failed list request', async () => {
  vi.spyOn(notificationsApi, 'list')
    .mockRejectedValueOnce(new Error('offline'))
    .mockResolvedValueOnce({ notifications: [], unreadCount: 0 })
  const store = useNotificationStore()
  store.useAccount('owner')
  await store.refresh()
  expect(store.loadFailed).toBe(true)
  expect(store.loaded).toBe(false)
  await store.refresh()
  expect(store.loadFailed).toBe(false)
  expect(store.loaded).toBe(true)
})
