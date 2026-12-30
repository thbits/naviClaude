// Shows what the Mac pushes and takes a tap to the session, or a button's answer to the Mac. It
// caches nothing: every page and every answer still comes from the Mac.
self.addEventListener("install", () => self.skipWaiting());
self.addEventListener("activate", (e) => e.waitUntil(self.clients.claim()));

// Phones that show no buttons show no icon either, so the title says what it is about.
const show = (m, more) => self.registration.showNotification((m.title || "naviClaude") + (m.state && !Notification.maxActions ? " · " + m.state : ""), {
  body: m.body || "",
  tag: m.tag,
  icon: m.icon ? `/note-${m.icon}.png` : "/icon-192.png",
  badge: m.icon ? `/badge-${m.icon}.png` : undefined, // the small one in the status bar
  data: m,
  actions: (m.actions ?? []).slice(0, Notification.maxActions ?? 2),
  ...more,
});

self.addEventListener("push", (e) => {
  let m = {};
  try { m = e.data.json(); } catch { /* iOS ends a subscription whose pushes show nothing, so show something */ }
  e.waitUntil(show(m, { renotify: Boolean(m.tag) })); // a newer note for the same session replaces the old one and still alerts
});

self.addEventListener("notificationclick", (e) => {
  const m = e.notification.data ?? {};
  const button = m.actions?.find((a) => a.action === e.action);
  const text = (e.reply ?? "").trim();
  // A late press, or one from a browser that gave no box to type in, is better made on the page.
  if (button && button.action !== "open" && m.code && Date.now() < m.until && (button.type !== "text" || text)) {
    e.waitUntil(press(m, button.action, text));
    return;
  }
  e.notification.close();
  e.waitUntil(open(m.url));
});

async function open(link) {
  // Only ever a place on this site, whatever the message said.
  const to = new URL(link || "/", self.location.origin);
  const url = to.origin === self.location.origin ? to.pathname + to.hash : "/";
  const pages = await self.clients.matchAll({ type: "window", includeUncontrolled: true });
  const page = pages.find((c) => c.visibilityState === "visible") || pages[0];
  if (!page) return self.clients.openWindow(url);
  page.postMessage({ go: url });
  return page.focus();
}

// press sends a button's answer and says what became of it in the notification's place.
async function press(m, action, text) {
  const ours = async () => (await self.registration.getNotifications({ tag: m.tag })).filter((n) => n.data?.code === m.code);
  const quiet = { silent: true, renotify: false };
  await show({ ...m, body: "Sending…", actions: [] }, quiet);
  let said, again = false;
  try {
    const r = await fetch("/api/push/act", { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ code: m.code, action, text }), signal: AbortSignal.timeout(25000) });
    if (r.ok) said = (await r.json()).said;
    else if (r.headers.get("Content-Type")?.startsWith("text/plain")) { again = null; said = (await r.text()).trim(); } else again = true;
  } catch { again = true; }
  // A newer note for this session, or one swiped away, is left alone.
  if (!(await ours()).length) return;
  if (again) return show({ ...m, body: "Can't reach your Mac. Try again, or tap to open." + (text ? "\nYou wrote: " + text : "\n" + m.body) }, quiet);
  if (again === null) return show({ ...m, body: said, actions: [] }, quiet);
  if (said) {
    await show({ ...m, body: said, actions: [] }, quiet);
    await new Promise((r) => setTimeout(r, 4000));
  }
  for (const n of await ours()) n.close();
}
