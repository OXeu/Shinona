import type { IconName } from '../../shared/ui/icons'

export function fileIcon(name: string): IconName {
  if (/\.(c|cpp|css|go|html|java|jsx?|less|py|rs|sh|sql|tsx?|vue)$/iu.test(name)) return 'file-code-line'
  if (/\.(json|toml|xml|ya?ml)$/iu.test(name)) return 'braces-line'
  if (/\.md$/iu.test(name)) return 'markdown-line'
  if (/\.csv$/iu.test(name)) return 'file-excel-2-line'
  if (/\.pdf$/iu.test(name)) return 'file-pdf-2-line'
  if (/\.(avif|gif|ico|jpe?g|png|svg|webp)$/iu.test(name)) return 'image-line'
  return 'file-text-line'
}
