import { computed, onUnmounted, ref, watch } from 'vue'

import { messageFor } from '../../shared/errors'
import { HttpError } from '../../shared/http'
import { t } from '../../shared/i18n'
import { notify } from '../../shared/notifications'
import { RetryBackoff } from '../../shared/retryBackoff'
import { usePageWake } from '../../shared/usePageWake'
import { workspaceApi } from './workspaceApi'
import type { GitCommit, RepositoryView, WorkspaceChanges, WorkspaceEntry, WorkspaceList } from './workspaceApi'

export interface RepositoryProps {
  sessionId: string
  active: boolean
  runningTurnId?: string
  view: RepositoryView
  visible: boolean
}

export function useWorkspaceRepository(props: RepositoryProps, actions: { unauthorized: () => void; resetCommit: () => void }) {
  const changes = ref<WorkspaceChanges | null>(null)
  const history = ref<WorkspaceList<GitCommit> | null>(null)
  const files = ref<WorkspaceList<WorkspaceEntry> | null>(null)
  const folder = ref('.')
  const root = ref('')
  const loading = ref(false)
  const mutating = ref(false)
  const loadMessage = ref('')
  const backoff = new RetryBackoff()
  let reading: AbortController | undefined
  let writing: AbortController | undefined
  let retry: ReturnType<typeof setTimeout> | undefined

  const lists = { changes, files, history }
  const state = computed(() => {
    if (props.view === 'preview' || lists[props.view].value) return ''
    return loadMessage.value || (loading.value ? t('repository.loading') : '')
  })
  const refreshDisabled = computed(() => loading.value || mutating.value)

  function pause() {
    clearTimeout(retry)
    reading?.abort()
    loading.value = false
  }

  async function load() {
    pause()
    if (!props.visible || props.view === 'preview' || document.hidden || mutating.value) return

    loadMessage.value = ''
    reading = new AbortController()
    const { signal } = reading
    loading.value = true
    try {
      await loadView(signal)
      if (!signal.aborted) backoff.reset()
    } catch (error) {
      if (signal.aborted || unauthorized(error)) return
      if (error instanceof HttpError &&
        (error.code === 'WORKSPACE_BUSY' || (props.active && error.code === 'WORKSPACE_UNAVAILABLE'))) {
        const delay = backoff.next()
        if (delay !== undefined && !document.hidden) {
          loadMessage.value = t('repository.starting')
          retry = setTimeout(load, delay)
          return
        }
      }
      loadMessage.value = messageFor(error, 'repository.loadFailed')
    } finally {
      if (!signal.aborted) loading.value = false
    }
  }

  async function loadView(signal: AbortSignal) {
    const session = props.sessionId
    switch (props.view) {
      case 'changes': {
        const result = await workspaceApi.changes(session, signal)
        if (!signal.aborted) changes.value = result
        break
      }
      case 'files': {
        const [savedRoot, result] = await Promise.all([
          workspaceApi.root(session, signal),
          workspaceApi.directory(session, folder.value, signal),
        ])
        if (!signal.aborted) {
          root.value = savedRoot
          files.value = result
        }
        break
      }
      case 'history': {
        const result = await workspaceApi.history(session, signal)
        if (!signal.aborted) history.value = result
        break
      }
    }
  }

  function unauthorized(error: unknown) {
    if (!(error instanceof HttpError) || error.status !== 401) return false
    actions.unauthorized()
    return true
  }

  function restart() {
    backoff.reset()
    return load()
  }

  function browse(path: string) {
    if (path === folder.value) return
    files.value = null
    folder.value = path
  }

  async function mutate(action: (signal: AbortSignal) => Promise<void>, failure: 'repository.rootFailed' | 'repository.commitFailed') {
    pause()
    writing = new AbortController()
    const { signal } = writing
    mutating.value = true
    try {
      await action(signal)
    } catch (error) {
      if (signal.aborted || unauthorized(error)) return
      if (error instanceof HttpError && error.code === 'WORKSPACE_SELECTION_CHANGED') changes.value = null
      notify.error(messageFor(error, failure))
    } finally {
      if (!signal.aborted) {
        mutating.value = false
        void restart()
      }
    }
  }

  function setRoot() {
    if (loading.value || mutating.value || folder.value === (root.value || '.')) return
    const target = folder.value === '.' ? '' : folder.value
    return mutate(async (signal) => {
      const result = await workspaceApi.setRoot(props.sessionId, target, signal)
      if (signal.aborted) return
      root.value = result
      changes.value = null
      history.value = null
      actions.resetCommit()
      notify.success(t('repository.rootSet', { path: result || t('workspace.name') }))
    }, 'repository.rootFailed')
  }

  function commit(message: string, paths: string[]) {
    const selection = changes.value?.selection
    if (!selection || props.active || mutating.value || loading.value || !paths.length || !message.trim()) return
    return mutate(async (signal) => {
      await workspaceApi.commit(props.sessionId, message, paths, selection, signal)
      if (signal.aborted) return
      actions.resetCommit()
      changes.value = null
      history.value = null
      notify.success(t('repository.committed'))
    }, 'repository.commitFailed')
  }

  function resume() {
    if (document.hidden) {
      pause()
    } else if (props.visible && !loading.value && !mutating.value) {
      void restart()
    }
  }

  watch(
    [() => props.sessionId, () => props.view, () => props.active, () => props.runningTurnId, () => props.visible, folder],
    restart,
    { immediate: true },
  )

  usePageWake({ visibility: resume, focus: resume, online: resume })
  onUnmounted(() => {
    pause()
    writing?.abort()
  })

  return { changes, history, files, folder, root, loading, mutating, loadMessage, state, refreshDisabled, restart, browse, setRoot, commit }
}
