import { expect, it } from 'vite-plus/test'

import en from '../src/shared/i18n/locales/en_US.json'
import zhCN from '../src/shared/i18n/locales/zh_CN.json'
import zhHK from '../src/shared/i18n/locales/zh_HK.json'

const namespaces = /^(?:pinAgents\.chatops\.|webPush\.|notifications\.(?:email|resend|smtp|invalidSmtp|kind(?:Smtp|Resend))|systemMessage\.(?:badgeChatOps|chatOpsSender))/u

it('localizes Phase 4 fields, status messages and accessible labels with the same placeholders', () => {
  const keys = (Object.keys(en) as Array<keyof typeof en>).filter(key => namespaces.test(key))
  const placeholders = (message: string) => message.match(/\{\w+\}/gu)?.sort() ?? []
  for (const catalog of [zhCN, zhHK]) {
    expect(Object.keys(catalog).filter(key => namespaces.test(key)).sort()).toEqual([...keys].sort())
    for (const key of keys) {
      expect(catalog[key].trim(), key).not.toBe('')
      expect(placeholders(catalog[key]), key).toEqual(placeholders(en[key]))
    }
  }
  expect(placeholders(en['systemMessage.chatOpsSender'])).toEqual(['{sender}'])
  expect(placeholders(en['webPush.lastUsed'])).toEqual(['{time}'])
  expect(placeholders(en['pinAgents.chatops.rotateConfirm'])).toEqual(['{name}'])
})
