import { decodeBase64, encodeBase64 } from '../../shared/base64'
import { withRequestTimeout } from '../../shared/http'
import type { WebPushSubscriptionInput } from './webPushApi'

const workerPath = '/sw.js'

export function urlBase64ToUint8Array(value: string): Uint8Array<ArrayBuffer> {
  const base64 = value.replace(/-/gu, '+').replace(/_/gu, '/')
  const padded = base64.padEnd(Math.ceil(base64.length / 4) * 4, '=')
  return decodeBase64(padded)
}

export function supportsWebPush(): boolean {
  return typeof navigator !== 'undefined' && 'serviceWorker' in navigator
    && typeof PushManager !== 'undefined' && typeof Notification !== 'undefined'
}

export async function browserPushSubscription(): Promise<PushSubscription | null> {
  if (!supportsWebPush()) return null
  const registration = await navigator.serviceWorker.getRegistration(workerPath)
  return await registration?.pushManager.getSubscription() ?? null
}

async function activeRegistration(signal: AbortSignal): Promise<ServiceWorkerRegistration> {
  const registration = await navigator.serviceWorker.register(workerPath)
  signal.throwIfAborted()
  if (registration.active?.state === 'activated') return registration
  const worker = registration.installing ?? registration.waiting ?? registration.active
  if (!worker) throw new Error('Push service worker is missing.')

  await withRequestTimeout(10_000, signal, waitSignal => new Promise<void>((resolve, reject) => {
    function cleanup() {
      worker?.removeEventListener('statechange', changed)
      waitSignal.removeEventListener('abort', aborted)
    }
    function aborted() {
      cleanup()
      reject(waitSignal.reason)
    }
    function changed() {
      if (worker?.state === 'activated' || worker?.state === 'redundant') {
        cleanup()
        if (worker.state === 'activated') resolve()
        else reject(new Error('Push service worker failed to activate.'))
      }
    }
    worker.addEventListener('statechange', changed)
    waitSignal.addEventListener('abort', aborted, { once: true })
    changed()
  }))
  return registration
}

export async function subscribeBrowserPush(
  publicKey: string, pending: PushSubscription | null, signal: AbortSignal,
): Promise<PushSubscription | null> {
  if (await Notification.requestPermission() !== 'granted') return null
  const applicationServerKey = urlBase64ToUint8Array(publicKey)
  const registration = await activeRegistration(signal)
  const existing = await registration.pushManager.getSubscription()
  signal.throwIfAborted()
  if (existing && existing.endpoint === pending?.endpoint) return existing
  if (existing) await unsubscribeBrowserPush(existing)
  signal.throwIfAborted()
  return registration.pushManager.subscribe({ userVisibleOnly: true, applicationServerKey })
}

export async function unsubscribeBrowserPush(subscription: PushSubscription) {
  await subscription.unsubscribe()
}

function encodeKey(subscription: PushSubscription, name: PushEncryptionKeyName): string {
  const key = subscription.getKey(name)
  if (!key?.byteLength) throw new Error('The browser did not provide push subscription keys.')
  const base64 = encodeBase64(new Uint8Array(key))
  return base64.replace(/\+/gu, '-').replace(/\//gu, '_').replace(/=+$/u, '')
}

export function serializePushSubscription(subscription: PushSubscription): WebPushSubscriptionInput {
  return {
    endpoint: subscription.endpoint,
    p256dh: encodeKey(subscription, 'p256dh'),
    auth: encodeKey(subscription, 'auth'),
    userAgent: Array.from(navigator.userAgent).slice(0, 240).join(''),
  }
}
