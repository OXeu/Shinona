import assert from 'node:assert/strict'
import { test } from 'node:test'
import { Linter } from 'eslint'
import vueParser from 'vue-eslint-parser'

import { singleEventStatement } from './template-policy.ts'

test('Vue event handlers allow one operation and report inline statement lists', () => {
  const source = `<template>
    <UiButton @click="choose(item, close)" />
    <UiButton @click="close(); choose(item)" />
    <UiButton @click="close();
                      choose(item)" />
    <UiButton @click="() => { close(); choose(item) }" />
    <UiButton @click="(close(), choose(item))" />
    <UiButton @click="value = item" />
    <UiButton @click="submit" />
  </template>`
  const messages = new Linter().verify(source, [{
    files: ['**/*.vue'],
    languageOptions: { parser: vueParser },
    plugins: { shinona: { rules: { 'single-event-statement': singleEventStatement } } },
    rules: { 'shinona/single-event-statement': 'error' },
  }], { filename: 'Example.vue' })
  assert.deepEqual(messages.map(({ line, messageId }) => [line, messageId]), [
    [3, 'multiple'], [4, 'multiple'], [6, 'multiple'], [7, 'multiple'],
  ])
})
