import { defineStore } from 'pinia'
import { ref } from 'vue'

import { withRequestTimeout } from '../../shared/http'
import { notificationsApi } from './notificationsApi'
import type { AppNotification } from './notificationsApi'

export const useNotificationStore = defineStore('notifications', () => {
  const entries = ref<AppNotification[]>([])
  const unreadCount = ref(0)
  const unreadOnly = ref(false)
  const loading = ref(false)
  const loaded = ref(false)
  const loadFailed = ref(false)
  const busy = ref(false)
  let accountId: string | undefined
  let request: AbortController | undefined
  let mutation: AbortController | undefined

  function cancelLoad() {
    request?.abort()
    request = undefined
    loading.value = false
  }

  function useAccount(id: string | undefined) {
    if (accountId === id) return
    accountId = id
    cancelLoad()
    mutation?.abort()
    mutation = undefined
    busy.value = false
    entries.value = []
    unreadCount.value = 0
    unreadOnly.value = false
    loaded.value = false
    loadFailed.value = false
  }

  async function refresh() {
    if (!accountId || request || busy.value) return
    const controller = new AbortController()
    request = controller
    loading.value = true
    try {
      const result = await withRequestTimeout(10_000, controller.signal, signal => notificationsApi.list(unreadOnly.value, signal))
      if (request !== controller) return
      entries.value = result.notifications ?? []
      unreadCount.value = result.unreadCount
      loaded.value = true
      loadFailed.value = false
    } catch {
      if (request === controller) loadFailed.value = true
    } finally {
      if (request === controller) {
        request = undefined
        loading.value = false
      }
    }
  }

  function selectUnread(unread: boolean) {
    if (unreadOnly.value !== unread) {
      cancelLoad()
      unreadOnly.value = unread
      entries.value = []
      loaded.value = false
      loadFailed.value = false
    }
    return refresh()
  }

  async function mutate(send: (signal: AbortSignal) => Promise<void>, apply: () => void) {
    if (!accountId || busy.value) return
    cancelLoad()
    const controller = new AbortController()
    mutation = controller
    busy.value = true
    try {
      await withRequestTimeout(10_000, controller.signal, send)
      if (mutation === controller) apply()
    } catch (error) {
      if (mutation === controller) throw error
    } finally {
      if (mutation === controller) {
        mutation = undefined
        busy.value = false
        void refresh()
      }
    }
  }

  function markRead(entry: AppNotification) {
    return mutate(signal => notificationsApi.markRead(entry.id, signal), () => {
      const readAt = new Date().toISOString()
      entries.value = unreadOnly.value
        ? entries.value.filter(({ id }) => id !== entry.id)
        : entries.value.map(item => item.id === entry.id ? { ...item, readAt } : item)
      if (!entry.readAt) unreadCount.value = Math.max(0, unreadCount.value - 1)
    })
  }

  function markAllRead() {
    return mutate(notificationsApi.markAllRead, () => {
      const readAt = new Date().toISOString()
      entries.value = unreadOnly.value ? [] : entries.value.map(entry => entry.readAt ? entry : { ...entry, readAt })
      unreadCount.value = 0
    })
  }

  function remove(entry: AppNotification) {
    return mutate(signal => notificationsApi.remove(entry.id, signal), () => {
      entries.value = entries.value.filter(({ id }) => id !== entry.id)
      if (!entry.readAt) unreadCount.value = Math.max(0, unreadCount.value - 1)
    })
  }

  return {
    entries, unreadCount, unreadOnly, loading, loaded, loadFailed, busy,
    useAccount, refresh, selectUnread, markRead, markAllRead, remove,
  }
})
