import { computed, onMounted, onUnmounted, ref } from 'vue'
import { useMediaQuery } from './useMediaQuery'

export function useColorScheme() {
  const systemDark = useMediaQuery('(prefers-color-scheme: dark)')
  const theme = ref<string>()
  let observer: MutationObserver | undefined

  onMounted(() => {
    const root = document.documentElement
    if (!root) return
    const sync = () => {
      theme.value = root.dataset.theme
    }
    sync()
    observer = new MutationObserver(sync)
    observer.observe(root, { attributes: true, attributeFilter: ['data-theme'] })
  })
  onUnmounted(() => observer?.disconnect())

  return computed(() => theme.value === 'light' || theme.value === 'dark'
    ? theme.value
    : systemDark.value ? 'dark' : 'light')
}
