import assert from 'node:assert/strict'
import test from 'node:test'

import {
  SYSTEM_MESSAGE_COLLAPSE_CHARS,
  collapsedSystemSummary,
  shouldCollapseSystemText,
  systemMessageIcon,
  systemMessageMetaItems,
  systemMessageTone,
} from '../src/features/sessions/systemMessage.ts'
import { interpolate } from '../src/shared/i18n/locale.ts'
import en_US from '../src/shared/i18n/locales/en_US.json' with { type: 'json' }

const metaItems = (message) => systemMessageMetaItems(message, (key, values) => interpolate(en_US[key], values))

test('only text above the collapse threshold is collapsible', () => {
  assert.equal(SYSTEM_MESSAGE_COLLAPSE_CHARS, 420)
  const text = 'x'.repeat(SYSTEM_MESSAGE_COLLAPSE_CHARS)
  assert.equal(shouldCollapseSystemText(` \n${text}\r\n `), false)
  assert.equal(shouldCollapseSystemText(`${text}x`), true)
  assert.equal(shouldCollapseSystemText(' '.repeat(421)), false)
})

test('a summary uses the first nonempty line and trims whitespace', () => {
  assert.equal(collapsedSystemSummary('\r\n  \r\n First line \r\nSecond line'), 'First line')
  assert.equal(collapsedSystemSummary(' \n\t\r\n'), '')
  assert.equal(collapsedSystemSummary('x'.repeat(180)), 'x'.repeat(180))
})

test('long summaries fit within 180 characters including the ellipsis', () => {
  const prefix = 'x'.repeat(178)
  assert.equal(collapsedSystemSummary(`${prefix}✓ remainder`), `${prefix}✓…`)
  assert.equal(collapsedSystemSummary(`${prefix}🙂 remainder`), `${prefix}🙂…`)
  assert.equal(collapsedSystemSummary(`${prefix}  remainder`), `${prefix}…`)
})

test('system message kinds map to the corresponding icon and tone', () => {
  const kinds = [
    ['webhook', 'webhook-line', 'webhook'],
    ['webhook-destroyed', 'alarm-warning-line', 'warning'],
    ['a2a', 'links-line', 'a2a'],
    ['chatops', 'chat-1-line', 'chatops'],
    ['notice', 'notification-3-line', 'notice'],
    ['future-kind', 'notification-3-line', 'notice'],
  ]
  for (const [kind, icon, tone] of kinds) {
    assert.equal(systemMessageIcon({ kind }), icon)
    assert.equal(systemMessageTone({ kind }), tone)
  }
})

test('webhook metadata includes request details and call limits', () => {
  assert.deepEqual(metaItems({
    kind: 'webhook', method: 'POST', path: '/hook', contentType: 'application/json', callCount: 1, maxCalls: 1,
  }), ['POST', '/hook', 'application/json', '1/1'])
  assert.deepEqual(metaItems({ kind: 'webhook', callCount: 0, maxCalls: 4 }), ['0/4'])
  assert.deepEqual(metaItems({ kind: 'webhook', callCount: 3, maxCalls: 0 }), ['3/∞'])
  assert.deepEqual(metaItems({ kind: 'webhook', callCount: 3 }), ['3/∞'])
})

test('metadata preserves A2A identifiers and omits absent fields', () => {
  assert.deepEqual(metaItems({ kind: 'a2a', callerAgentId: 'agent-12', taskId: 'task-93' }), ['agent-12', 'task-93'])
  assert.deepEqual(metaItems({ kind: 'notice', method: '' }), [])
  assert.deepEqual(metaItems({ kind: 'webhook', maxCalls: 1 }), [])
})

test('ChatOps messages show the originating provider and sender ID', () => {
  assert.deepEqual(metaItems({ kind: 'chatops', source: 'feishu', caller: 'ou_123' }), ['Feishu', 'Sender: ou_123'])
  assert.deepEqual(metaItems({ kind: 'chatops', source: 'telegram' }), ['Telegram'])
  assert.deepEqual(metaItems({ kind: 'chatops', source: 'another-im' }), ['another-im'])
  assert.deepEqual(metaItems({ kind: 'chatops' }), [])
})
