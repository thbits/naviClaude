import { $, ago, api, doingName, el, icon, plural, statusIcon } from "./ui.js";
import { attention, linkTo, refresh, store } from "./store.js";
import { resumeSheet } from "./sheets.js";

const names = { waiting: "waiting", done: "done", working: "working", idle: "idle" };
const drawn = new Map(); // row key -> {sig, node}: unchanged rows keep their node
let closed = { open: false, rows: null, error: "" };

// found reports whether every word of the search is somewhere in the row, as in the terminal.
const found = (r, group = "") => { const all = [r.title, r.summary, r.project, r.branch, group].join(" ").toLowerCase(); return (store.search ?? "").toLowerCase().split(/\s+/).every((w) => all.includes(w)); };

// A redraw under a finger or a mouse button would eat the click, so it waits for the release.
let pressed = false;
let missed = null;
$("list").addEventListener("pointerdown", () => { pressed = true; });
for (const up of ["pointerup", "pointercancel"]) addEventListener(up, () => setTimeout(() => {
  pressed = false;
  if (missed) drawList(...missed);
}, 60));

export function drawList(current) {
  if (!store.loaded) return; // the page says that it is loading
  if (pressed) { missed = [current]; return; }
  missed = null;
  drawCounts();
  const seen = new Set();
  const groups = store.groups.map((g) => drawGroup(g, current, seen)).filter(Boolean);
  if (!store.filter) groups.push(drawClosed(seen));
  if (store.loaded && !store.groups.length) {
    groups.unshift(el("div.empty", null, el("p", null, "No Claude sessions are running in tmux."),
      el("p", null, "Start one here, or run claude in a tmux window on your Mac.")));
  } else if (store.search && !groups.some((g) => g.querySelector(".row, .empty"))) {
    groups.unshift(el("div.empty", null, el("p", null, "No " + (store.filter ? names[store.filter] + " " : "") + "session matches “" + store.search + "”."),
      store.filter && el("button", { type: "button", onclick: () => setFilter("") }, "Search all sessions")));
  } else if (store.filter && !groups.length) {
    groups.push(el("div.empty", null, el("p", null, "Nothing is " + names[store.filter] + " right now."),
      el("button", { type: "button", onclick: () => setFilter("") }, "Show all sessions")));
  }
  for (const k of drawn.keys()) if (!seen.has(k)) drawn.delete(k);
  const focused = document.activeElement?.closest("#groups [data-key]")?.dataset.key;
  $("groups").replaceChildren(...groups);
  if (focused) $("groups").querySelector('[data-key="' + CSS.escape(focused) + '"]')?.focus({ preventScroll: true });
  drawNext();
}

function setFilter(f) {
  store.filter = store.filter === f ? "" : f;
  refresh();
  $("groups").scrollTop = 0;
}

function drawCounts() {
  const focused = [...$("counts").children].indexOf(document.activeElement);
  $("counts").replaceChildren(...Object.keys(names).map((s) => {
    const n = store.counts[s] ?? 0;
    return el("button", { type: "button", "aria-pressed": String(store.filter === s), disabled: !n && store.filter !== s, "aria-label": n + " " + names[s], onclick: () => setFilter(s) },
      icon(s, n ? "s-" + s : ""), el("b", null, String(n)), el("span", null, " " + names[s]));
  }));
  $("counts").children[focused]?.focus({ preventScroll: true });
}

function reuse(key, sig, seen, make) {
  seen.add(key);
  const old = drawn.get(key);
  if (old?.sig === sig) return old.node;
  const node = make();
  drawn.set(key, { sig, node });
  return node;
}

function drawGroup(g, current, seen) {
  const shown = g.rows.filter((r) => (!store.filter || r.status === store.filter) && found(r, g.name));
  if (!shown.length) return null;
  const open = store.filter || store.search ? true : !g.collapsed;
  const box = el("section.group", null, groupHeader(g.name, shown.length, open, g.pinned, () => toggle(g), open ? null : g.rows));
  if (!open) return box;
  const ul = el("ul");
  for (const r of shown) {
    if (r.new_section && !store.filter && !store.search) ul.append(el("li.rule", { role: "presentation" }, el("span", null, r.section)));
    ul.append(reuse("row " + r.pane_id, JSON.stringify([r, r.pane_id === current, ago(r.last_activity), ago(r.activity?.turn_start)]), seen, () => drawRow(r, r.pane_id === current)));
  }
  box.append(ul);
  return box;
}

function groupHeader(name, count, open, pinned, onclick, hiddenRows) {
  const marks = hiddenRows ? ["waiting", "done", "working"].map((s) => [s, hiddenRows.filter((r) => r.status === s).length]).filter(([, n]) => n) : [];
  return el("h2", null, el("button", { type: "button", "aria-expanded": String(open), "data-key": "group " + name, onclick },
    icon("chevron", "turn"), el("span.name", { dir: "auto" }, name), pinned && icon("pin", "pin"),
    marks.map(([s, n]) => el("span.mark", { "aria-label": n + " " + s }, icon(s, "s-" + s), String(n))),
    el("span.count", null, count === null ? "" : String(count))));
}

$("find").addEventListener("click", () => {
  const box = $("search");
  box.hidden = !box.hidden;
  $("find").setAttribute("aria-expanded", String(!box.hidden));
  if (box.hidden) { box.value = ""; store.search = ""; refresh(); return; }
  box.focus();
  loadClosed(); // a search looks through the closed ones too
});
$("search").addEventListener("input", () => { store.search = $("search").value.trim(); drawList(); $("groups").scrollTop = 0; });

async function toggle(g) {
  g.collapsed = !g.collapsed;
  g.touched = Date.now(); // keep this tap over a poll that left before it
  store.touched = { ...store.touched, [g.name]: { collapsed: g.collapsed, at: Date.now() } };
  refresh();
  await api("/api/collapse", { group: g.name, collapsed: g.collapsed }).catch(() => {});
}

function drawRow(r, current) {
  return el("li", null, el("a.row", { href: linkTo(r.pane_id), "data-key": "row " + r.pane_id, "aria-current": current ? "true" : null },
    statusIcon(r),
    el("span.name", { dir: "auto" }, r.title),
    el("span.when", null, r.background?.ultracode && el("span.ultra", null, "ultra"), r.pinned && icon("pin", "pin"), ago(r.last_activity)),
    el("span.sr", null, r.status),
    el("span.summary" + (r.summary ? "" : ".none"), { dir: "auto" }, r.summary || "no prompt yet"),
    doing(r)));
}

// doing is the third line: what the session asks, runs or failed at.
export function doing(r) {
  if (r.status === "waiting") return el("span.doing.ask", { dir: "auto" }, r.reason || "needs input");
  if (r.activity?.failure) return el("span.doing.bad", { dir: "auto" }, "failed: " + r.activity.failure);
  if (r.status !== "working") return null;
  const parts = background(r.background);
  const a = r.activity;
  if (a && !a.turn_ended) {
    parts.push(el("span.now", null, a.tool ? [el("b", null, doingName(a.tool)), a.target && " " + a.target] : "thinking"));
    if (a.turn_start) parts.push(el("span.time", null, ago(a.turn_start)));
  }
  return parts.length ? el("span.doing", null, parts) : null;
}

export function background(b) {
  if (!b) return [];
  const agents = b.agents + (b.workflow_agents ?? 0);
  return [
    agents && el("span.bg.agent", null, icon("agent"), plural(agents, "agent")),
    b.workflows && el("span.bg.agent", null, icon("workflow"), plural(b.workflows, "workflow")),
    b.shells && el("span.bg.shell", null, icon("shell"), plural(b.shells, "shell")),
    b.monitors && el("span.bg.monitor", null, icon("monitor"), plural(b.monitors, "monitor")),
  ].filter(Boolean);
}

function drawClosed(seen) {
  const rows = closed.rows?.filter((r) => found(r));
  if (store.search && rows && !rows.length) return el("section");
  const open = closed.open || !!store.search;
  const box = el("section.group.closed", null, groupHeader("Closed", rows?.length ?? null, open, false, async () => {
    closed.open = !closed.open;
    refresh();
    if (closed.open) await loadClosed();
  }));
  if (!open) return box;
  if (closed.error) box.append(el("p.empty", { role: "alert" }, closed.error));
  else if (!rows) box.append(el("p.empty", null, "Loading closed sessions…"));
  else if (!rows.length) box.append(el("p.empty", null, "Sessions you close show up here, ready to resume."));
  else {
    box.append(el("ul", null, rows.map((r) => reuse("closed " + r.id, r.title + ago(r.last_activity), seen, () =>
      el("li", null, el("button.row", { type: "button", "data-key": "closed " + r.id, onclick: () => resumeSheet(r) },
        icon("closed", "s-idle"), el("span.name", { dir: "auto" }, r.title), el("span.when", null, ago(r.last_activity)),
        el("span.summary", { dir: "auto" }, r.summary || r.project)))))));
  }
  return box;
}
async function loadClosed() {
  try {
    const r = await api("/api/closed");
    closed.rows = r.loading ? null : r.rows;
    closed.error = "";
    if (r.loading) setTimeout(() => (closed.open || !$("search").hidden) && loadClosed(), 1500);
  } catch (err) { closed.error = "Can't load closed sessions: " + err.message; }
  refresh();
}

function drawNext() {
  const [first, ...rest] = attention();
  const next = $("next");
  next.hidden = !first;
  if (!first) return;
  next.href = linkTo(first.pane_id);
  next.className = first.status;
  const why = (first.status === "waiting" ? "Needs your answer" : "Finished, not read yet") + (rest.length ? " · " + rest.length + " more" : "");
  next.replaceChildren(statusIcon(first), el("span.name", null, el("small", null, why), el("span", { dir: "auto" }, first.title)));
  next.setAttribute("aria-label", first.title + ". " + why);
}
