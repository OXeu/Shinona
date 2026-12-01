import { computed, onMounted, onUnmounted, ref } from 'vue'

import { messageFor } from '../../shared/errors'
import { HttpError } from '../../shared/http'
import { t } from '../../shared/i18n'
import { notify } from '../../shared/notifications'
import { terminalApi } from './terminalApi'
import type { TerminalTab } from './terminalApi'
import { activeTerminalTab, rememberTerminalTab } from './terminalPreferences'

export function useTerminalTabs(
  props: { sessionId: string; accountId?: string },
  actions: { focus: () => Promise<void>; empty: () => void; unauthorized: () => void },
) {
  const request = new AbortController()
  const tabs = ref<TerminalTab[]>([])
  const active = ref<string | null>(null)
  const visited = ref(new Set<string>())
  const settledTab = ref<string | null>(null)
  const checkingTabs = ref(new Set<string>())
  const mountedTabs = computed(() => tabs.value.filter(({ id }) => visited.value.has(id)))
  const loading = ref(true)
  const changing = ref(false)

  function select(id: string | null) {
    if (settledTab.value && settledTab.value !== id) discard(settledTab.value)
    if (id) visited.value.add(id)
    active.value = id
    rememberTerminalTab(props.accountId, props.sessionId, id)
  }

  function discard(id: string) {
    if (settledTab.value === id) settledTab.value = null
    tabs.value = tabs.value.filter(tab => tab.id !== id)
    visited.value.delete(id)
  }

  function settle(id: string) {
    if (active.value === id) settledTab.value = id
    else discard(id)
  }

  async function checkDisconnectedTab(id: string) {
    const checking = checkingTabs.value.size > 0
    checkingTabs.value.add(id)
    if (checking) return
    try {
      const entries = await terminalApi.list(props.sessionId, request.signal)
      if (request.signal.aborted) return
      const disconnected = tabs.value.filter(tab => checkingTabs.value.has(tab.id) && settledTab.value !== tab.id)
      const available = new Set(entries.map(tab => tab.id))
      for (const tab of disconnected) {
        if (!available.has(tab.id)) settle(tab.id)
      }
      if (disconnected.some(tab => available.has(tab.id))) notify.error(t('terminal.unavailable'))
    } catch (error) {
      if (request.signal.aborted) return
      if (error instanceof HttpError && error.status === 404) {
        for (const id of checkingTabs.value) settle(id)
      }
      report(error, 'terminal.unavailable')
    } finally {
      checkingTabs.value.clear()
    }
  }

  async function load() {
    try {
      const entries = await terminalApi.list(props.sessionId, request.signal)
      if (request.signal.aborted) return
      tabs.value = entries
      const saved = activeTerminalTab(props.accountId, props.sessionId)
      select(tabs.value.find(({ id }) => id === saved)?.id ?? tabs.value[0]?.id ?? null)
    } catch (error) {
      report(error, 'terminal.unavailable')
      return
    } finally {
      loading.value = false
    }
    if (!tabs.value.length) await add(false)
  }

  async function add(focus: boolean) {
    if (changing.value || loading.value || request.signal.aborted) return
    changing.value = true
    try {
      const tab = await terminalApi.create(props.sessionId, request.signal)
      if (request.signal.aborted) return
      tabs.value.push(tab)
      select(tab.id)
      if (focus) await actions.focus()
    } catch (error) {
      report(error, 'terminal.unavailable')
    } finally {
      changing.value = false
    }
  }

  async function remove(id: string) {
    if (changing.value) return
    changing.value = true
    try {
      if (settledTab.value !== id) {
        try {
          await terminalApi.close(props.sessionId, id, request.signal)
        } catch (error) {
          if (settledTab.value !== id) throw error
        }
      }
      if (request.signal.aborted) return
      const index = tabs.value.findIndex(tab => tab.id === id)
      discard(id)
      if (active.value === id) select(tabs.value[Math.min(index, tabs.value.length - 1)]?.id ?? null)
      if (!tabs.value.length) actions.empty()
      else await actions.focus()
    } catch (error) {
      report(error, 'terminal.closeFailed')
    } finally {
      changing.value = false
    }
  }

  function report(error: unknown, fallback: 'terminal.unavailable' | 'terminal.closeFailed') {
    if (request.signal.aborted) return
    if (error instanceof HttpError && error.status === 401) actions.unauthorized()
    else notify.error(messageFor(error, fallback))
  }

  onMounted(load)
  onUnmounted(() => request.abort())

  return {
    tabs, active, visited, settledTab, mountedTabs, loading, changing, checkingTabs, select, settle, checkDisconnectedTab, add, remove,
  }
}
