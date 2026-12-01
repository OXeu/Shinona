import { onUnmounted, ref } from 'vue'
import type { Ref } from 'vue'

import { t } from '../../shared/i18n'
import { isSupportedImageType } from '../../shared/imageFiles'
import type { ImageAttachment } from './sessionApi'

export function useComposerAttachments(images: Ref<ImageAttachment[]>, busy: () => boolean, report: (message: string) => void) {
  const reading = ref(false)
  let disposed = false

  function paste(event: ClipboardEvent) {
    const files = Array.from(event.clipboardData?.files ?? []).filter((file) => file.type.startsWith('image/'))
    if (!files.length) return
    event.preventDefault()
    void attach(files)
  }

  function drop(event: DragEvent) {
    const files = Array.from(event.dataTransfer?.files ?? [])
    if (files.length) void attach(files)
  }

  function attachment(file: File): Promise<ImageAttachment> {
    return new Promise((resolve, reject) => {
      const reader = new FileReader()
      reader.onerror = () => reject(reader.error)
      reader.onload = () => {
        const data = typeof reader.result === 'string' ? reader.result.split(',')[1] : undefined
        if (data) resolve({ name: Array.from(file.name).slice(0, 180).join('') || 'image', mediaType: file.type, data })
        else reject(new Error('invalid image'))
      }
      reader.readAsDataURL(file)
    })
  }

  async function attach(files: File[]) {
    if (busy() || reading.value) return
    const total = images.value.reduce((bytes, image) => bytes + Math.floor(image.data.length * 3 / 4) -
      (image.data.endsWith('==') ? 2 : image.data.endsWith('=') ? 1 : 0), 0)
    if (files.length + images.value.length > 4 || total + files.reduce((bytes, file) => bytes + file.size, 0) > 4 * 1024 * 1024 ||
      files.some((file) => !isSupportedImageType(file.type) || file.size === 0)) {
      report(t('composer.invalidImages'))
      return
    }
    reading.value = true
    try {
      const next = await Promise.all(files.map(attachment))
      if (!disposed) {
        images.value = [...images.value, ...next]
        report('')
      }
    } catch {
      if (!disposed) report(t('composer.invalidImages'))
    } finally {
      reading.value = false
    }
  }

  function remove(index: number) {
    images.value = images.value.filter((_, position) => position !== index)
  }

  onUnmounted(() => {
    disposed = true
  })

  return { reading, paste, drop, attach, remove }
}
