import { expect, it } from 'vite-plus/test'

import { messageFor } from '../src/shared/errors'
import { HttpError } from '../src/shared/http'
import en from '../src/shared/i18n/locales/en_US.json'
import zhCN from '../src/shared/i18n/locales/zh_CN.json'
import zhHK from '../src/shared/i18n/locales/zh_HK.json'

const catalogs: Record<string, string>[] = [en, zhCN, zhHK]
const forwardingKeys = [
  'portPreview.heading',
  'portPreview.detectedPorts',
  'portPreview.manual',
  'portPreview.copyUrl',
  'portPreview.copiedUrl',
  'portPreview.copyFailed',
  'portPreview.mode.direct_proxy',
]
const removedKeys = ['portPreview.frame', 'portPreview.go', 'portPreview.reload', 'portPreview.mode.sandboxed_proxy']
const errors = [
  ['INVALID_PREVIEW_PORT', 'portPreview.invalidPort'],
  ['PREVIEW_UNSUPPORTED', 'portPreview.unsupported'],
  ['SNAPSHOT_NOT_FOUND', 'snapshots.notFound'],
  ['SNAPSHOT_INVALID', 'snapshots.invalid'],
  ['SNAPSHOT_QUOTA', 'snapshots.quota'],
  ['SNAPSHOT_UNSUPPORTED', 'snapshots.unsupported'],
] as const

it.each(errors)('localizes the %s error in every catalog', (code, key) => {
  expect(messageFor(new HttpError(400, 'server error', code), 'snapshots.loadFailed')).toBe(key)
  for (const catalog of catalogs) expect(catalog[key]?.trim()).toBeTruthy()
})

it('has matching preview and snapshot keys and placeholders in all three catalogs', () => {
  const featureKeys = (catalog: Record<string, string>) =>
    Object.keys(catalog).filter((key) => /^(portPreview|snapshots)\./.test(key)).sort()
  const placeholders = (message: string | undefined) => message?.match(/\{\w+\}/g)?.sort() ?? []
  const keys = featureKeys(en)
  for (const catalog of catalogs) {
    expect(featureKeys(catalog)).toEqual(keys)
    for (const key of keys) {
      expect(catalog[key]?.trim()).toBeTruthy()
      expect(placeholders(catalog[key])).toEqual(placeholders(catalogs[0]?.[key]))
    }
    for (const key of forwardingKeys) expect(catalog[key]?.trim()).toBeTruthy()
    for (const key of removedKeys) expect(catalog).not.toHaveProperty(key)
    expect(placeholders(catalog['portPreview.forwardPort'])).toEqual(['{port}'])
    expect(placeholders(catalog['portPreview.openPort'])).toEqual(['{port}'])
    expect(placeholders(catalog['snapshots.confirmApply'])).toEqual(['{name}'])
    expect(placeholders(catalog['snapshots.confirmDelete'])).toEqual(['{name}'])
  }
})
