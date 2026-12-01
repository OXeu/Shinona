import { onScopeDispose, ref } from 'vue'

import { copyText } from './clipboard'
import { t } from './i18n'
import type { MessageKey } from './i18n'
import { notify } from './notifications'

interface CopyFeedback {
  success?: MessageKey
  failure: MessageKey
  resetAfter?: number
  onSuccess?: () => void
  onError?: (message: string) => void
}

export function useCopyFeedback(feedback: CopyFeedback) {
  const copied = ref<string | null>(null)
  let timer: ReturnType<typeof setTimeout> | undefined
  let disposed = false

  function clear() {
    clearTimeout(timer)
    copied.value = null
  }

  onScopeDispose(() => {
    disposed = true
    clearTimeout(timer)
  })

  async function copy(text: string, marker?: string | (() => string | undefined)) {
    try {
      await copyText(text)
      feedback.onSuccess?.()
      const id = typeof marker === 'function' ? marker() : marker
      if (id !== undefined && !disposed) {
        clearTimeout(timer)
        copied.value = id
        if (feedback.resetAfter !== undefined) timer = setTimeout(clear, feedback.resetAfter)
      }
      if (feedback.success) notify.success(t(feedback.success))
    } catch {
      const message = t(feedback.failure)
      if (feedback.onError) feedback.onError(message)
      else notify.error(message)
    }
  }

  return { copy, copied, clear }
}
