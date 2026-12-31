import { $, ago, api, block, doingName, el, follow, icon, plural, query, statusIcon, ticking, toolName } from "./ui.js";
import { attention, isStarting, linkTo, refresh, rowOf, store } from "./store.js";
import { markdown } from "./markdown.js";
import { chatKey, drawComposer, openComposer } from "./composer.js";
import { changesSheet, menuSheet, shellSheet, sum } from "./sheets.js";

let chat = null; // the open chat; each opening gets a new object, so late replies to an old one are dropped
const log = $("log");

export const current = () => chat;

export function openChat(pane, agent) {
  chat = pane ? { pane, agent, session: "", offset: -1, start: 0, blocks: [], tools: new Map(), results: new Map(), tasks: null, asked: "" } : null;
  document.body.classList.toggle("open", !!chat);
  log.replaceChildren(...(chat ? [el("div.skeleton", { "aria-label": "Loading" }, el("i"), el("i"), el("i"))] : []));
  openComposer();
  $("tray").hidden = $("prompt").hidden = $("latest").hidden = true;
  $("tray").replaceChildren();
  note("");
  const fresh = isStarting(pane);
  drawChrome();
  if (fresh && !matchMedia("(pointer: coarse)").matches) $("text").focus(); // on a phone the keyboard needs a tap
  if (chat) { messages.kick(); tasks.kick(); } else { messages.stop(); tasks.stop(); }
}

// why names a note that goes by itself once what it tells of is over.
export function note(text, bad, why = "") { $("note").textContent = text; $("note").className = bad ? "error" : ""; $("note").dataset.why = why; }
const unnote = (why) => { if ($("note").dataset.why === why) note(""); };
const agentInfo = () => chat?.agent && chat.tasks?.agents.find((a) => a.id === chat.agent);

// drawChrome updates everything around the messages from the session's row.
export function drawChrome() {
  $("nothing").hidden = !!chat;
  for (const id of ["heading", "log", "composer", "more"]) $(id).hidden = !chat;
  if (!chat) { $("jump").hidden = true; return; }
  const r = rowOf(chat.pane);
  if (r) store.starting.delete(chat.pane);
  const a = agentInfo();
  $("back").href = chat.agent ? linkTo(chat.pane) : "#";
  $("back").setAttribute("aria-label", chat.agent ? "Back to the session" : "Back to sessions");
  $("title").replaceChildren(...(chat.agent
    ? [icon(a?.running ? "working" : "agent", a?.running ? "s-working" : "agent"), el("span", { dir: "auto" }, a?.description || a?.type || "Agent")]
    : r ? [statusIcon(r), el("span", { dir: "auto" }, r.title)] : isStarting(chat.pane) ? [icon("working", "s-working"), el("span", null, "Starting…")] : [icon("closed", "s-idle"), el("span", null, "Session ended")]));
  const meta = chat.agent ? [a?.type, r && "in " + r.title] : r ? [r.project, r.ctx?.used && r.ctx.limit && "ctx " + Math.round((100 * r.ctx.used) / r.ctx.limit) + "%", r.branch] : [];
  $("meta").textContent = meta.filter(Boolean).join(" · ");
  $("more").hidden = !r || !!chat.agent;

  const waiting = attention(chat.pane);
  $("jump").hidden = !waiting.length || !!chat.agent;
  if (waiting.length) {
    $("jump").href = linkTo(waiting[0].pane_id);
    $("jump").setAttribute("aria-label", "Next session that needs you: " + waiting[0].title);
    $("jump").className = waiting[0].status;
    $("jump").replaceChildren(statusIcon(waiting[0]), String(waiting.length));
  }

  const gone = store.loaded && !r && !isStarting(chat.pane);
  const asking = r?.status === "waiting" && !chat.agent;
  $("composer").hidden = gone || (asking && !$("prompt").hidden);
  drawComposer(r);
  if (store.loaded && gone !== !!chat.gone) {
    chat.gone = gone;
    note(gone ? "This session is no longer running. You can resume it from Closed." : "");
  }
  if (r?.id) { // tmux gives the same pane ids again after a restart
    if (chat.session && chat.session !== r.id && chat.pid !== r.pid) note("The session you had open has ended. Another one runs in its place now.");
    chat.pid = r.pid;
  }
  // An idle Claude has read all there was; a command such as /compact never shows up as a message.
  if (!chat.agent && ["idle", "done"].includes(r?.status)) for (const p of pending.get(chatKey(chat)) ?? []) if (p.label !== "sending" && Date.now() - p.at > 15000) dropPending(chat, p);
  drawNow(r);
  if (asking) pollPrompt(); else { hidePrompt(); unnote("prompt"); }
  if (r?.status === "done" && !chat.agent && chat.session === r.id && !chat.seen && !document.hidden) {
    chat.seen = true; // reading it here is reading it: the terminal's mark clears too
    api("/api/seen", { pane: r.pane_id, session: r.id }).catch(() => {});
  }
  if (r?.status === "working") chat.seen = false;
}

// drawNow is the last line of the chat: what Claude is doing this moment.
function drawNow(r) {
  const a = chat.agent ? agentInfo() : r?.activity;
  const running = !!(chat.agent ? a?.running : r?.status === "working" && a && !a.turn_ended);
  if (running !== chat.live) { chat.live = running; chat.blocks.at(-1)?.draw?.(); }
  const sig = running ? [a.tool, a.target, a.turn_start ?? a.started].join("|") : "";
  if (chat.now === sig && (!sig || chat.nowNode?.isConnected)) return;
  chat.now = sig;
  chat.nowNode?.remove();
  chat.nowNode = null;
  if (!running || !chat.session) return;
  const stick = atEnd();
  const since = a.turn_start ?? a.started;
  chat.nowNode = el("p.nowline", null, icon("working", "s-working"), el("span", null, el("b", null, a.tool ? doingName(a.tool) : "Thinking"), a.target && " " + a.target), since && ticking(since));
  log.append(chat.nowNode);
  if (stick) toEnd();
}

// Messages

let stuck = true; // the reader is at the latest line, so new lines and a shrinking view keep them there
const atEnd = () => stuck;
const toEnd = () => { stuck = true; $("latest").hidden = true; log.scrollTop = log.scrollHeight; };
let logHeight = 0;
new ResizeObserver(() => { logHeight = log.clientHeight; if (stuck) toEnd(); }).observe(log);
export const at = () => ({ pane: chat.pane, session: chat.session, agent: chat.agent });

// messages follows the open chat; tasks its agents and shells. Each is asked again as soon as it answers.
export const messages = follow(async (signal) => {
  const c = chat;
  const id = c && rowOf(c.pane)?.id;
  if (!id) return 500;
  if (c.session !== id) { // /clear gives the pane a new session
    if (c.session) dropSent(c);
    c.offset = -1;
  }
  const asked = Date.now();
  try {
    const r = await api(query("/api/chat", { pane: c.pane, session: id, agent: c.agent, offset: c.offset, wait: c.offset < 0 ? undefined : 25 }), null, signal);
    if (c !== chat) return 0;
    unnote("load");
    const stick = r.reset || atEnd();
    if (r.reset) {
      c.last = "";
      c.blocks = [];
      c.tools.clear();
      c.results.clear();
      c.start = r.start;
      c.now = null;
      log.replaceChildren();
    }
    const first = !c.session || c.session !== r.session;
    c.session = r.session;
    c.offset = r.end;
    if (r.items?.length) {
      log.querySelector(".hint")?.remove();
      append(r.items); // first, or the chat would count as empty for a moment
      settle(r.items);
    }
    if (first || r.reset) drawPending();
    hint();
    if (first || r.reset) { drawChrome(); tasks.kick(); }
    if (first || r.items?.some((i) => i.kind === "edit")) loadChanges();
    if (stick) toEnd();
    if (r.reset) older();
    return r.items?.length || Date.now() - asked > 500 ? 0 : 1000; // a server that does not hold is asked every second
  } catch (err) {
    if (signal.aborted) throw err;
    if (c === chat && !err.offline && ![401, 409].includes(err.status) && (err.status !== 404 || c.agent)) note(err.status >= 500 ? "Can't load this chat right now. Trying again…" : "Can't load this chat: " + err.message, true, "load");
    return 1500;
  }
});

// hint says why the chat is empty.
function hint() {
  if (chat.blocks.length || log.querySelector(".hint, .pending")) return;
  log.append(el("p.hint", null, chat.agent ? "This agent hasn't said anything yet."
    : store.copies.has(chat.pane) ? "Claude has the whole conversation in this copy. It shows here once you send a message." : "Nothing here yet. Send the first message below."));
}

// Messages on their way, by chat: they outlive leaving it, and go once the transcript has them.
const pending = new Map();
export function addPending(c, p) {
  p.after = c.last ?? "";
  p.at = Date.now();
  pending.set(chatKey(c), [...(pending.get(chatKey(c)) ?? []), p]);
  drawPending();
  toEnd();
  return p;
}
export function dropPending(c, p) { // without p, all of them
  pending.set(chatKey(c), p ? (pending.get(chatKey(c)) ?? []).filter((x) => x !== p) : []);
  drawPending();
}
// dropSent drops those that went to the session before this one: its transcript is not read any more.
function dropSent(c) {
  pending.set(chatKey(c), (pending.get(chatKey(c)) ?? []).filter((p) => p.label === "sending"));
  drawPending();
}
export function drawPending() {
  for (const b of log.querySelectorAll(".pending")) b.remove();
  const list = (chat && pending.get(chatKey(chat))) ?? [];
  if (list.length) log.querySelector(".hint")?.remove();
  for (const p of list) {
    const bubble = message({ role: "user", text: p.text });
    bubble.classList.add("pending");
    bubble.append(el("time", null, p.label), p.takeBack ? el("button.link", { type: "button", onclick: (e) => p.takeBack(e.target) }, "Take back") : "");
    log.insertBefore(bubble, chat.nowNode ?? null);
  }
  if (!list.length && chat?.session) hint();
}
// settle drops what these items show has arrived. Times are the Mac's on both sides.
function settle(items) {
  const list = pending.get(chatKey(chat)) ?? [];
  const before = list.length;
  for (const i of items) {
    if (i.role !== "user") continue;
    const n = list.findIndex((p) => !i.time || i.time > p.after);
    if (n >= 0) list.splice(n, 1);
  }
  if (list.length !== before) drawPending();
}

function append(items) {
  for (const i of items) if (i.time > (chat.last ?? "")) chat.last = i.time;
  for (const b of blocksOf(items, chat.blocks.at(-1))) {
    const before = chat.blocks.at(-1);
    chat.blocks.push(b);
    before?.draw?.();
    b.draw?.();
    log.insertBefore(b.node, chat.nowNode ?? null);
  }
}

// blocksOf folds runs of tool calls between two messages into one work block; last may take more calls.
function blocksOf(items, last) {
  const out = [];
  for (const i of items) {
    if (i.role === "result") {
      const t = chat.tools.get(i.id);
      if (t) t.finish(i); else chat.results.set(i.id, i); // its call is in an older page
    } else if (i.role === "tool") {
      if (last?.kind !== "work") out.push((last = workBlock()));
      last.add([toolCall(i, last)]);
    } else if (i.role === "user" && i.text.startsWith("[Request interrupted by user")) {
      if (last?.kind !== "stopped") out.push((last = { kind: "stopped", node: el("p.stopped", null, "You stopped it here.") }));
    } else {
      out.push((last = { kind: i.role, node: message(i) }));
    }
  }
  return out;
}

const attached = /\s?@(\/\S*\/uploads\/[\w-]+\/\S+)/g; // a file sent from the page, as the composer names it
// splitFiles takes the files sent from the page out of a message's words.
export function splitFiles(text) {
  const files = [...text.matchAll(attached)].map(([, path]) => ({ path, name: path.split("/").at(-1) }));
  return { files, words: files.length ? text.replace(attached, "").trim() : text };
}
function message(i) {
  if (i.role === "assistant") {
    let body;
    try { body = markdown(i.text); } catch { body = el("p", null, i.text); } // text nested past all sense still shows
    return el("article.assistant", null, body);
  }
  const { files, words } = splitFiles(i.text);
  const text = el("div.words", { dir: "auto" }, words, files.map((f) => el("span.attached", null, icon("file"), f.name)));
  const node = el("article.user", null, icon("chevron"), text, i.time && el(clock(i.time).includes(",") ? "time.dated" : "time", { dateTime: i.time }, clock(i.time)));
  if (i.text.length > 900 || i.text.split("\n").length > 14) {
    node.classList.add("long");
    node.append(el("button.link", { type: "button", onclick: (e) => { node.classList.remove("long"); e.target.remove(); } }, "Show all"));
  }
  return node;
}
function clock(iso) {
  const d = new Date(iso);
  const day = d.toDateString() === new Date().toDateString() ? "" : d.toLocaleDateString([], { day: "numeric", month: "short" }) + ", ";
  return day + d.toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" });
}

const phrases = {
  read: (n) => "read " + plural(n, "file"), search: (n) => (n === 1 ? "searched once" : "searched " + n + " times"),
  edit: (n) => "edited " + plural(n, "file"), run: (n) => "ran " + plural(n, "command"), web: (n) => "looked up " + plural(n, "page"),
  agent: (n) => "started " + plural(n, "agent"), ask: (n) => (n === 1 ? "asked you a question" : "asked you " + n + " times"),
  other: (n) => "used " + plural(n, "tool"),
};
const plumbing = new Set(["REPL", "Poll"]);

// workBlock is the one-line account of a burst of work; it opens to every call.
function workBlock() {
  const calls = [];
  const line = el("span.words");
  const failed = el("span.bad");
  const list = el("div.calls");
  const agents = el("div.agents");
  const box = el("details.work", { ontoggle: () => { if (box.open) list.replaceChildren(...calls.map((c) => c.node())); } }, el("summary", null, icon("chevron", "turn"), line, failed), list);
  const node = el("div.burst", null, box, agents);
  const block = {
    kind: "work", node, calls,
    add(more, before) {
      if (before) calls.unshift(...more); else calls.push(...more);
      for (const c of more) c.block = block;
      block.draw();
      if (box.open) list.replaceChildren(...calls.map((c) => c.node()));
    },
    draw() {
      const kinds = new Map();
      // The line below the chat already shows the call in flight.
      const told = calls.filter((c) => c.result || !chat.live || block !== chat.blocks.at(-1));
      const inner = told.some((c) => !plumbing.has(c.item.tool));
      for (const { item } of told) {
        if (inner && plumbing.has(item.tool)) continue; // a script is told by the calls it made
        const k = item.tool === "AskUserQuestion" ? "ask" : item.kind in phrases ? item.kind : "other";
        if (!kinds.has(k)) kinds.set(k, new Set());
        kinds.get(k).add(k === "read" || k === "edit" ? item.input?.split("\n")[0] || item.text : item.id); // the same file twice is one file
      }
      const shown = inner ? told.filter((c) => !plumbing.has(c.item.tool)) : told;
      const one = shown.length === 1 && shown[0].item;
      const said = [...kinds].map(([k, s]) => phrases[k](s.size)).join(", ");
      line.replaceChildren(...(one ? [el("b", null, toolName(one.tool)), " " + one.text] : [said.charAt(0).toUpperCase() + said.slice(1)]));
      box.hidden = told.every((c) => c.item.agent && !chat.agent); // the agents' own links say it all
      const bad = calls.filter((c) => c.result?.failed).length;
      failed.textContent = bad ? (one ? "· failed" : "· " + bad + " failed") : "";
      agents.replaceChildren(...calls.filter((c) => c.item.agent && !chat.agent).map((c) =>
        el("a.agentlink", { href: linkTo(chat.pane, c.item.agent) }, icon("agent", "agent"), el("span", { dir: "auto" }, c.item.text || "Agent"), icon("chevron"))));
    },
  };
  return block;
}

function toolCall(item) {
  let node = null;
  const call = {
    item, result: null, block: null,
    finish(result) { call.result = result; if (node) { const open = node.open; node.replaceWith((node = draw())); node.open = open; } call.block?.draw(); },
    node: () => (node ??= draw()),
  };
  const draw = () => {
    const r = call.result;
    const mark = r ? icon(r.failed ? "x" : "check", r.failed ? "bad" : "ok") : icon("working", "s-working");
    const input = item.input && item.input !== item.text ? block(item.input, item.kind === "edit") : null;
    return el("details.call", null, el("summary", null, mark, el("span.words", null, el("b", null, toolName(item.tool)), " " + item.text)),
      input, r ? block(r.text || "No output.", false, r.failed ? ".bad" : "") : el("p.dim", null, "Still running."));
  };
  chat.tools.set(item.id, call);
  if (chat.results.has(item.id)) call.result = chat.results.get(item.id);
  return call;
}

// older adds the page before the first message once that is nearly in view.
async function older() {
  const c = chat;
  if (!c || c.loadingOlder || !c.start || log.scrollTop > 900) return;
  c.loadingOlder = true;
  let ok = false;
  try {
    const r = await api(query("/api/chat", { ...at(), before: c.start }));
    if (c !== chat || r.reset || r.session !== c.session) return;
    c.start = r.start;
    const more = blocksOf(r.items ?? [], null);
    const height = log.scrollHeight;
    const joint = c.blocks[0];
    if (more.at(-1)?.kind === "work" && joint?.kind === "work") joint.add(more.pop().calls, true); // the page break fell inside a burst
    log.prepend(...more.map((b) => b.node));
    c.blocks.unshift(...more);
    log.scrollTop += log.scrollHeight - height;
    ok = true;
  } catch (err) {
    if (c === chat && !err.offline) note("Can't load older messages: " + err.message, true, "load");
  } finally { c.loadingOlder = false; }
  if (ok) older();
}
log.addEventListener("scroll", () => {
  if (log.clientHeight !== logHeight) return; // the tray or keyboard moved the view, not the reader
  stuck = log.scrollHeight - log.scrollTop - log.clientHeight < 90;
  $("latest").hidden = stuck || !chat;
  older();
}, { passive: true });
$("latest").addEventListener("click", () => { log.scrollTo({ top: log.scrollHeight, behavior: matchMedia("(prefers-reduced-motion: reduce)").matches ? "auto" : "smooth" }); });

// Agents and shells

export const tasks = follow(async (signal) => {
  const c = chat;
  if (!c?.session) return 500;
  const asked = Date.now();
  const t = await api(query("/api/tasks", { pane: c.pane, session: c.session, rev: c.tasks?.rev, wait: c.tasks?.rev && 25 }), null, signal);
  if (c !== chat) return 0;
  if (t) {
    c.tasks = t;
    if (c.agent) drawChrome(); else drawTray();
  }
  return Date.now() - asked > 500 ? 0 : t?.rev ? 500 : 2000;
});

// loadChanges reads what the session changed in its files; it costs the server a full read, so not on every edit.
function loadChanges() {
  const c = chat;
  if (c.agent || c.changesDue) return;
  c.changesDue = setTimeout(async () => {
    c.changesDue = 0;
    if (c !== chat) return;
    try { c.changed = (await api(query("/api/changed", at()))).files; } catch { return; }
    if (c === chat) drawTray();
  }, c.changed ? 5000 : 0);
}
function drawTray() {
  const t = chat.tasks ?? {};
  const files = chat.changed ?? [];
  const all = [...(t.agents ?? []).map((a) => ({ ...a, kind: "agent" })), ...(t.shells ?? []).map((s) => ({ ...s, kind: "shell" })), ...(t.monitors ?? []).map((s) => ({ ...s, kind: "monitor" }))];
  const running = all.filter((x) => x.running);
  all.sort((x, y) => !!y.running - !!x.running);
  const tray = $("tray");
  tray.hidden = !all.length && !t.workflows?.length && !files.length;
  if (tray.hidden) return;
  const sig = JSON.stringify([all.map((x) => [x.id, x.running, x.tool, x.target]), t.workflows, chat.trayOpen, sum(files)]);
  if (sig === chat.traySig && tray.childElementCount) return;
  chat.traySig = sig;
  const count = (list, k) => list.filter((x) => x.kind === k).length;
  const say = (list) => [count(list, "agent") && plural(count(list, "agent"), "agent"), count(list, "shell") && plural(count(list, "shell"), "shell"), count(list, "monitor") && plural(count(list, "monitor"), "monitor")].filter(Boolean).join(", ");
  const label = running.length ? say(running) : say(all) + " finished";
  const scroll = tray.querySelector("ul")?.scrollTop ?? 0;
  const shown = chat.trayOpen ? all : running.slice(0, 2);
  const changes = files.length ? el("button.changes", { type: "button", "aria-label": plural(files.length, "changed file"), onclick: () => changesSheet(at(), files) },
    all.length ? "" : el("span.dim", null, plural(files.length, "changed file")), el("span.add", null, "+" + sum(files).added), el("span.del", null, "-" + sum(files).removed)) : "";
  tray.replaceChildren(el("div.trayhead", null, !all.length && !t.workflows?.length ? "" :
    el("button.traybar", { type: "button", "aria-expanded": String(!!chat.trayOpen), onclick: () => { chat.trayOpen = !chat.trayOpen; drawTray(); } },
      icon(running.length ? "working" : "done", running.length ? "s-working" : "s-idle"), el("span", null, label), el("span.dim", null, chat.trayOpen ? "" : all.length > shown.length ? "all " + all.length : ""), icon("chevron", "turn")), changes),
    el("ul", null, (t.workflows ?? []).map((w) => el("li.workflow", null, icon("workflow", "agent"), el("span.words", null, el("b", null, w.name), [w.phase, ...(w.agents ?? [])].filter(Boolean).map((x) => " · " + x)))),
      shown.map((x) => el("li", null, task(x)))));
  if (tray.querySelector("ul")) tray.querySelector("ul").scrollTop = scroll;
}
function task(x) {
  const kids = [icon(x.kind, x.running ? x.kind : "s-idle"), el("span.name", { dir: "auto" }, x.description || x.command || x.type), x.running && x.started ? ticking(x.started) : el("span.time", null, x.running ? "" : ago(x.last_activity ?? x.started)),
    el("span.sub", { dir: "auto" }, x.kind === "agent" ? (x.running ? (x.tool ? doingName(x.tool) + (x.target ? " " + x.target : "") : "thinking") : x.type + " · finished") : x.description ? x.command : x.kind)];
  return x.kind === "agent" ? el("a.task", { href: linkTo(chat.pane, x.id) }, kids)
    : el("button.task", { type: "button", onclick: () => shellSheet({ pane: chat.pane, session: chat.session }, x) }, kids);
}

// Prompts

function hidePrompt() {
  if (!$("prompt").hidden) { $("prompt").hidden = true; $("prompt").replaceChildren(); }
  if (chat) chat.asked = "";
}
async function pollPrompt() {
  const c = chat;
  const id = rowOf(c.pane)?.id ?? ""; // "" while a new session asks to trust its folder
  if (c.asking || c.answering) return;
  c.asking = true;
  try {
    const p = await api(query("/api/prompt", { pane: c.pane, session: id }));
    if (c !== chat || c.answering) return;
    if (!p) { // for a moment it may be the terminal redrawing; once answered, the session stops waiting
      c.empty ??= Date.now();
      if (Date.now() - c.empty > 2500) hidePrompt();
      return;
    }
    c.empty = null;
    unnote("prompt");
    if (p.id !== c.asked) { c.asked = p.id; drawPrompt(p, id); }
  } catch (err) {
    if (c === chat && err.status && err.status !== 401) { hidePrompt(); note(rowOf(c.pane)?.reason ? "Waiting: " + rowOf(c.pane).reason + ". Answer it on your Mac." : err.message, false, "prompt"); }
  } finally { c.asking = false; }
}
function drawPrompt(p, session) {
  const c = chat;
  const error = el("p.error", { role: "alert" });
  const box = $("prompt");
  const stick = atEnd();
  const ready = Date.now() + 600; // a tap meant for what was here a moment ago is not an answer
  const send = async (option, text) => {
    if (Date.now() < ready) return;
    c.answering = true;
    for (const b of box.querySelectorAll("button")) b.disabled = true;
    error.textContent = "";
    try {
      await api("/api/answer", { pane: c.pane, session, id: p.id, option, text });
      if (c === chat) { hidePrompt(); c.asked = p.id; note(""); }
      refresh();
    } catch (err) {
      error.textContent = err.message;
      for (const b of box.querySelectorAll("button")) b.disabled = false;
    } finally { c.answering = false; }
  };
  const options = p.options ?? [];
  let answers;
  if (!options.length) {
    answers = [el("p.dim", null, "This one can only be answered on your Mac.")];
  } else if (p.multi) {
    const picked = new Set();
    let own = "";
    const done = el("button.primary.wide", { type: "button", disabled: true, onclick: () => send([...picked].join(","), own || undefined) }, "Send answers");
    answers = [...options.map((o) => o.text ? el("textarea", { rows: 1, dir: "auto", "aria-label": o.label, placeholder: o.label, oninput: (e) => {
      own = e.target.value.trim();
      if (own) picked.add(o.key); else picked.delete(o.key);
      done.disabled = !picked.size;
    } }) : el("label.option", null, el("input", { type: "checkbox", onchange: (e) => { if (e.target.checked) picked.add(o.key); else picked.delete(o.key); done.disabled = !picked.size; } }),
      el("span", { dir: "auto" }, o.label, o.description && el("small", null, o.description)))), done];
  } else {
    answers = options.flatMap((o, i) => {
      if (o.text && p.kind === "permission") return [el("button.option", { type: "button", onclick: () => send(o.key) }, "No"), reply({ ...o, label: "No, and tell Claude what to do instead", placeholder: "No, do this instead…" }, send)];
      if (o.text) return reply(o, send);
      return el("button.option" + (!i && (p.kind === "question" ? /^submit/i : /^yes/i).test(o.label) ? ".primary" : ""), { type: "button", onclick: () => send(o.key) }, el("span", { dir: "auto" }, o.label.replace(/ \(shift\+tab\)$/, ""), o.description && el("small", null, o.description)));
    });
  }
  box.replaceChildren(el("h3", { dir: "auto" }, p.title, p.step && el("span.dim", null, " " + p.step)), p.detail ? el("pre", { tabIndex: 0 }, p.detail.split("\n").map((l) => el("span" + (/^\s*\d+ \+/.test(l) ? ".add" : /^\s*\d+ -/.test(l) ? ".del" : ""), null, l + "\n"))) : "", ...answers, error);
  box.hidden = false;
  if (!session) log.replaceChildren(el("p.hint", null, "This session starts once you answer below.")); // nothing to load yet
  $("composer").hidden = true;
  note("");
  if (stick) toEnd();
}
// reply is an option that takes the user's own words.
function reply(o, send) {
  const text = el("textarea", { rows: 1, dir: "auto", "aria-label": o.label, placeholder: o.placeholder ?? o.label });
  const button = el("button.primary", { disabled: true, "aria-label": "Send reply" }, icon("send"));
  text.addEventListener("input", () => { button.disabled = !text.value.trim(); });
  return el("form.reply", { onsubmit: (e) => { e.preventDefault(); send(o.key, text.value.trim()); } }, text, button);
}

$("more").addEventListener("click", () => { const r = chat && rowOf(chat.pane); if (r) menuSheet(r); });
