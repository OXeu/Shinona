const { self, URL } = globalThis

function notificationUrl(value) {
  try {
    const url = new URL(typeof value === 'string' ? value : '/', self.location.origin)
    if (url.origin === self.location.origin && /^https?:$/u.test(url.protocol)) return url.href
  } catch {
    // Invalid destinations open the app home.
  }
  return new URL('/', self.location.origin).href
}

self.addEventListener('push', (event) => {
  let payload
  try {
    payload = event.data?.json()
  } catch {
    // A push without a valid JSON payload still displays a notification.
  }
  const title = typeof payload?.title === 'string' && payload.title.trim() ? payload.title : 'Shinona'
  event.waitUntil(self.registration.showNotification(title, {
    body: typeof payload?.body === 'string' ? payload.body : '',
    data: { url: notificationUrl(payload?.url) },
  }))
})

async function openNotification(url) {
  const windows = await self.clients.matchAll({ type: 'window', includeUncontrolled: true })
  const exact = windows.find(client => client.url === url)
  if (exact) return exact.focus()

  const existing = windows.find(client => new URL(client.url).origin === self.location.origin)
  const navigated = await existing?.navigate(url).catch(() => null)
  return navigated ? navigated.focus() : self.clients.openWindow(url)
}

self.addEventListener('notificationclick', (event) => {
  event.notification.close()
  event.waitUntil(openNotification(notificationUrl(event.notification.data?.url)))
})
