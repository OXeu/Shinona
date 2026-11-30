import { onMounted, onUnmounted, ref } from 'vue'

export function useMediaQuery(query: string) {
  const read = () => typeof window !== 'undefined' && typeof window.matchMedia === 'function'
    ? window.matchMedia(query)
    : undefined
  let media = read()
  const matches = ref(media?.matches ?? false)

  function sync() {
    matches.value = media?.matches ?? false
  }

  onMounted(() => {
    media ??= read()
    sync()
    media?.addEventListener('change', sync)
  })

  onUnmounted(() => media?.removeEventListener('change', sync))
  return matches
}
