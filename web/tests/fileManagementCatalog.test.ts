import { expect, it } from 'vite-plus/test'

import { messageFor } from '../src/shared/errors'
import { HttpError } from '../src/shared/http'
import en from '../src/shared/i18n/locales/en_US.json'
import zhCN from '../src/shared/i18n/locales/zh_CN.json'
import zhHK from '../src/shared/i18n/locales/zh_HK.json'

const errors = [
  ['FILE_TOO_LARGE', 'repository.fileTooLarge'],
  ['INVALID_ARCHIVE', 'repository.invalidArchive'],
  ['ARTIFACT_EXPIRED', 'artifact.expired'],
  ['ARTIFACT_NOT_FOUND', 'artifact.notFound'],
  ['ARTIFACT_INVALID', 'artifact.invalid'],
] as const

it.each(errors)('maps %s to a translated message in every catalog', (code, key) => {
  expect(messageFor(new HttpError(400, 'server error', code), 'repository.previewFailed')).toBe(key)
  for (const catalog of [en, zhCN, zhHK]) expect(catalog[key].trim()).not.toBe('')
})

it('keeps the path and filename placeholders in every locale', () => {
  for (const catalog of [en, zhCN, zhHK]) {
    expect(catalog['repository.deleteConfirm']).toContain('{path}')
    for (const key of ['artifact.previewNamed', 'repository.downloadNamed', 'repository.deleteNamed', 'repository.editNamed'] as const) {
      expect(catalog[key]).toContain('{name}')
    }
  }
})
