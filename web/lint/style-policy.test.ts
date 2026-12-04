import assert from 'node:assert/strict'
import test from 'node:test'
import { checkStylePolicy } from '../../.tmp/common/tools/style-policy.ts'

const property = ['outline', 'offset'].join('-')
const camelCase = ['outline', 'Offset'].join('')

function violations(source: string, file: string) {
  return checkStylePolicy(source, file).map((error) => Number(error.split(':')[1]))
}

test('the shared stylesheet policy rejects offsets and allows outlines, comments, and selectors', () => {
  const css = `/* ${property}: 2px */
.${property}:focus-visible {
  outline: 2px solid;
  ${property.toUpperCase()} /* folded name */ : 2px;
  --${property}: 3px;
}`
  assert.deepEqual(violations(css, 'example.css'), [4])
})

test('the shared policy checks Vue inline styles, bindings, and Less blocks', () => {
  const source = `<template>
    <UiBox style="${property}: 2px"/>
    <UiBox :style="{ ${camelCase}: '2px' }"/>
    <UiBox :style="'${property}: 2px'"/>
    <UiBox :style="{ outline: '2px solid' }"/>
  </template>
  <style lang="less" scoped>
  @offset: 2px;
  button { &:focus { ${property}: @offset; } }
  </style>`
  assert.deepEqual(violations(source, 'Example.vue'), [2, 3, 4, 9])
})

test('the shared policy checks TypeScript style objects, assignments, and setProperty', () => {
  const source = `
    const style = { '${property}': '2px' }
    element.style.${camelCase} = '2px'
    element.style.setProperty('${property}', '2px')
    element.style.outline = '2px solid'
  `
  assert.deepEqual(violations(source, 'example.ts'), [2, 3, 4])
})
