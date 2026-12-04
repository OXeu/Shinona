import { expect, it } from 'vite-plus/test'

import { previewTargetUrl } from '../src/features/workspace/previewFrame'

const origin = 'https://shinona.example.test'
const proxyUrl = '/api/preview/v1/sessions/session/ports/5173/'

it('resolves both relative and absolute direct proxy URLs', () => {
  expect(previewTargetUrl('direct_proxy', proxyUrl, '/', origin)).toBe(origin + proxyUrl)
  expect(previewTargetUrl('direct_proxy', origin + proxyUrl, '/assets/main.js', origin)).toBe(origin + proxyUrl + 'assets/main.js')
})

it.each(['isolated_origin', 'e2b_native'] as const)('uses the external HTTP or HTTPS endpoint for %s', (mode) => {
  expect(previewTargetUrl(mode, 'https://preview.example.test/', '/dashboard', origin)).toBe('https://preview.example.test/dashboard')
  expect(previewTargetUrl(mode, 'http://preview.example.test/start', '/dashboard', origin))
    .toBe('http://preview.example.test/start/dashboard')
  expect(previewTargetUrl(mode, proxyUrl, '/', origin)).toBeUndefined()
  expect(previewTargetUrl(mode, origin + proxyUrl, '/', origin)).toBeUndefined()
  expect(previewTargetUrl(mode, '//preview.example.test/', '/', origin)).toBeUndefined()
})

it('normalizes paths within the proxy prefix', () => {
  expect(previewTargetUrl('direct_proxy', proxyUrl, '/dashboard/../reports?tab=logs#tail', origin))
    .toBe(origin + proxyUrl + 'reports?tab=logs#tail')
  expect(previewTargetUrl('direct_proxy', proxyUrl, '/../../reports', origin)).toBe(origin + proxyUrl + 'reports')
})

it('preserves signed query bytes and appends path, query, and hash', () => {
  const endpoint = 'https://preview.example.test/preview/token/?sig=first%2f+second#existing'
  const mode = 'isolated_origin'
  expect(previewTargetUrl(mode, endpoint, '  ', origin)).toBe(endpoint)
  expect(previewTargetUrl(mode, endpoint, '/reports?tab=logs#tail', origin))
    .toBe('https://preview.example.test/preview/token/reports?sig=first%2f+second&tab=logs#tail')
  expect(previewTargetUrl(mode, endpoint, '?tab=logs#tail', origin))
    .toBe('https://preview.example.test/preview/token/?sig=first%2f+second&tab=logs#tail')
  expect(previewTargetUrl(mode, endpoint, '#tail', origin)).toBe(endpoint.replace('#existing', '#tail'))
  expect(previewTargetUrl(mode, endpoint, '/reports?%73ig=replacement', origin)).toBeUndefined()
})

it.each(['https://outside.test/', '//outside.test/', '/\\outside.test/', '/..%2fdashboard', '/%5cdashboard', '/%2f/../reports'])(
  'rejects a path with an external authority or encoded separator (%s)',
  (path) => expect(previewTargetUrl('direct_proxy', proxyUrl, path, origin)).toBeUndefined(),
)

it.each([
  '',
  'javascript:alert(1)',
  'https://username@shinona.example.test' + proxyUrl,
  'https://outside.test' + proxyUrl,
  '//shinona.example.test' + proxyUrl,
  '/settings',
  '/api/preview/v10/token',
  '/api/preview/v1/%2fsessions',
  '/api/preview/v1/../../../settings',
])(
  'rejects an invalid direct proxy URL (%s)',
  (url) => expect(previewTargetUrl('direct_proxy', url, '/', origin)).toBeUndefined(),
)
