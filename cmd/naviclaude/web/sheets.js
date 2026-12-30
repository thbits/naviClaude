import { act, ago, api, block, closeSheet, el, icon, openSheet, plural, query, tokens } from "./ui.js";
import { current } from "./chat.js";
import { linkTo, refresh, rows, store } from "./store.js";

const go = (pane) => { closeSheet(); refresh(); location.hash = linkTo(pane); };
const errorBox = () => el("p.error", { role: "alert" });

// groupPicker chooses among the tmux sessions, or names a new one; not leaves one of them out.
function groupPicker(preferred, not) {
  const all = store.groups.map((g) => g.name);
  const names = all.filter((n) => n !== not);
  let value = names.includes(preferred) ? preferred : names[0] ?? null; // null is a new one
  const name = el("input", { type: "text", "aria-label": "Name of the new tmux session", autocomplete: "off", autocapitalize: "off", spellcheck: false, maxLength: 100, hidden: value !== null });
  const choice = (n, label) => el("label", null, el("input", { type: "radio", name: "group", checked: n === value, onchange: () => {
    value = n;
    name.hidden = n !== null;
    if (n === null) name.focus();
  } }), el("span", { dir: "auto" }, label));
  const picker = {
    box: el("div.group-picker", null, el("div.choices", { role: "radiogroup", "aria-label": "tmux session" }, names.map((n) => choice(n, n)), choice(null, "New…")), name),
    get value() { return value ?? (name.value.trim() || name.placeholder); },
    // suggest offers a folder's name for a new session, as the terminal does.
    suggest(path) {
      const base = (path?.split("/").filter(Boolean).at(-1) ?? "claude").replace(/[.:]/g, "-");
      let free = base;
      for (let i = 2; all.includes(free); i++) free = base + "-" + i;
      name.placeholder = free;
    },
  };
  picker.suggest();
  return picker;
}

// inUse is the folders of the open sessions, latest first: most new work starts in one of them.
function inUse(dirs) {
  const home = dirs.find((d) => d.label === "~")?.path;
  return rows().filter((r) => r.cwd).sort((a, b) => new Date(b.last_activity) - new Date(a.last_activity))
    .map(({ cwd }) => ({ path: cwd, label: home && (cwd + "/").startsWith(home + "/") ? "~" + cwd.slice(home.length) : cwd }));
}

export function newSheet(preferred) {
  const group = groupPicker(preferred);
  const error = errorBox();
  let cwd = "";
  const start = el("button.primary.wide", { type: "submit", disabled: true }, "Pick a folder to start");
  const pick = (path) => { cwd = path; group.suggest(path); start.disabled = !path; start.textContent = path ? "Start session" : "Pick a folder to start"; };
  const dirs = el("ul.dirs");
  const search = el("input", { type: "search", id: "dir", placeholder: "Search folders", autocomplete: "off", autocapitalize: "off", spellcheck: false, oninput: () => { clearTimeout(timer); timer = setTimeout(load, 150); } });
  let timer = 0;
  let asked = 0;
  async function load() {
    const n = ++asked;
    try {
      const r = await api(query("/api/dirs", { q: search.value.trim() }));
      if (n !== asked) return;
      if (!search.value.trim()) r.dirs = [...inUse(r.dirs), ...r.dirs].filter((d, i, all) => all.findIndex((x) => x.path === d.path) === i);
      dirs.replaceChildren(...(r.dirs.length ? r.dirs.map((d) => el("li", null, el("label", null,
        el("input", { type: "radio", name: "dir", checked: d.path === cwd, onchange: () => pick(d.path) }),
        icon("folder"), el("span", null, d.label)))) : [el("li.empty", null, "No folder matches. Type a full path to use it.")]));
      if (!r.dirs.some((d) => d.path === cwd)) pick(search.value.startsWith("/") ? search.value.trim() : "");
    } catch (err) { if (n === asked) error.textContent = err.message; }
  }
  const text = el("textarea", { id: "first", rows: 2, dir: "auto", placeholder: "Optional" });
  openSheet("New session", el("form", { onsubmit: async (e) => {
    e.preventDefault();
    const r = await act(start, error, () => api("/api/new", { group: group.value, cwd, text: text.value.trim() }));
    if (r) go(r.pane_id);
  } }, el("label", { htmlFor: "dir" }, "Folder"), search, dirs, el("p.label", null, "tmux session"), group.box,
  el("label", { htmlFor: "first" }, "First message"), text, error, start));
  load();
}

export function resumeSheet(r) {
  const group = groupPicker(r.project);
  group.suggest(r.cwd);
  const error = errorBox();
  const open = (cls, label, fork) => {
    const b = el("button" + cls, { type: "button", onclick: async () => {
      const done = await act(b, error, () => api("/api/resume", { id: r.id, group: group.value, fork }));
      if (!done) return;
      if (fork) store.copies.add(done.pane_id);
      go(done.pane_id);
    } }, label);
    return b;
  };
  openSheet("Resume", [el("p.strong", { dir: "auto" }, r.title), el("p.dim", null, r.project + " · closed " + ago(r.last_activity)),
    el("p.label", null, "Open it in tmux session"), group.box, error, open(".primary.wide", "Resume session", false),
    open(".wide", "Resume a copy, keep this one as it is", true),
    el("button.item", { type: "button", onclick: () => copySheet(r) }, icon("copy"), "Copy…"),
    r.cwd && el("button.item", { type: "button", onclick: () => macSheet(r, { id: r.id }) }, icon("mac"), "Open on your Mac…")]);
}

// copySheet offers what the terminal's menu copies; each goes to this device's clipboard.
function copySheet(r) {
  openSheet("Copy", [["Session name", r.name], ["Session ID", r.id], ["Project path", r.cwd], ["Branch", r.branch], ["Resume command", r.resume]].filter(([, v]) => v).map(([label, value]) => {
    const b = el("button.item", { type: "button", onclick: async () => {
      let mark = "check";
      try { await navigator.clipboard.writeText(value); } catch { mark = "x"; }
      b.firstChild.replaceWith(icon(mark));
    } }, icon("copy"), el("span.words", null, label, el("small", null, value)));
    return b;
  }));
}

// macSheet does things on the computer's own screen.
function macSheet(r, target) {
  const error = errorBox();
  const item = (what, sign, label, done) => {
    const b = el("button.item", { type: "button", onclick: async () => {
      if (await act(b, error, async () => { await api("/api/mac", { ...target, what }); return true; })) b.replaceChildren(icon("check"), done);
    } }, icon(sign), label);
    return b;
  };
  openSheet("Open on your Mac", [r.pane_id && item("show", "shell", "Show this session in the terminal", "Shown in the terminal"),
    r.cwd && item("editor", "edit", "Open its folder in the editor", "Opened in the editor"),
    r.cwd && item("folder", "folder", "Open its folder in Finder", "Opened in Finder"), error].filter(Boolean));
}

function moveSheet(r) {
  const from = store.groups.find((g) => g.rows.some((x) => x.pane_id === r.pane_id))?.name;
  const group = groupPicker(undefined, from);
  group.suggest(r.cwd);
  const error = errorBox();
  const move = el("button.primary.wide", null, "Move session");
  openSheet("Move to tmux session", el("form", { onsubmit: async (e) => {
    e.preventDefault();
    if (await act(move, error, async () => { await api("/api/move", { pane: r.pane_id, session: r.id, group: group.value }); return true; })) { closeSheet(); refresh(); }
  } }, el("p.dim", null, "Now in " + from + ". Its whole tmux window moves."), group.box, error, move));
}

export const sum = (files) => files.reduce((n, f) => ({ added: n.added + (f.added ?? 0), removed: n.removed + (f.removed ?? 0) }), { added: 0, removed: 0 });
const lines = (f) => [el("span.add", null, "+" + f.added), el("span.del", null, "-" + f.removed)];

// changesSheet lists what the session changed; a file opens to its diff.
export function changesSheet(target, files) {
  openSheet(plural(files.length, "changed file"), files.map((f) => {
    const body = el("div", null, el("p.dim", null, "Loading…"));
    let asked = false;
    return el("details.file", { open: files.length === 1, ontoggle: async (e) => {
      if (!e.target.open || asked) return;
      asked = true;
      try {
        const r = await api(query("/api/diff", { ...target, id: f.id }));
        body.replaceChildren(r.diff ? block(r.diff.replace(/^[\s\S]*?(?=^@@)/m, ""), true) : el("p.dim", null, "No text changes to show."), r.truncated ? el("p.dim", null, "The rest is too long to show here.") : "");
      } catch (err) { asked = false; body.replaceChildren(el("p.error", null, err.message)); }
    } }, el("summary", null, icon("chevron", "turn"), el("span.words", null, f.path), lines(f)), body);
  }));
}

const gauge = (part) => el("span.gauge" + (part > .85 ? ".full" : ""), null, Object.assign(el("i"), { style: "width:" + Math.min(100, Math.round(part * 100)) + "%" }));

export function menuSheet(r) {
  const error = errorBox();
  const target = { pane: r.pane_id, session: r.id };
  const pin = el("button.item", { type: "button", onclick: async () => {
    if (await act(pin, error, async () => { await api("/api/pin", { ...target, pinned: !r.pinned }); return true; })) { closeSheet(); refresh(); }
  } }, icon("pin"), r.pinned ? "Unpin" : "Pin to the top of its group");
  const unread = ["idle", "done"].includes(r.status) && el("button.item", { type: "button", onclick: async () => {
    if (await act(unread, error, async () => { await api("/api/unread", target); return true; })) {
      if (current()) current().seen = true; // or the open chat would clear the mark again
      closeSheet();
      location.hash = "";
      refresh();
    }
  } }, icon("done"), "Set as unread");
  const changed = el("button.item", { type: "button", hidden: true });
  api(query("/api/changed", target)).then(({ files }) => {
    if (!files.length) return;
    changed.replaceChildren(icon("file"), el("span.words", null, plural(files.length, "changed file")), ...lines(sum(files)));
    changed.onclick = () => changesSheet(target, files);
    changed.hidden = false;
  }).catch(() => {}); // the menu works without it
  openSheet(r.title, [
    el("dl", null, el("dt", null, "Folder"), el("dd", null, r.cwd || r.project), r.branch && [el("dt", null, "Branch"), el("dd", null, r.branch)],
      r.model && [el("dt", null, "Model"), el("dd", null, r.model)],
      r.ctx?.limit && [el("dt", null, "Context"), el("dd", null, tokens(r.ctx.used) + " of " + tokens(r.ctx.limit), gauge(r.ctx.used / r.ctx.limit))]),
    changed,
    el("button.item", { type: "button", onclick: () => renameSheet(r) }, icon("edit"), "Rename"), pin, unread,
    el("button.item", { type: "button", onclick: () => moveSheet(r) }, icon("move"), "Move to tmux session…"),
    el("button.item", { type: "button", onclick: () => copySheet(r) }, icon("copy"), "Copy…"),
    el("button.item", { type: "button", onclick: () => macSheet(r, target) }, icon("mac"), "Open on your Mac…"),
    el("button.item.bad", { type: "button", onclick: () => killSheet(r) }, icon("x"), "Kill session"), error]);
}

function renameSheet(r) {
  const error = errorBox();
  const input = el("input", { id: "newname", value: r.title, dir: "auto", autocomplete: "off", required: true });
  const save = el("button.primary.wide", null, "Save name");
  openSheet("Rename session", el("form", { onsubmit: async (e) => {
    e.preventDefault();
    if (await act(save, error, async () => { await api("/api/rename", { pane: r.pane_id, session: r.id, title: input.value.trim() }); return true; })) { closeSheet(); refresh(); }
  } }, el("label", { htmlFor: "newname" }, "Name"), input, error, save));
  input.select();
}

function killSheet(r) {
  const error = errorBox();
  const kill = el("button.danger.wide", { type: "button", onclick: async () => {
    if (await act(kill, error, async () => { await api("/api/kill", { pane: r.pane_id, session: r.id }); return true; })) { closeSheet(); location.hash = ""; refresh(); }
  } }, "Kill session");
  openSheet("Kill this session?", [el("p.strong", { dir: "auto" }, r.title),
    el("p.dim", null, "Claude stops right away, along with its agents and shells. The conversation is kept: you can resume it from Closed."), error, kill,
    el("button.wide", { type: "button", onclick: closeSheet }, "Keep it running")]);
}

export function shellSheet(target, shell) {
  const out = el("pre.output", { tabIndex: 0 }, "Loading…");
  let live = true;
  async function load() {
    try {
      const r = await api(query("/api/shell", { ...target, id: shell.id }));
      if (!live) return;
      const atEnd = out.scrollHeight - out.scrollTop - out.clientHeight < 40;
      out.textContent = r.output || (r.running ? "No output yet." : "It printed nothing.");
      if (atEnd) out.scrollTop = out.scrollHeight;
      if (r.running) setTimeout(() => live && load(), 1500);
    } catch (err) {
      if (!live) return;
      if (out.textContent === "Loading…" || !err.offline) out.textContent = err.message;
      if (err.offline || err.status >= 500) setTimeout(() => live && load(), 3000);
    }
  }
  openSheet(shell.description || "Shell", [el("pre.command", null, shell.command), out], () => { live = false; });
  load();
}
