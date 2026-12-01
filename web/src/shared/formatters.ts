import { computed } from 'vue'

import { languageTag } from './i18n'

const number = computed(() => new Intl.NumberFormat(languageTag()))
const compact = computed(() => new Intl.NumberFormat(languageTag(), { notation: 'compact', maximumFractionDigits: 3 }))
const list = computed(() => new Intl.ListFormat(languageTag()))

export function formatNumber(value: number) {
  return number.value.format(value)
}

export function formatCompactTokens(tokens: number) {
  return compact.value.format(tokens)
}

export function formatList(values: string[]) {
  return list.value.format(values)
}

export function userInitials(name: string) {
  return name.slice(0, 2).toUpperCase()
}
