// Minimal service worker for ocman.
//
// Purpose: satisfy Chromium's PWA install criteria so the URL-bar
// install affordance and our in-app "Install" button become available,
// and route notification clicks back to the right session.
// We deliberately do NOT cache anything here — ocman is an
// always-online dashboard and stale caches would mask live state from
// /api/* endpoints (OpenCode port discovery, live session state, etc).
//
// `skipWaiting` + `clients.claim` keep updates instant: when a new
// build ships, every open tab and installed-PWA window starts using
// the new SW immediately on next reload, no "waiting" worker stuck
// from a previous version.
//
// The empty `fetch` listener exists only because Chrome's heuristic
// requires the service worker to handle fetch events; returning
// undefined lets the request fall through to the network as if no SW
// were installed.

self.addEventListener('install', () => {
  self.skipWaiting();
});

self.addEventListener('activate', (event) => {
  event.waitUntil(self.clients.claim());
});

self.addEventListener('fetch', () => {
  // Intentionally empty: pass through to network.
});

// Push wakes this worker even when every ocman window is closed. Payloads
// contain session context and a route, never transcripts or permission details.
self.addEventListener('push', (event) => {
  event.waitUntil((async () => {
    let message;
    try { message = event.data && event.data.json(); } catch { /* Show a generic alert below. */ }
    let url = '/inbox';
    try {
      const target = new URL(message?.url || '/inbox', self.location.origin);
      if (target.origin === self.location.origin) url = target.pathname + target.search;
    } catch { /* Malformed targets still show an alert with a safe fallback. */ }
    if (typeof navigator !== 'undefined' && navigator.setAppBadge && (typeof message?.badge === 'boolean' || (Number.isSafeInteger(message?.badgeCount) && message.badgeCount >= 0))) {
      try {
        if (message.badge ?? message.badgeCount > 0) await navigator.setAppBadge();
        else await navigator.clearAppBadge();
      } catch { /* Badge restrictions must not prevent the notification. */ }
    }
    const windows = await self.clients.matchAll({ type: 'window', includeUncontrolled: true });
    const active = windows.some((client) => client.focused && client.visibilityState === 'visible');
    // Web Push requires a visible notification; keep foreground alerts quiet.
    await self.registration.showNotification(message?.title || 'Session update', {
      body: message?.body || 'Open the session for details.',
      tag: message?.tag || 'ocman:update',
      icon: '/apple-touch-icon.png', badge: '/favicon-32.png',
      requireInteraction: !active && message?.kind === 'prompt', data: { url, createdAt: Date.now(), sentAt: message?.sentAt },
      ...(active ? { silent: true } : {}),
    });
    // Close resolved alerts only after showing the new one: Safari revokes
    // subscriptions whose pushes show nothing. Pushes can arrive out of order,
    // so an alert sent after this push stays.
    if (!Array.isArray(message?.resolved)) return;
    try {
      for (const shown of await self.registration.getNotifications()) {
        if (message.resolved.includes(shown.tag) && shown.data?.sentAt < message.sentAt) shown.close();
      }
    } catch { /* Cleanup must not fail the push. The app also cleans up when opened. */ }
  })());
});

// Notification click routing.
//
// Page-driven and push notifications carry a `data: { url }` payload
// pointing at /session/<id>. When the user
// clicks the toast we either focus an existing ocman window (and ask it
// to navigate via postMessage) or open a fresh one if the PWA isn't
// running. This is the path that matters for the installed-PWA case
// where the user closed the app entirely — without it, the click would
// just dismiss the toast and do nothing.
self.addEventListener('notificationclick', (event) => {
  event.notification.close();
  const url = event.notification.data && event.notification.data.url;
  if (!url) return;

  event.waitUntil((async () => {
    let targetURL;
    try { targetURL = new URL(url, self.location.origin); } catch { return; }
    if (targetURL.origin !== self.location.origin) return;
    const all = await self.clients.matchAll({ type: 'window', includeUncontrolled: true });
    // Prefer an existing client on the same origin — focus it and ask
    // it to navigate. We post a message instead of forcing a hard
    // navigation so the SPA's routing keeps client-side state (open
    // panels, scroll position elsewhere) where reasonable.
    for (const client of all) {
      try {
        const clientUrl = new URL(client.url);
        const target = new URL(url, clientUrl.origin);
        if (clientUrl.origin !== target.origin) continue;
        await client.focus();
        client.postMessage({ type: 'ocman:navigate', url: target.pathname + target.search });
        return;
      } catch {
        // Bad URL on a client — skip and try the next one.
      }
    }
    // No client open — launch a new window at the deep link directly.
    if (self.clients.openWindow) {
      await self.clients.openWindow(url);
    }
  })());
});
