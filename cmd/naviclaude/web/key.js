import { api, auth } from "./ui.js";

// This device's own key. The browser keeps the private half and will sign with it, but gives
// it to nobody, this page included; the Mac knows only the public half.

async function store(mode, run) {
  const db = await new Promise((done, fail) => {
    const r = indexedDB.open("naviclaude", 1);
    r.onupgradeneeded = () => r.result.createObjectStore("key");
    r.onsuccess = () => done(r.result);
    r.onerror = () => fail(r.error);
  });
  try {
    return await new Promise((done, fail) => {
      const t = db.transaction("key", mode);
      const r = run(t.objectStore("key"));
      t.oncomplete = () => done(r.result);
      t.onerror = t.onabort = () => fail(t.error);
    });
  } finally { db.close(); }
}
const mine = () => store("readonly", (s) => s.get("me"));
const keep = (me) => store("readwrite", (s) => s.put(me, "me"));
// settle ends the wait of the device with this id, unless another tab has made a newer key.
const settle = (id, next) => store("readwrite", (s) => {
  const r = s.get("me");
  r.onsuccess = () => { if (r.result?.id === id) { if (next) s.put(next, "me"); else s.delete("me"); } };
  return r;
});

const base64 = (buf) => btoa(String.fromCharCode(...new Uint8Array(buf)));
const curve = { name: "ECDSA", namedCurve: "P-256" };

function deviceName() {
  const ua = navigator.userAgent;
  const pad = navigator.platform === "MacIntel" && navigator.maxTouchPoints > 1;
  const what = pad || /iPad/.test(ua) ? "iPad" : /iPhone/.test(ua) ? "iPhone" : /Android/.test(ua) ? "Android" : /Mac/.test(ua) ? "Mac" : /Windows/.test(ua) ? "Windows" : /Linux/.test(ua) ? "Linux" : "Device";
  const app = matchMedia("(display-mode: standalone)").matches || navigator.standalone === true;
  const how = app ? "home screen" : /Edg/.test(ua) ? "Edge" : /Firefox|FxiOS/.test(ua) ? "Firefox" : /Chrome|CriOS/.test(ua) ? "Chrome" : /Safari/.test(ua) ? "Safari" : "browser";
  return what + ", " + how;
}

// The lock: a passkey, which the phone uses only after its owner's fingerprint, face or
// screen lock. The same call does it on Android and iOS.
const unbase64 = (s) => Uint8Array.from(atob(s.replace(/-/g, "+").replace(/_/g, "/")), (c) => c.charCodeAt(0));
export async function canLock() {
  if (!window.PublicKeyCredential || /^[\d.:[\]]+$/.test(location.hostname)) return false; // no passkey belongs to a bare address
  return PublicKeyCredential.isUserVerifyingPlatformAuthenticatorAvailable().catch(() => false);
}
const refused = (err) => Object.assign(new Error(err.name === "NotAllowedError" ? "That was cancelled or took too long. Try again." : "Your device could not do that: " + err.message), { again: true });
async function makeLock() {
  const made = await navigator.credentials.create({ publicKey: {
    challenge: crypto.getRandomValues(new Uint8Array(32)),
    rp: { name: "naviClaude", id: location.hostname },
    user: { id: crypto.getRandomValues(new Uint8Array(16)), name: "naviClaude", displayName: "naviClaude" },
    pubKeyCredParams: [{ type: "public-key", alg: -7 }],
    authenticatorSelection: { authenticatorAttachment: "platform", userVerification: "required", residentKey: "discouraged" },
    timeout: 120000,
  } }).catch((err) => { throw refused(err); });
  return { id: made.rawId, key: base64(made.response.getPublicKey()) };
}
async function openLock(id, nonce) {
  const got = await navigator.credentials.get({ publicKey: {
    challenge: unbase64(nonce), rpId: location.hostname, userVerification: "required", timeout: 120000,
    allowCredentials: [{ type: "public-key", id, transports: ["internal"] }],
  } }).catch((err) => { throw refused(err); });
  const r = got.response;
  return { client: base64(r.clientDataJSON), auth: base64(r.authenticatorData), sig: base64(r.signature) };
}
// lock.ask shows the unlock screen and runs what it is given until that works; app.js sets it.
export const lock = { ask: null, on: false };
mine().then((me) => { lock.on = !!me?.lock; }, () => {});

// signIn trades a signature for a session cookie. It throws a 401 when this device is not known.
async function signIn() {
  const me = await mine().catch(() => null);
  if (!me) throw Object.assign(new Error("This device is not connected."), { status: 401 });
  lock.on = !!me.lock;
  if (me.lock) await lock.ask(() => answer(me)); else await answer(me);
}
async function answer(me) {
  const { nonce } = await api("/api/challenge");
  const unlocked = me.lock && await openLock(me.lock, nonce);
  const words = new TextEncoder().encode("naviclaude sign-in\n" + location.host + "\n" + nonce);
  const sig = await crypto.subtle.sign({ name: "ECDSA", hash: "SHA-256" }, me.key, words);
  await api("/api/login", { device: me.id, nonce, sig: base64(sig), unlocked });
}

// Everything that finds the session over at once waits for the same sign-in.
let running = null;
auth.renew = () => (running ??= signIn().finally(() => { running = null; }));

// pair makes this device's key, and its lock where there is one, and introduces it with the
// one-time code. Safari makes a lock only on a tap. While the Mac has
// yet to say yes, asking gets the number to show.
export async function pair(code, asking) {
  const made = await canLock() ? await makeLock() : undefined;
  const { privateKey, publicKey } = await crypto.subtle.generateKey(curve, false, ["sign"]);
  const key = base64(await crypto.subtle.exportKey("raw", publicKey));
  const r = await api("/api/pair", { code, key, name: deviceName(), lock: made?.key });
  await keep({ id: r.device, key: privateKey, lock: made?.id, number: r.waiting ? r.number : undefined });
  navigator.storage?.persist?.().catch(() => {}); // so that the browser does not clear the key away
  await allowed(asking);
}

// allowed waits for the yes a device asked for, also after the page was closed meanwhile.
export async function allowed(asking) {
  const me = await mine().catch(() => null);
  if (!me?.number) return;
  asking(me.number);
  for (;;) {
    try {
      if (await api("/api/pair?wait=25&device=" + encodeURIComponent(me.id))) break;
    } catch (err) {
      if (!err.offline) { await settle(me.id); throw err; }
    }
    await new Promise((r) => setTimeout(r, 400));
  }
  await settle(me.id, { id: me.id, key: me.key, lock: me.lock });
}
