import { expect, it } from 'vite-plus/test'

import { decodeEmailTarget, encodeEmailTarget, isEmailAddress, normalizeSmtpEndpoint } from '../src/features/notifications/emailTarget'

const addresses = { from: 'alerts@example.test', to: 'operator@example.test' }

it('serializes email addresses as JSON, omitting a blank username', () => {
  const encoded = encodeEmailTarget({ from: ' ' + addresses.from, to: addresses.to + ' ', username: '  ' })
  expect(JSON.parse(encoded)).toEqual(addresses)
  expect(decodeEmailTarget(encoded)).toEqual({ ...addresses, username: '' })
})

it('round trips a custom SMTP username', () => {
  const encoded = encodeEmailTarget({ ...addresses, username: ' relay/account ' })
  expect(JSON.parse(encoded)).toEqual({ ...addresses, username: 'relay/account' })
  expect(decodeEmailTarget(encoded)).toEqual({ ...addresses, username: 'relay/account' })
})

it('reads legacy pipe targets and tolerates invalid saved targets', () => {
  expect(decodeEmailTarget(` ${addresses.from} | ${addresses.to} `)).toEqual({ ...addresses, username: '' })
  expect(decodeEmailTarget(addresses.to)).toEqual({ from: '', to: addresses.to, username: '' })
  expect(decodeEmailTarget('{invalid')).toEqual({ from: '', to: '', username: '' })
  expect(decodeEmailTarget('{"from":false,"to":"recipient@example.test"}')).toEqual({
    from: '', to: 'recipient@example.test', username: '',
  })
})

it('accepts sender and recipient addresses and rejects obvious malformed input', () => {
  expect(isEmailAddress('alerts+daily@example.test')).toBe(true)
  expect(isEmailAddress('"team alerts"@example.test')).toBe(true)
  expect(isEmailAddress('ops@localhost')).toBe(true)
  for (const address of ['', 'operator', 'team @example.test', 'Example <team@example.test>', 'team@example.test\nother@example.test']) {
    expect(isEmailAddress(address)).toBe(false)
  }
})

it('recognizes equivalent SMTP endpoints and rejects invalid ports, schemes and paths', () => {
  expect(normalizeSmtpEndpoint(' SMTP.Example.test:587 ')).toBe('smtp://smtp.example.test:587')
  expect(normalizeSmtpEndpoint('smtp://smtp.example.test')).toBe('smtp://smtp.example.test:587')
  expect(normalizeSmtpEndpoint('smtps://[2001:db8::1]:465')).toBe('smtps://[2001:db8::1]:465')
  for (const endpoint of ['smtp.example.test:', 'smtp.example.test:0', 'smtp.example.test:65536',
    'https://smtp.example.test:443', 'smtp://user@smtp.example.test', 'smtp.example.test:587/path']) {
    expect(normalizeSmtpEndpoint(endpoint)).toBeUndefined()
  }
})
