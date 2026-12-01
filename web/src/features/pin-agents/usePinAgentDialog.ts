import { onScopeDispose, ref } from 'vue'

import { messageFor } from '../../shared/errors'
import type { MessageKey } from '../../shared/i18n'
import { notify } from '../../shared/notifications'

export function usePinAgentDialog(fallback: MessageKey) {
  const busy = ref(false)
  const controller = new AbortController()
  const { signal } = controller
  onScopeDispose(() => controller.abort())

  async function perform(action: (scope: AbortSignal) => Promise<void>, failure = fallback) {
    if (busy.value || signal.aborted) return
    busy.value = true
    try {
      await action(signal)
    } catch (error) {
      if (!signal.aborted) notify.error(messageFor(error, failure))
    } finally {
      busy.value = false
    }
  }

  return { busy, perform }
}
