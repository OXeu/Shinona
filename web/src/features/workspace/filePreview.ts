export type FilePreviewKind = 'image' | 'pdf' | 'csv' | 'markdown' | 'source'

export interface PreviewText {
  text: string
  truncated: boolean
}

const imageExtension = /\.(?:png|jpe?g|webp|gif|avif|bmp|ico)$/iu
const imageType = /^image\/(?:png|jpeg|webp|gif|avif|bmp|x-icon|vnd\.microsoft\.icon)$/u
const textLimit = 256 * 1024

export function filePreviewKind(name: string, mediaType?: string): FilePreviewKind | undefined {
  const type = mediaType?.split(';', 1)[0]?.trim().toLowerCase()
  if (/\.svgz?$/iu.test(name) || type === 'image/svg+xml') return 'source'
  if (imageExtension.test(name) || imageType.test(type ?? '')) return 'image'
  if (/\.pdf$/iu.test(name) || type === 'application/pdf') return 'pdf'
  if (/\.csv$/iu.test(name) || type === 'text/csv') return 'csv'
  if (/\.(?:md|markdown)$/iu.test(name) || type === 'text/markdown') return 'markdown'
  if (!type || type.startsWith('text/') || /^application\/(?:json|[^/]+\+json)$/u.test(type) || /\.(?:json|txt|log)$/iu.test(name)) {
    return 'source'
  }
}

function containsBinary(text: string) {
  for (const character of text) {
    const code = character.charCodeAt(0)
    if (code < 32 && !'\t\n\r\f\x1b'.includes(character)) return true
  }
  return false
}

export async function readPreviewText(response: Response): Promise<PreviewText | null> {
  const reader = response.body?.getReader()
  if (!reader) return { text: '', truncated: false }
  const decoder = new TextDecoder('utf-8', { fatal: true, ignoreBOM: true })
  let remaining = textLimit
  let text = ''
  let done = false
  try {
    while (true) {
      const chunk = await reader.read()
      done = chunk.done
      try {
        text += decoder.decode(chunk.value?.subarray(0, remaining), { stream: !done })
      } catch {
        return null
      }
      if (chunk.done) return containsBinary(text) ? null : { text, truncated: false }
      if (chunk.value.length > remaining) return containsBinary(text) ? null : { text, truncated: true }
      remaining -= chunk.value.length
    }
  } finally {
    if (!done) await reader.cancel().catch(() => undefined)
    reader.releaseLock()
  }
}

export async function readPreviewPdf(response: Response) {
  const blob = await response.blob()
  // Serve a verified PDF MIME type from a blob URL, including for servers that return octet-stream.
  if (await blob.slice(0, 5).text() !== '%PDF-') return undefined
  return blob.slice(0, blob.size, 'application/pdf')
}
