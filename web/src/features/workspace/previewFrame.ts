import type { PreviewAccess } from './previewApi'

const proxyPrefix = '/api/preview/v1/'
const invalidPathCharacter = /[\\\t\n\r]|%2f|%5c/i
const absoluteHTTP = /^https?:\/\/[^/]/i

function parseURL(input: string, base: string) {
  try {
    return new URL(input, base)
  } catch {
    return undefined
  }
}

function accessLocation(mode: PreviewAccess['mode'], accessUrl: string, appOrigin: string) {
  const location = accessUrl.trim()
  const absolute = absoluteHTTP.test(location)
  const relative = mode === 'direct_proxy' && location.startsWith('/') && !location.startsWith('//')
  if ((!absolute && !relative) || /[\\\t\n\r]/.test(location.split(/[?#]/, 1)[0] ?? '')) return
  const url = parseURL(location, appOrigin)
  if (!url || (url.protocol !== 'https:' && url.protocol !== 'http:') || url.username || url.password) return

  if (mode === 'direct_proxy') {
    if (url.origin === appOrigin && url.pathname.startsWith(proxyPrefix) && !invalidPathCharacter.test(url.pathname)) return url
  }
  if ((mode === 'isolated_origin' || mode === 'e2b_native') && url.origin !== appOrigin) return url
}

export function previewTargetUrl(mode: PreviewAccess['mode'], accessUrl: string, input: string, appOrigin: string): string | undefined {
  const url = accessLocation(mode, accessUrl, appOrigin)
  if (!url) return
  const suffix = input.trim()
  const path = /^[?#]/.test(suffix) ? '/' + suffix : suffix || '/'
  if (!path.startsWith('/') || path.startsWith('//') || invalidPathCharacter.test(path.split(/[?#]/, 1)[0] ?? '')) return
  const target = parseURL(path, appOrigin)
  if (!target || target.origin !== appOrigin) return

  // Keep the access URL's path prefix and signed query parameters.
  if (target.pathname !== '/') url.pathname = url.pathname.replace(/\/$/, '') + target.pathname
  if (target.search) {
    if ([...target.searchParams.keys()].some((key) => url.searchParams.has(key))) return
    url.search += url.search ? '&' + target.search.slice(1) : target.search
  }
  if (target.hash) url.hash = target.hash

  return url.href
}
