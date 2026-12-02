import { decodeBase64, encodeBase64 } from '../../shared/base64'
import type { PreviewAccess } from './previewApi'

const strictSandbox = 'allow-scripts allow-forms allow-downloads allow-popups'
const encodedSeparator = /%2f|%5c/i

function parseURL(input: string, base: string) {
  try {
    return new URL(input, base)
  } catch {
    return undefined
  }
}

function accessLocation(mode: PreviewAccess['mode'], accessUrl: string, appOrigin: string) {
  if (!accessUrl) return
  const url = parseURL(accessUrl, appOrigin)
  if (!url || !['https:', 'http:'].includes(url.protocol) || url.username || url.password) return

  if (mode === 'sandboxed_proxy') {
    if (url.origin !== appOrigin || url.pathname.startsWith('/api/preview/v1/') && !encodedSeparator.test(url.pathname)) return url
  }
  if ((mode === 'isolated_origin' || mode === 'e2b_native') && url.origin !== appOrigin) return url
}

export function previewFrame(mode: PreviewAccess['mode'], accessUrl: string, input: string, appOrigin: string) {
  const url = accessLocation(mode, accessUrl, appOrigin)
  if (!url) return
  const path = input.trim() || '/'
  if (!path.startsWith('/') || path.startsWith('//')) return
  const pathOnly = path.split(/[?#]/, 1)[0] ?? ''
  if (pathOnly.includes('\\')) return
  const target = parseURL(path, appOrigin)
  if (!target || target.origin !== appOrigin || encodedSeparator.test(target.pathname)) return

  // Keep the access URL's path prefix and signed query parameters.
  if (target.pathname !== '/') url.pathname = url.pathname.replace(/\/$/, '') + target.pathname
  if (target.search) {
    if ([...target.searchParams.keys()].some((key) => url.searchParams.has(key))) return
    url.search += url.search ? '&' + target.search.slice(1) : target.search
  }
  if (target.hash) url.hash = target.hash

  return {
    url: url.href,
    sandbox: mode === 'sandboxed_proxy' ? strictSandbox : strictSandbox + ' allow-same-origin',
  }
}

export function previewTabFragment(url: string) {
  // Keep the signed URL's percent escapes intact through router fragment decoding.
  return '#' + encodeBase64(new TextEncoder().encode(url))
}

export function previewFrameFromFragment(fragment: string, appOrigin: string) {
  try {
    const url = new TextDecoder().decode(decodeBase64(fragment.slice(1)))
    return previewFrame('sandboxed_proxy', url, '/', appOrigin)
  } catch {
    return undefined
  }
}
