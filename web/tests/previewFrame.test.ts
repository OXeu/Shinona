import { expect, it } from 'vitest'

import { previewFrame, previewFrameFromFragment, previewTabFragment } from '../src/features/workspace/previewFrame'

const origin = 'https://shinona.example.test'
const proxyUrl = '/api/preview/v1/access-token/'
const strictSandbox = 'allow-scripts allow-forms allow-downloads allow-popups'

it('uses an opaque iframe origin for proxied preview content', () => {
  expect(previewFrame('sandboxed_proxy', proxyUrl, '/', origin)).toEqual({
    url: origin + proxyUrl,
    sandbox: strictSandbox,
  })
  expect(previewFrame('sandboxed_proxy', 'https://preview.example.test/', '/', origin)?.sandbox).toBe(strictSandbox)
})

it.each(['isolated_origin', 'e2b_native'] as const)('allows same-origin operations for an isolated %s frame', (mode) => {
  expect(previewFrame(mode, 'https://preview.example.test/', '/dashboard', origin)).toEqual({
    url: 'https://preview.example.test/dashboard',
    sandbox: strictSandbox + ' allow-same-origin',
  })
  expect(previewFrame(mode, proxyUrl, '/', origin)).toBeUndefined()
  expect(previewFrame(mode, origin + proxyUrl, '/', origin)).toBeUndefined()
})

it('keeps the proxy prefix and preserves signed query bytes when opening paths', () => {
  const base = proxyUrl + '?token=first%2f+second'
  const frame = previewFrame('sandboxed_proxy', base, '/dashboard/../reports?tab=logs#tail', origin)
  expect(frame?.url).toBe(origin + proxyUrl + 'reports?token=first%2f+second&tab=logs#tail')
  expect(previewFrame('sandboxed_proxy', base, '/../../reports', origin)?.url).toBe(origin + proxyUrl + 'reports?token=first%2f+second')
  expect(previewFrame('sandboxed_proxy', base, '/reports?%74oken=replacement', origin)).toBeUndefined()
  expect(previewFrame('sandboxed_proxy', frame?.url ?? '', '/', origin)).toEqual(frame)
})

it('preserves the signed URL in a new tab and reapplies the strict sandbox', () => {
  const url = origin + proxyUrl + 'reports?token=first%2f+second&tab=logs#tail'
  const fragment = previewTabFragment(url)
  expect(previewFrameFromFragment(decodeURIComponent(decodeURIComponent(fragment)), origin)).toEqual({ url, sandbox: strictSandbox })
  expect(previewFrameFromFragment('#%%%', origin)).toBeUndefined()
  expect(previewFrameFromFragment(previewTabFragment(origin + '/settings'), origin)).toBeUndefined()
})

it.each(['https://outside.test/', '//outside.test/', '/\\outside.test/', '/..%2fdashboard', '/%5cdashboard'])(
  'rejects a path with an external authority or encoded separator (%s)',
  (path) => expect(previewFrame('sandboxed_proxy', proxyUrl, path, origin)).toBeUndefined(),
)

it.each(['javascript:alert(1)', 'https://username@preview.example.test/', '/settings', '/api/preview/v10/token'])(
  'rejects a preview URL outside the allowed protocols and same-origin prefix (%s)',
  (url) => expect(previewFrame('sandboxed_proxy', url, '/', origin)).toBeUndefined(),
)
