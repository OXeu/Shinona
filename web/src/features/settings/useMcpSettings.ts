import { computed, ref, watch } from 'vue'
import type { Ref } from 'vue'

import { t } from '../../shared/i18n'
import type { MessageKey } from '../../shared/i18n'
import { notify } from '../../shared/notifications'
import { useAsyncAction } from '../../shared/useAsyncAction'
import { navigateToOAuth } from './mcpOAuth'
import { mcpSettingsApi } from './mcpSettingsApi'
import type { McpServer, McpSettings } from './mcpSettingsApi'

export function useMcpSettings(settings: Ref<McpSettings | null>, disabled: () => boolean) {
  const open = ref(false)
  const action = ref<'edit' | 'remove' | 'reset'>('edit')
  const target = ref<McpServer | null>(null)
  const draftName = ref('')
  const draftUrl = ref('')
  const draftAuth = ref('none')
  const draftToken = ref('')
  const draftClientId = ref('')
  const draftClientSecret = ref('')
  const clearClientSecret = ref(false)
  const { busy, perform } = useAsyncAction('mcp.updateFailed')
  const authOptions = computed(() => [
    { value: 'none', label: t('mcp.noAuth') },
    { value: 'bearer', label: t('mcp.bearer') },
    { value: 'oauth', label: t('mcp.oauth') },
  ])
  const retainingToken = computed(() => target.value?.hasToken && target.value.url === draftUrl.value.trim())
  const retainingClientSecret = computed(() => target.value?.hasOAuthClientSecret &&
    target.value.url === draftUrl.value.trim() && target.value.oauthClientId === draftClientId.value.trim())
  const dialogTitle = computed(() => {
    switch (action.value) {
      case 'edit':
        return t(target.value ? 'mcp.edit' : 'mcp.add')
      case 'remove':
        return t('mcp.removePrompt', { name: target.value?.name ?? '' })
      case 'reset':
        return t('mcp.resetPrompt')
    }
  })

  function edit(server: McpServer | null) {
    target.value = server
    action.value = 'edit'
    draftName.value = server?.name ?? ''
    draftUrl.value = server?.url ?? ''
    draftAuth.value = server?.oauth ? 'oauth' : server?.hasToken ? 'bearer' : 'none'
    draftToken.value = ''
    draftClientId.value = server?.oauthClientId ?? ''
    draftClientSecret.value = ''
    clearClientSecret.value = false
    open.value = true
  }

  function confirmRemove(server: McpServer) {
    target.value = server
    action.value = 'remove'
    open.value = true
  }

  function confirmReset() {
    target.value = null
    action.value = 'reset'
    open.value = true
  }

  function change(update: (signal: AbortSignal) => Promise<McpSettings>, success: MessageKey) {
    if (disabled()) return
    return perform(async (signal) => {
      const updated = await update(signal)
      if (signal.aborted) return
      settings.value = updated
      open.value = false
      notify.success(t(success))
    })
  }

  function save() {
    const name = draftName.value.trim()
    const url = draftUrl.value.trim()
    if (!name || !url) {
      notify.error(t('composer.invalidMcp'))
      return
    }
    const token = draftToken.value.trim()
    if (draftAuth.value === 'bearer' && !token && !retainingToken.value) {
      notify.error(t(target.value?.hasToken ? 'mcp.tokenForChangedUrl' : 'mcp.tokenRequired'))
      return
    }
    const oauth = draftAuth.value === 'oauth'
    const clientId = draftClientId.value.trim()
    const clientSecret = clearClientSecret.value && retainingClientSecret.value ? '' : draftClientSecret.value || undefined
    const input = {
      previousName: target.value?.name ?? null,
      name,
      url,
      token: draftAuth.value === 'bearer' ? token || null : '',
      oauth,
      oauthClientId: oauth ? clientId : undefined,
      oauthClientSecret: oauth && clientId ? clientSecret : undefined,
    }
    return change((signal) => mcpSettingsApi.save(input, signal), 'mcp.saved')
  }

  function removeOrReset() {
    if (action.value === 'reset') {
      return change(mcpSettingsApi.reset, 'mcp.reset')
    }
    const name = target.value?.name
    if (action.value === 'remove' && name) {
      return change((signal) => mcpSettingsApi.remove(name, signal), 'mcp.removed')
    }
  }

  function toggleConnection(server: McpServer) {
    if (disabled()) return
    return perform(async (signal) => {
      if (server.connected) {
        await mcpSettingsApi.disconnect(server.name, signal)
        if (signal.aborted) return
        const current = settings.value
        if (current?.servers.includes(server)) {
          settings.value = {
            ...current,
            servers: current.servers.map(entry => entry === server ? { ...entry, connected: false } : entry),
          }
        }
        notify.success(t('mcp.oauthDisconnected'))
      } else {
        const { url } = await mcpSettingsApi.connect(server.name, signal)
        if (!signal.aborted) navigateToOAuth(url)
      }
    }, 'mcp.oauthFailed')
  }

  watch(open, (visible) => {
    if (!visible) {
      draftToken.value = ''
      draftClientSecret.value = ''
    }
  })

  return {
    open, action, draftName, draftUrl, draftAuth, draftToken, draftClientId, draftClientSecret,
    clearClientSecret, busy, authOptions, retainingToken, retainingClientSecret, dialogTitle,
    edit, confirmRemove, confirmReset, save, removeOrReset, toggleConnection,
  }
}
