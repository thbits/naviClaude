import { $, api, auth, closeSheet, follow, query } from "./ui.js";
import { rowOf, store } from "./store.js";
import { drawList } from "./list.js";
import { current, drawChrome, messages, openChat, tasks } from "./chat.js";
import { allowed, canLock, lock, pair } from "./key.js";
import { startPush } from "./push.js";
import { newSheet } from "./sheets.js";
import { usage } from "./usage.js";

let started = false;

function show(id) {
  $("app").hidden = id !== "app";
  $("login").hidden = id !== "login";
  if (id === "login") document.title = "naviClaude";
}

// Sessions

let misses = 0;
const sessions = follow(async (signal) => {
  const asked = Date.now();
  let s;
  try { s = await api(query("/api/state", { rev: store.rev, wait: store.rev && 25, visible: document.hidden ? undefined : 1, open: current()?.pane }), null, signal); } catch (err) {
    if (signal.aborted) throw err;
    if (err.status !== 401 && ++misses > 1) $("offline").hidden = false; // one miss is a phone waking up
    return err.status === 401 ? 5000 : 1200;
  }
  if (misses) { misses = 0; messages.kick(); tasks.kick(); }
  $("offline").hidden = true;
  if (s) {
    for (const g of s.groups) {
      const t = store.touched?.[g.name];
      if (t && Date.now() - t.at < 4000) g.collapsed = t.collapsed; // a fold just tapped here wins
    }
    const before = rowOf(current()?.pane)?.id;
    Object.assign(store, s, { loaded: true });
    draw();
    if (current() && rowOf(current().pane)?.id !== before) messages.kick(); // the chat waits for its session's id
  }
  return Date.now() - asked > 500 ? 0 : s?.rev ? 300 : 2000;
});
function draw() {
  if ($("app").hidden) return; // its title says what the sessions are about
  drawList(current()?.pane);
  drawChrome();
  const n = store.counts.waiting;
  document.title = (n ? "(" + n + ") " : "") + (rowOf(current()?.pane)?.title ?? "naviClaude");
}
addEventListener("refresh", () => { draw(); store.rev = ""; sessions.kick(); });
addEventListener("signedout", () => { closeSheet(); door("connect"); });

// Pages

function route() {
  const m = location.hash.match(/^#s\/([^/]+)(?:\/(.+))?$/);
  const pane = m ? decodeURIComponent(m[1]) : null;
  const agent = m?.[2] ? decodeURIComponent(m[2]) : undefined;
  const c = current();
  if ((c?.pane ?? null) === pane && c?.agent === agent) return;
  const swap = () => { openChat(pane, agent); if (store.loaded) draw(); if (started) sessions.kick(); }; // the Mac stays quiet about the open session only
  const deeper = !c || (agent && !c.agent);
  document.documentElement.dataset.nav = deeper ? "in" : "out";
  if (started && document.startViewTransition && matchMedia("(max-width: 859px) and (prefers-reduced-motion: no-preference)").matches) document.startViewTransition(swap);
  else swap();
}
// Each page remembers the one it was opened from, so that Back goes back instead of piling up.
let was = location.hash;
$("back").addEventListener("click", (e) => { if (history.state?.from === new URL($("back").href).hash) { e.preventDefault(); history.back(); } });
addEventListener("hashchange", () => {
  if (!history.state) history.replaceState({ from: was }, "");
  was = location.hash;
  closeSheet(); // it belongs to the page it was opened on
  route();
});
$("new").addEventListener("click", () => newSheet(store.groups[0]?.name));

// The on-screen keyboard covers the page on iOS instead of resizing it.
const view = window.visualViewport;
function fit() {
  document.documentElement.style.setProperty("--height", view.height + "px");
  document.body.classList.toggle("typing", screen.height - view.height > 240 && /^(TEXTAREA|INPUT)$/.test(document.activeElement?.tagName));
  if (view.offsetTop) scrollTo(0, 0);
}
if (view) { view.addEventListener("resize", fit); fit(); }

// Sign-in

async function start() {
  show("app");
  route();
  started = true;
  sessions.kick();
  messages.kick();
  tasks.kick();
  usage.kick();
  startPush();
}
// door shows one of the things that can stand in front of the page.
function door(which, error = "") {
  for (const id of ["asking", "setup", "locked", "connect"]) $(id).hidden = id !== which;
  $("login-error").textContent = error;
  show("login");
}
function asking(number) {
  $("number").textContent = number;
  door("asking");
}
// connect runs one way of signing in; what stops it is said on the page to try again from.
async function connect(way, from = "connect") {
  $("login-error").textContent = "";
  try { await way(); await api("/api/state"); start(); } catch (err) {
    if (err.offline && started) return;
    door(err.again || err.offline ? from : "connect", err.message);
  }
}
async function setup(code) {
  const go = () => connect(() => pair(code, asking), "setup");
  if (!await canLock()) return go();
  $("setup-go").onclick = async () => { $("setup-go").disabled = true; await go(); $("setup-go").disabled = false; };
  door("setup");
}

lock.ask = (run) => new Promise((done, fail) => {
  closeSheet();
  door("locked");
  let busy = false;
  const attempt = async (byItself) => {
    if (busy || document.hidden) return;
    busy = true;
    $("login-error").textContent = "";
    try {
      await run();
      document.removeEventListener("visibilitychange", seen);
      if (started) { show("app"); kick(); }
      done();
    } catch (err) {
      if (!err.again && !err.offline) { document.removeEventListener("visibilitychange", seen); fail(err); } else if (!byItself || err.offline) $("login-error").textContent = err.message;
    }
    busy = false;
  };
  const seen = () => attempt(true);
  document.addEventListener("visibilitychange", seen);
  $("unlock").onclick = () => attempt(false);
  $("again").onclick = () => { // the way on when the phone has lost its passkey
    document.removeEventListener("visibilitychange", seen);
    fail(Object.assign(new Error("Press R in naviClaude on your Mac and scan the code."), { status: 401 }));
  };
  attempt(true); // Safari wants a tap first, and then the button is there
});

$("login").addEventListener("submit", (e) => {
  e.preventDefault();
  const code = $("key").value.trim().replace(/^.*\/p\//, "");
  $("key").value = "";
  setup(code);
});

const loops = [sessions, messages, tasks, usage];
const kick = () => { for (const l of loops) l.kick(); };
const lockAfter = 5 * 60 * 1000; // as long as the Mac waits
let left = 0;
document.addEventListener("visibilitychange", () => {
  if (document.hidden) {
    left = Date.now();
    for (const l of loops) l.stop();
    if (lock.on && !$("app").hidden) { document.body.classList.add("covered"); document.title = "naviClaude"; }
    return;
  }
  const away = Date.now() - left > lockAfter;
  if (lock.on && away && !$("app").hidden) {
    closeSheet();
    door("locked"); // before anything can be seen
    auth.renew().catch((err) => door("connect", err.message));
  }
  document.body.classList.remove("covered");
  if ($("app").hidden) return;
  if (store.loaded) draw();
  kick();
});
addEventListener("online", () => { if (!document.hidden) kick(); });
// Ages, and the prompt on screen, change without the server saying so.
setInterval(() => { if (!document.hidden && rowOf(current()?.pane)?.status === "waiting") drawChrome(); }, 1000);
setInterval(() => { if (!document.hidden && store.loaded) draw(); }, 30000);

(async () => {
  const bg = getComputedStyle(document.documentElement).getPropertyValue("--bg").trim();
  if (bg) document.querySelector('meta[name="theme-color"]').content = bg;
  const code = location.pathname.match(/^\/p\/(\w+)$/)?.[1];
  if (code) history.replaceState(null, "", "/"); // it is used up now, and says nothing about the page
  // A device that is known already needs no code: a home-screen app keeps starting with its first.
  try { await api("/api/state"); return start(); } catch (err) {
    if (err.status !== 401) { start(); $("offline").hidden = false; return; }
  }
  if (code) return setup(code);
  try {
    let asked = false;
    await allowed((n) => { asked = true; asking(n); });
    if (asked) return connect(async () => {});
    door("connect");
  } catch (err) { door("connect", err.message); }
})();
