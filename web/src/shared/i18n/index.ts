import { readonly, ref, shallowRef } from 'vue'

import { defaultLocale, interpolate, isLocale, languageTags, preferredLocale } from './locale'
import type { Locale } from './locale'
import type en_US from './locales/en_US.json'

export { localeOptions } from './locale'

export type MessageKey = keyof typeof en_US

type Catalog = Record<MessageKey, string>

const loaders: Record<Locale, () => Promise<{ default: Catalog }>> = {
  en_US: () => import('./locales/en_US.json'),
  zh_CN: () => import('./locales/zh_CN.json'),
  zh_HK: () => import('./locales/zh_HK.json'),
}
const catalogs: Partial<Record<Locale, Promise<Catalog | undefined>>> = {}
const storageKey = 'shinona.locale'
const current = ref<Locale>(defaultLocale)
const catalog = shallowRef<Partial<Catalog>>({})
let loadToken = 0

export const locale = readonly(current)

export function languageTag() {
  return languageTags[current.value]
}

export function t(key: MessageKey, values: Record<string, string | number> = {}): string {
  return interpolate(catalog.value[key] ?? key, values)
}

function loadCatalog(value: Locale) {
  return catalogs[value] ??= loaders[value]().then(({ default: messages }) => messages).catch(() => {
    delete catalogs[value]
    return undefined
  })
}

function applyLocale(value: Locale, messages: Catalog) {
  document.documentElement.lang = languageTags[value]
  catalog.value = messages
  current.value = value
}

export async function initializeLocale(): Promise<void> {
  const token = ++loadToken
  document.documentElement.lang = languageTag()
  let saved: string | null = null
  try {
    saved = window.localStorage.getItem(storageKey)
  } catch {
    // Browsers may block access to storage.
  }
  let next = isLocale(saved) ? saved : preferredLocale(navigator.languages)
  let messages = await loadCatalog(next)
  if (!messages && next !== defaultLocale && token === loadToken) {
    next = defaultLocale
    messages = await loadCatalog(next)
  }
  if (messages && token === loadToken) applyLocale(next, messages)
}

export async function setLocale(value: string): Promise<void> {
  if (!isLocale(value)) return
  const token = ++loadToken
  const messages = await loadCatalog(value)
  if (!messages || token !== loadToken) return
  applyLocale(value, messages)
  try {
    window.localStorage.setItem(storageKey, value)
  } catch {
    // The selected language still applies to this page.
  }
}
