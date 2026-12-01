import assert from 'node:assert/strict'
import test from 'node:test'
import { fileURLToPath, URL } from 'node:url'
import { build } from 'esbuild'
import { computed } from 'vue'

import { interpolate, isLocale, localeOptions, preferredLocale } from '../src/shared/i18n/locale.ts'
import en_US from '../src/shared/i18n/locales/en_US.json' with { type: 'json' }
import zh_CN from '../src/shared/i18n/locales/zh_CN.json' with { type: 'json' }
import zh_HK from '../src/shared/i18n/locales/zh_HK.json' with { type: 'json' }

const tokens = (message) => [...message.matchAll(/\{\w+\}/gu)].map(([token]) => token).sort()
const catalogs = { en_US, zh_CN, zh_HK }

test('all supported locales have matching, nonempty messages and interpolation tokens', () => {
  const keys = Object.keys(en_US).sort()
  assert.deepEqual(localeOptions.map(({ value }) => value), Object.keys(catalogs))
  for (const [locale, catalog] of Object.entries(catalogs)) {
    assert.deepEqual(Object.keys(catalog).sort(), keys, locale)
    for (const [key, message] of Object.entries(catalog)) {
      assert.ok(message.trim(), `${locale}: ${key} is empty`)
      assert.deepEqual(tokens(message), tokens(en_US[key]), `${locale}: ${key}`)
    }
  }
})

test('browser languages resolve by preference, script and region', () => {
  assert.equal(preferredLocale(['fr-CA', 'en-GB', 'zh-HK']), 'en_US')
  assert.equal(preferredLocale(['zh-HK', 'zh-CN']), 'zh_HK')
  assert.equal(preferredLocale(['zh-Hant', 'en-US']), 'zh_HK')
  assert.equal(preferredLocale(['zh-TW']), 'zh_HK')
  assert.equal(preferredLocale(['yue-HK']), 'zh_HK')
  assert.equal(preferredLocale(['zh-Hans-HK']), 'zh_CN')
  assert.equal(preferredLocale(['zh_CN']), 'zh_CN')
  assert.equal(preferredLocale(['zh']), 'zh_CN')
  assert.equal(preferredLocale(['@@', 'fr-FR']), 'en_US')
  assert.equal(preferredLocale([]), 'en_US')
  assert.equal(isLocale('zh_HK'), true)
  assert.equal(isLocale('zh-HK'), false)
  assert.equal(isLocale('toString'), false)
})

test('interpolation preserves user-supplied content and accepts numbers', () => {
  assert.equal(interpolate(zh_HK['sessions.showAll'], { count: 0 }), '顯示全部 0 項')
  assert.equal(
    interpolate(zh_CN['sessions.archiveConfirm'], { title: '{custom} & 日志' }),
    '归档“{custom} & 日志”并从导航中隐藏？',
  )
})

const moduleUrl = (source) => `data:text/javascript,${encodeURIComponent(source)}`

async function localeFixture(testContext, { saved = null, languages = ['en-US'] } = {}) {
  const document = { documentElement: { lang: '' } }
  const localStorage = { getItem: testContext.mock.fn(() => saved), setItem: testContext.mock.fn() }
  const pending = Object.fromEntries(Object.keys(catalogs).map((value) => [value, Promise.withResolvers()]))
  const loadTestCatalog = testContext.mock.fn(async (value) => {
    if (await pending[value].promise) return catalogs[value]
    throw new Error(`Catalog ${value} unavailable`)
  })
  const globals = { document, window: { localStorage }, navigator: { languages }, loadTestCatalog }
  for (const [name, value] of Object.entries(globals)) {
    const original = Object.getOwnPropertyDescriptor(globalThis, name)
    Object.defineProperty(globalThis, name, { configurable: true, value })
    testContext.after(() => {
      if (original) Object.defineProperty(globalThis, name, original)
      else Reflect.deleteProperty(globalThis, name)
    })
  }

  const { outputFiles } = await build({
    entryPoints: [fileURLToPath(new URL('../src/shared/i18n/index.ts', import.meta.url))],
    platform: 'node',
    format: 'esm',
    bundle: true,
    write: false,
    plugins: [{
      name: 'test-locale-catalogs',
      setup(plugin) {
        plugin.onResolve({ filter: /^vue$/ }, () => ({ path: import.meta.resolve('vue'), external: true }))
        plugin.onResolve({ filter: /^\.\/locales\/\w+\.json$/ }, ({ kind, path }) => {
          assert.equal(kind, 'dynamic-import')
          const value = path.slice('./locales/'.length, -'.json'.length)
          const source = `export default await globalThis.loadTestCatalog(${JSON.stringify(value)})`
          return { path: `${moduleUrl(source)}#${encodeURIComponent(testContext.name)}`, external: true }
        })
      },
    }],
  })
  const i18n = await import(moduleUrl(outputFiles[0].text))
  return { ...i18n, document, localStorage, loadTestCatalog, pending }
}

test('initializing the default locale updates translations that were read before loading', async (ctx) => {
  const { document, initializeLocale, locale, loadTestCatalog, localStorage, pending, t } = await localeFixture(ctx)
  const label = computed(() => t('common.language'))
  assert.equal(label.value, 'common.language')
  assert.equal(loadTestCatalog.mock.callCount(), 0)
  const initializing = initializeLocale()
  assert.equal(document.documentElement.lang, 'en-US')
  assert.equal(label.value, 'common.language')
  pending.en_US.resolve(true)
  await initializing
  assert.equal(locale.value, 'en_US')
  assert.equal(label.value, en_US['common.language'])
  assert.equal(t('sessions.showAll', { count: 2 }), interpolate(en_US['sessions.showAll'], { count: 2 }))
  assert.deepEqual(loadTestCatalog.mock.calls.map(({ arguments: args }) => args), [['en_US']])
  assert.equal(localStorage.setItem.mock.callCount(), 0)
})

test('locale switches apply and persist only the latest valid selection', async (ctx) => {
  const { document, initializeLocale, languageTag, locale, loadTestCatalog, localStorage, pending, setLocale, t } =
    await localeFixture(ctx, { saved: 'en_US', languages: ['zh-HK'] })
  pending.en_US.resolve(true)
  await initializeLocale()
  assert.equal(locale.value, 'en_US')

  const slow = setLocale('zh_CN')
  const fast = setLocale('zh_HK')
  const repeated = setLocale('zh_HK')
  await setLocale('zh-HK')
  assert.equal(t('common.language'), en_US['common.language'])
  pending.zh_HK.resolve(true)
  await Promise.all([fast, repeated])
  pending.zh_CN.resolve(true)
  await slow

  assert.equal(locale.value, 'zh_HK')
  assert.equal(document.documentElement.lang, languageTag())
  assert.equal(t('common.language'), zh_HK['common.language'])
  assert.deepEqual(localStorage.setItem.mock.calls.map(({ arguments: args }) => args), [['shinona.locale', 'zh_HK']])

  await setLocale('zh_CN')
  assert.equal(locale.value, 'zh_CN')
  assert.equal(document.documentElement.lang, 'zh-CN')
  assert.equal(t('common.language'), zh_CN['common.language'])
  assert.deepEqual(loadTestCatalog.mock.calls.map(({ arguments: args }) => args).sort(), [['en_US'], ['zh_CN'], ['zh_HK']])
})

test('a failed startup catalog falls back to English and a failed switch preserves it', async (ctx) => {
  const { document, initializeLocale, languageTag, locale, loadTestCatalog, localStorage, pending, setLocale, t } =
    await localeFixture(ctx, { languages: ['zh-CN'] })
  pending.zh_CN.resolve(false)
  pending.en_US.resolve(true)
  await initializeLocale()
  assert.deepEqual(loadTestCatalog.mock.calls.map(({ arguments: args }) => args), [['zh_CN'], ['en_US']])
  assert.equal(locale.value, 'en_US')
  assert.equal(document.documentElement.lang, languageTag())
  assert.equal(t('common.language'), en_US['common.language'])

  pending.zh_HK.resolve(false)
  await setLocale('zh_HK')
  assert.equal(locale.value, 'en_US')
  assert.equal(document.documentElement.lang, languageTag())
  assert.equal(t('common.language'), en_US['common.language'])
  assert.equal(localStorage.setItem.mock.callCount(), 0)
})
