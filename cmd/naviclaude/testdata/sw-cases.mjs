// Runs the service worker against a fake browser: node sw-cases.mjs <sw.js>
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import vm from "node:vm";

function browser(answer, apple) {
  const on = {}, b = { shown: [], opened: [], asked: [], live: [] };
  const self = {
    location: { origin: "https://mac.example" },
    addEventListener: (k, f) => { on[k] = f; },
    skipWaiting() {},
    clients: { claim() {}, matchAll: async () => [], openWindow: async (u) => { b.opened.push(u); } },
    registration: {
      showNotification: async (title, o) => {
        const n = { title, ...o, close() { b.live = b.live.filter((x) => x !== n); } };
        b.live = [...b.live.filter((x) => x.tag !== o.tag), n];
        b.shown.push(n);
      },
      getNotifications: async ({ tag }) => b.live.filter((n) => n.tag === tag),
    },
  };
  const fetch = async (url, o) => { b.asked.push([url, JSON.parse(o.body)]); return answer(b); };
  vm.runInNewContext(readFileSync(process.argv[2], "utf8"), { self, fetch, URL, Date, AbortSignal, Notification: apple ? {} : { maxActions: 2 }, setTimeout: (f) => setTimeout(f, 0) });
  const fire = async (kind, e) => { const waits = []; on[kind]({ ...e, waitUntil: (p) => waits.push(p) }); await Promise.all(waits); };
  b.push = (m) => fire("push", { data: { json: () => m } });
  b.click = (action, reply = null) => fire("notificationclick", { notification: b.live[0], action, reply });
  return b;
}
const reply = (status, body, type = "text/plain") => () => ({ ok: status === 200, status, headers: { get: () => type }, json: async () => body, text: async () => body });
const note = { title: "fix checkout", body: "go test", tag: "%1", url: "/#s/%251", code: "c0de", until: Date.now() + 60000,
  actions: [{ action: "allow", title: "Allow" }, { action: "reply", title: "Reply…", type: "text" }] };

{ // a press is sent, said, and cleared
  const b = browser(reply(200, { said: "Allowed" }));
  await b.push(note);
  assert.equal(b.live[0].actions.length, 2);
  await b.click("allow");
  assert.deepEqual(b.asked, [["/api/push/act", { code: "c0de", action: "allow", text: "" }]]);
  assert.equal(b.shown.at(-1).body, "Allowed");
  assert.equal(b.live.length, 0);
  assert.equal(b.opened.length, 0);
}
{ // typed words go along
  const b = browser(reply(200, { said: "Sent" }));
  await b.push(note);
  await b.click("reply", "push it");
  assert.equal(b.asked[0][1].text, "push it");
}
{ // a tap, Open, a late press, or a browser without a text box opens the page and sends nothing
  for (const [m, action] of [[note, ""], [note, "open"], [note, "reply"], [{ ...note, until: Date.now() - 1 }, "allow"]]) {
    const b = browser(reply(200, {}));
    await b.push(m);
    await b.click(action);
    assert.deepEqual([b.asked.length, b.opened, b.live.length], [0, ["/#s/%251"], 0]);
  }
}
{ // what the Mac refuses is said in its words, without buttons
  const b = browser(reply(409, "That question was already answered or has changed.\n"));
  await b.push(note);
  await b.click("allow");
  assert.equal(b.live[0].body, "That question was already answered or has changed.");
  assert.equal(b.live[0].actions.length, 0);
}
{ // out of reach, the buttons stay, and so do the words that were typed
  for (const answer of [() => { throw new TypeError("offline"); }, reply(502, "<html>", "text/html")]) {
    const b = browser(answer);
    await b.push(note);
    await b.click("reply", "push it");
    assert.match(b.live[0].body, /Can't reach your Mac.*push it/s);
    assert.equal(b.live[0].actions.length, 2);
    assert.equal(b.live[0].data.code, "c0de");
  }
}
{ // a newer note that came meanwhile is not replaced by the old one's outcome
  const b = browser(async (b) => { await b.push({ ...note, code: "newer", body: "rm -rf build" }); return reply(200, { said: "Allowed" })(); });
  await b.push(note);
  await b.click("allow");
  assert.equal(b.live[0].body, "rm -rf build");
}
{ // the icon says what it is about, and words do where a phone shows no icon
  for (const [apple, title] of [[false, "fix checkout"], [true, "fix checkout · finished"]]) {
    const b = browser(reply(200, {}), apple);
    await b.push({ ...note, state: "finished", icon: "done" });
    assert.deepEqual([b.live[0].title, b.live[0].icon, b.live[0].badge], [title, "/note-done.png", "/badge-done.png"]);
  }
}
{ // a note without buttons still shows
  const b = browser(reply(200, {}));
  await b.push({ title: "t", body: "b", tag: "%1", url: "/" });
  assert.equal(b.live[0].actions.length, 0);
}
