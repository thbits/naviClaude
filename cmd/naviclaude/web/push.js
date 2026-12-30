import { $, act, api, el, icon, openSheet } from "./ui.js";

const supported = "serviceWorker" in navigator && "PushManager" in window && "Notification" in window;
const installed = matchMedia("(display-mode: standalone)").matches || navigator.standalone === true;
const iPhone = /iPhone|iPad/.test(navigator.userAgent) || (navigator.platform === "MacIntel" && navigator.maxTouchPoints > 1);
const wants = () => { try { return JSON.parse(localStorage.getItem("notify")); } catch { return null; } };
const subscription = async () => (await navigator.serviceWorker.getRegistration())?.pushManager.getSubscription();

export async function startPush() {
  if (!supported) return;
  navigator.serviceWorker.addEventListener("message", (e) => { if (e.data?.go) location.hash = new URL(e.data.go, location.href).hash; });
  navigator.serviceWorker.getRegistration().then((r) => r?.update()).catch(() => {}); // its buttons are as new as the page
  const sub = await subscription();
  let on = !!sub && !!wants();
  // Told again each time: a device that was signed out and let in again is a new one to the Mac.
  if (on) try { await api("/api/push", { subscription: sub.toJSON(), ...wants() }); } catch (err) { on = !!err.offline; }
  drawBell(on);
  if (on) return;
  // A browser ties notifications to the address, so a new one needs the user's tap again.
  let { moved } = await api("/api/push").catch(() => ({}));
  if (localStorage.getItem("notify-asked")) moved = false;
  $("rebell").hidden = !moved && !wants();
}
$("rebell").addEventListener("click", () => { localStorage.setItem("notify-asked", "1"); $("rebell").hidden = true; $("bell").click(); });
function drawBell(on) {
  $("rebell").hidden = true;
  $("bell").replaceChildren(icon(on ? "bell-on" : "bell"));
  $("bell").setAttribute("aria-label", on ? "Notifications are on" : "Notifications");
}

async function subscribe(set, fresh) {
  if (await Notification.requestPermission() !== "granted") throw new Error("Your phone did not allow notifications. You can change that in its settings.");
  const { key } = await api("/api/push");
  const reg = await navigator.serviceWorker.register("/sw.js");
  await navigator.serviceWorker.ready;
  const raw = Uint8Array.from(atob(key.replace(/-/g, "+").replace(/_/g, "/")), (ch) => ch.charCodeAt(0));
  let sub = await reg.pushManager.getSubscription();
  const old = sub?.options.applicationServerKey && new Uint8Array(sub.options.applicationServerKey);
  if (sub && (fresh || (old && old.join() !== raw.join()))) { await sub.unsubscribe(); sub = null; } // made for a key the Mac no longer has
  sub ??= await reg.pushManager.subscribe({ userVisibleOnly: true, applicationServerKey: raw });
  await api("/api/push", { subscription: sub.toJSON(), ...set });
  localStorage.setItem("notify", JSON.stringify(set));
  return sub;
}

$("bell").addEventListener("click", async () => {
  if (!supported || (iPhone && !installed)) {
    openSheet("Notifications", iPhone ? [
      el("p", null, "Your iPhone can tell you when Claude needs an answer or finishes, once naviClaude is on the home screen."),
      el("ol.steps", null, el("li", null, "Tap the Share button in Safari."), el("li", null, "Choose Add to Home Screen."), el("li", null, "Open naviClaude from the home screen and tap the bell again.")),
      el("p", null, "Open it right away: your Mac asks once more, for the app. If it ever says 404, delete the icon and add it again."),
      el("p.dim", null, "It also opens full screen there, without the browser's bars."),
    ] : el("p", null, "This browser can't show notifications."));
    return;
  }
  const on = !!(await subscription()) && wants();
  const set = { waiting: on ? on.waiting : true, done: on ? on.done : true, noButtons: !!(on && on.noButtons), noText: !!(on && on.noText) };
  const error = el("p.error", { role: "alert" });
  const tick = (k, label, small, not = false) => el("label.option", null, el("input", { type: "checkbox", checked: set[k] !== not, onchange: (e) => { set[k] = e.target.checked !== not; } }), el("span", null, label, el("small", null, small)));
  const save = el("button.primary.wide", { type: "button", onclick: async () => {
    if (!set.waiting && !set.done) { if (!off.hidden) off.click(); else error.textContent = "Choose at least one."; return; }
    if (await act(save, error, () => subscribe(set))) { drawBell(true); save.textContent = "Saved"; test.hidden = off.hidden = false; }
  } }, on ? "Save" : "Turn on");
  const test = el("button.wide", { type: "button", hidden: !on, onclick: () => act(test, error, async () => {
    const ask = async () => api("/api/push/test", { endpoint: (await subscription())?.endpoint });
    try { await ask(); } catch (err) { if (err.status !== 410 && err.status !== 404) throw err; await subscribe(set, true); await ask(); } // the phone's old address has expired
    return true;
  }) }, "Send a test");
  const off = el("button.wide", { type: "button", hidden: !on, onclick: async () => {
    const done = await act(off, error, async () => { const sub = await subscription(); if (sub) { await api("/api/push/off", { endpoint: sub.endpoint }); await sub.unsubscribe(); } localStorage.removeItem("notify"); return true; });
    if (done) { drawBell(false); save.textContent = "Turn on"; test.hidden = off.hidden = true; }
  } }, "Turn off");
  openSheet("Notifications", [tick("waiting", "Claude needs an answer", "A permission prompt or a question"), tick("done", "Claude finished", "A turn ended while you were away"),
    Notification.maxActions ? tick("noButtons", "Buttons", "Allow, deny or reply from the notification. They work for 15 minutes without unlocking the page", true) : "",
    tick("noText", "Show what it says", "The command, question or reply, also on your lock screen", true), error, save, test, off]);
});
