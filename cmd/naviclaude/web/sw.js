// Shows what the Mac pushes and takes a tap to the session. It caches nothing: every page and
// every answer still comes from the Mac.
self.addEventListener("install", () => self.skipWaiting());
self.addEventListener("activate", (e) => e.waitUntil(self.clients.claim()));

self.addEventListener("push", (e) => {
  let m = {};
  try { m = e.data.json(); } catch { /* iOS ends a subscription whose pushes show nothing, so show something */ }
  e.waitUntil(self.registration.showNotification(m.title || "naviClaude", {
    body: m.body || "",
    tag: m.tag,
    renotify: Boolean(m.tag), // a newer note for the same session replaces the old one and still alerts
    icon: "/icon-192.png",
    data: { url: m.url },
  }));
});

self.addEventListener("notificationclick", (e) => {
  e.notification.close();
  // Only ever a place on this site, whatever the message said.
  const to = new URL(e.notification.data?.url || "/", self.location.origin);
  const url = to.origin === self.location.origin ? to.pathname + to.hash : "/";
  e.waitUntil((async () => {
    const pages = await self.clients.matchAll({ type: "window", includeUncontrolled: true });
    const page = pages.find((c) => c.visibilityState === "visible") || pages[0];
    if (!page) return self.clients.openWindow(url);
    page.postMessage({ go: url });
    return page.focus();
  })());
});
