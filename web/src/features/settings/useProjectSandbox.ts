import { computed, onUnmounted, ref, watch } from 'vue'

import { messageFor } from '../../shared/errors'
import { HttpError } from '../../shared/http'
import { t } from '../../shared/i18n'
import type { MessageKey } from '../../shared/i18n'
import { notify } from '../../shared/notifications'
import { projectScopeKey } from '../sessions/projectScope'
import type { ProjectTarget } from '../sessions/projectScope'
import { projectSandboxApi } from './projectSandboxApi'
import type { ProjectSandbox, ProjectSandboxConfig } from './projectSandboxApi'

export function useProjectSandbox(project: () => ProjectTarget) {
  type Action = 'save' | 'destroy' | 'recreate' | 'create'

  const statusKeys: Record<ProjectSandbox['state'], MessageKey> = {
    NONE: 'sandbox.notCreated',
    RUNNING: 'sandbox.running',
    PAUSED: 'sandbox.paused',
    STOPPED: 'sandbox.stopped',
    MISSING: 'sandbox.missing',
    UNAVAILABLE: 'sandbox.statusUnavailable',
  }
  const snapshot = ref<ProjectSandbox>()
  const loading = ref(false)
  const busy = ref(false)
  const confirmOpen = ref(false)
  const skipCleanupFor = ref<string>()
  const action = ref<Action>('save')
  const provider = ref('')
  const template = ref('')
  const timeout = ref('')
  const onTimeout = ref('')
  let request: AbortController

  function providerName(name: string, label = '') {
    if (name === 'e2b') return t('sandbox.e2b')
    if (name === 'ssh') return t('sandbox.instanceSSH')
    if (label) return t('sandbox.sshServerLabel', { name: label })
    return t('common.unavailable')
  }

  function timeoutActionName(value: string) {
    return t(value === 'kill' ? 'sandbox.kill' : 'sandbox.pause')
  }

  const providerOptions = computed(() => {
    return (snapshot.value?.providers ?? []).map(({ provider, label }) => ({ value: provider, label: providerName(provider, label) }))
  })
  const defaults = computed(() => snapshot.value?.providers.find((item) => item.provider === provider.value))
  const configured = computed(() => snapshot.value?.providers.some((item) => item.provider === snapshot.value?.effective.provider))
  const timeoutOptions = computed(() => [
    { value: '', label: t('sandbox.inheritValue', { value: timeoutActionName(defaults.value?.onTimeout ?? '') }) },
    { value: 'pause', label: t('sandbox.pause') },
    { value: 'kill', label: t('sandbox.kill') },
  ])
  const next = computed<ProjectSandboxConfig>(() => ({
    provider: provider.value,
    template: template.value.trim(),
    timeoutSeconds: provider.value === 'e2b' ? Number(timeout.value) : 0,
    onTimeout: provider.value === 'e2b' ? onTimeout.value : '',
  }))
  const validTimeout = computed(() => !timeout.value || provider.value !== 'e2b' ||
    /^\d+$/.test(timeout.value) && next.value.timeoutSeconds >= 1 && next.value.timeoutSeconds <= 86400)
  const dirty = computed(() => {
    const current = snapshot.value
    const saved = current?.config
    const updated = next.value
    return !!saved && (providerFor(current) !== updated.provider || saved.template !== updated.template ||
      saved.timeoutSeconds !== updated.timeoutSeconds || saved.onTimeout !== updated.onTimeout)
  })
  const replaces = computed(() => {
    const current = snapshot.value
    const fallback = defaults.value
    if (!current || !fallback) return false
    const { effective } = current
    const updated = next.value
    return effective.provider !== fallback.provider || effective.template !== (updated.template || fallback.template) ||
      effective.onTimeout !== (updated.onTimeout || fallback.onTimeout)
  })
  const recreateLabel = computed(() => t(snapshot.value?.state === 'NONE' ? 'sandbox.create' : 'sandbox.recreate'))
  const timeoutActionNotice = computed(() => {
    const current = snapshot.value
    if (!current?.activeOnTimeout || current.activeOnTimeout === current.effective.onTimeout) return ''
    return t('sandbox.timeoutActionPending', { action: timeoutActionName(current.activeOnTimeout) })
  })
  const confirmTitle = computed(() => skipCleanupFor.value ? t('sandbox.switchAnyway') : action.value === 'save' ? t('settings.save') :
    action.value === 'destroy' ? t('sandbox.destroy') : recreateLabel.value)
  const confirmMessage = computed(() => t(skipCleanupFor.value ? 'sandbox.confirmSwitchAfterCleanupFailure' :
    action.value === 'save' ? 'sandbox.confirmSave' :
    action.value === 'destroy' ? 'sandbox.confirmDestroy' : 'sandbox.confirmRecreate'))

  function providerFor(state: ProjectSandbox | undefined) {
    return state?.config.provider || state?.effective.provider || ''
  }

  function restoreEditor(state: ProjectSandbox) {
    const { config } = state
    provider.value = providerFor(state)
    template.value = config.template
    timeout.value = config.timeoutSeconds ? String(config.timeoutSeconds) : ''
    onTimeout.value = config.onTimeout
  }

  async function refresh(reset = false) {
    const { signal } = request
    loading.value = true
    try {
      const projectSandbox = await projectSandboxApi.load(project(), signal)
      if (!signal.aborted) {
        if (reset || !dirty.value) restoreEditor(projectSandbox)
        snapshot.value = projectSandbox
      }
    } catch (error) {
      if (!signal.aborted) notify.error(messageFor(error, 'sandbox.loadFailed'))
    } finally {
      if (!signal.aborted) loading.value = false
    }
  }

  function chooseProvider(value: string) {
    if (provider.value !== value) {
      provider.value = value
      template.value = ''
      timeout.value = ''
      onTimeout.value = ''
    }
  }

  function prepare(nextAction: Action) {
    if (busy.value || loading.value) return
    action.value = nextAction
    skipCleanupFor.value = undefined
    if (nextAction === 'save' && !replaces.value || nextAction === 'create') {
      void perform()
    } else {
      confirmOpen.value = true
    }
  }

  async function perform() {
    if (busy.value) return
    const { signal } = request
    const target = project()
    const operation = action.value
    const selection = snapshot.value
    if (!selection || (operation === 'destroy' || operation === 'recreate') && !selection.sandboxId) return
    busy.value = true
    try {
      if (operation === 'save') await projectSandboxApi.save(target, next.value, selection, signal, skipCleanupFor.value)
      else if (operation === 'create') await projectSandboxApi.create(target, signal)
      else await projectSandboxApi[operation](target, selection, signal)
      if (!signal.aborted) {
        confirmOpen.value = false
        notify.success(t(operation === 'save' ? 'settings.saved' : operation === 'destroy' ? 'sandbox.destroyed' : 'sandbox.created'))
        await refresh(operation === 'save')
      }
    } catch (error) {
      if (!signal.aborted) {
        const previous = providerFor(selection)
        if (operation === 'save' && previous && previous !== next.value.provider &&
          error instanceof HttpError && error.code === 'PROJECT_SANDBOX_CLEANUP_FAILED') {
          skipCleanupFor.value = previous
          confirmOpen.value = true
        } else {
          confirmOpen.value = false
          notify.error(messageFor(error, 'sandbox.actionFailed'))
          await refresh()
        }
      }
    } finally {
      if (!signal.aborted) busy.value = false
    }
  }

  watch(() => projectScopeKey(project()), () => {
    request?.abort()
    request = new AbortController()
    snapshot.value = undefined
    busy.value = false
    confirmOpen.value = false
    skipCleanupFor.value = undefined
    void refresh(true)
  }, { immediate: true })
  onUnmounted(() => request.abort())

  return {
    statusKeys, snapshot, loading, busy, confirmOpen, action, provider, template, timeout, onTimeout, providerOptions,
    defaults, configured, timeoutOptions, validTimeout, dirty, recreateLabel, timeoutActionNotice, confirmTitle, confirmMessage,
    refresh, chooseProvider, prepare, perform, providerName,
  }
}
