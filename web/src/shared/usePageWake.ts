import { onMounted, onUnmounted } from 'vue'

interface PageWakeHandlers {
  visibility?: () => void
  focus?: () => void
  online?: () => void
}

export function usePageWake({ visibility, focus, online }: PageWakeHandlers) {
  onMounted(() => {
    if (visibility && typeof document !== 'undefined') document.addEventListener('visibilitychange', visibility)
    if (focus && typeof window !== 'undefined') window.addEventListener('focus', focus)
    if (online && typeof window !== 'undefined') window.addEventListener('online', online)
  })

  onUnmounted(() => {
    if (visibility && typeof document !== 'undefined') document.removeEventListener('visibilitychange', visibility)
    if (focus && typeof window !== 'undefined') window.removeEventListener('focus', focus)
    if (online && typeof window !== 'undefined') window.removeEventListener('online', online)
  })
}
