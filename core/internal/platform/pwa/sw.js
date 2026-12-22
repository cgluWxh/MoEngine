'use strict'
self.addEventListener('push', (event) => {
  let data = {}
  try {
    data = event.data ? event.data.json() : {}
  } catch {}
  event.waitUntil(
    self.registration.showNotification(data.title || 'MoEngine', {
      body: data.body || '',
      icon: data.icon,
      tag: data.tag || data.notificationId,
      data: { appId: data.appId, url: data.url, ignoreClick: data.ignoreClick === true },
    }),
  )
})
self.addEventListener('notificationclick', (event) => {
  event.notification.close()
  if (event.notification.data?.ignoreClick) return
  const target = new URL(event.notification.data?.url || '/console/', self.location.origin)
  event.waitUntil(
    clients.matchAll({ type: 'window', includeUncontrolled: true }).then((list) => {
      const existing = list.find((client) => new URL(client.url).origin === target.origin)
      return existing ? existing.focus() : clients.openWindow(target.href)
    }),
  )
})
