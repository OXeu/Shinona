import { afterEach, expect, it, vi } from 'vite-plus/test'

import {
  browserPushSubscription,
  serializePushSubscription,
  subscribeBrowserPush,
  supportsWebPush,
  unsubscribeBrowserPush,
  urlBase64ToUint8Array,
} from '../src/features/notifications/webPush'
import { webPushApi } from '../src/features/notifications/webPushApi'

afterEach(() => vi.unstubAllGlobals())

it('decodes an unpadded VAPID public key and URL-safe characters', () => {
  const publicKey = new Uint8Array(65)
  publicKey.set([4, 251, 255])
  expect(urlBase64ToUint8Array(Buffer.from(publicKey).toString('base64url'))).toEqual(publicKey)
  expect(urlBase64ToUint8Array('-_8')).toEqual(new Uint8Array([251, 255]))
  expect(urlBase64ToUint8Array('-_8=')).toEqual(new Uint8Array([251, 255]))
  expect(() => urlBase64ToUint8Array('!bad')).toThrow()
})

it('encodes encryption keys as raw base64url and includes the browser user agent', () => {
  vi.stubGlobal('navigator', { userAgent: 'Example browser' })
  const endpoint = 'https://push.example.test/device'
  const getKey = (name: PushEncryptionKeyName) => Uint8Array.from(name === 'p256dh' ? [251, 255] : [255]).buffer
  const body = serializePushSubscription({ endpoint, getKey } as PushSubscription)
  expect(body).toEqual({ endpoint, p256dh: '-_8', auth: '_w', userAgent: 'Example browser' })
  expect(() => serializePushSubscription({ endpoint, getKey: () => null } as unknown as PushSubscription)).toThrow()
})

it('registers the root service worker, replaces an unrelated endpoint, and can disable locally', async () => {
  const old = { endpoint: 'https://push.example.test/other-account', unsubscribe: vi.fn(async () => true) }
  const fresh = { endpoint: 'https://push.example.test/current-account', unsubscribe: vi.fn(async () => true) }
  const pushManager = {
    getSubscription: vi.fn(async () => old),
    subscribe: vi.fn(async () => fresh),
  }
  const registration = { active: { state: 'activated' }, pushManager }
  const serviceWorker = {
    register: vi.fn(async () => registration),
    getRegistration: vi.fn(async () => registration),
  }
  vi.stubGlobal('navigator', { serviceWorker })
  vi.stubGlobal('Notification', { requestPermission: vi.fn(async () => 'granted') })
  vi.stubGlobal('PushManager', class {})
  expect(supportsWebPush()).toBe(true)
  expect(await browserPushSubscription()).toBe(old)
  expect(serviceWorker.getRegistration).toHaveBeenCalledWith('/sw.js')
  const { signal } = new AbortController()
  expect(await subscribeBrowserPush('BA', null, signal)).toBe(fresh)
  expect(serviceWorker.register).toHaveBeenCalledWith('/sw.js')
  expect(old.unsubscribe).toHaveBeenCalledOnce()
  expect(pushManager.subscribe).toHaveBeenCalledWith({ userVisibleOnly: true, applicationServerKey: new Uint8Array([4]) })
  await unsubscribeBrowserPush(fresh as unknown as PushSubscription)
  expect(fresh.unsubscribe).toHaveBeenCalledOnce()
})

it('uses the prescribed Web Push REST methods and body shapes', async () => {
  const request = vi.fn<(url: string, init: RequestInit) => Promise<Response>>()
  vi.stubGlobal('fetch', request)
  const { signal } = new AbortController()
  const body = { endpoint: 'https://push.example.test/device', p256dh: '-_8', auth: '_w' }
  const subscription = { id: 'device/id', endpoint: body.endpoint }
  const status = { enabled: true, publicKey: 'BA', subscriptions: [subscription] }
  request.mockResolvedValueOnce(Response.json(status))
  request.mockResolvedValueOnce(Response.json({ subscription }))
  request.mockImplementation(async () => new Response(null, { status: 204 }))

  const path = '/api/v1/notifications/web-push'
  expect(await webPushApi.status(signal)).toEqual(status)
  expect(await webPushApi.subscribe(body, signal)).toEqual({ subscription })
  expect(await webPushApi.unsubscribe(body.endpoint, signal)).toBeUndefined()
  expect(await webPushApi.remove(subscription.id, signal)).toBeUndefined()
  expect(await webPushApi.test(signal)).toBeUndefined()
  expect(request.mock.calls.map(([url, init]) => [url, init.method, init.body])).toEqual([
    [path, 'GET', undefined],
    [path + '/subscriptions', 'POST', JSON.stringify(body)],
    [path + '/unsubscribe', 'POST', JSON.stringify({ endpoint: body.endpoint })],
    [path + '/subscriptions/device%2Fid', 'DELETE', undefined],
    [path + '/test', 'POST', undefined],
  ])
})
