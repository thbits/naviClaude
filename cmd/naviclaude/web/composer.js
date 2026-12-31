import { $, act, api, el, icon, openSheet, query } from "./ui.js";
import { isStarting, refresh, rowOf, store } from "./store.js";
import { addPending, at, current, drawChrome, drawPending, dropPending, messages, note, splitFiles } from "./chat.js";

const text = $("text");
const box = $("composer");

// Drafts outlive a reload: phones drop background pages often.
let drafts = {};
try { drafts = JSON.parse(localStorage.getItem("drafts")) ?? {}; } catch { /* private mode: they last as long as the page */ }
function saveDraft(key, value) {
  delete drafts[key];
  if (value) drafts[key] = value;
  try { localStorage.setItem("drafts", JSON.stringify(Object.fromEntries(Object.entries(drafts).slice(-20)))); } catch { /* as above */ }
}

// What is in the message box of each chat: it outlives leaving the chat while a send or an upload runs.
const boxes = new Map();
export const chatKey = (c) => c.pane + " " + (c.agent ?? "");
function boxOf(c) {
  const k = chatKey(c);
  if (!boxes.has(k)) boxes.set(k, { key: "", text: null, files: [], sending: false });
  return boxes.get(k);
}
const shown = (c) => !!current() && chatKey(current()) === chatKey(c);
function setText(c, value) {
  const b = boxOf(c);
  b.text = value;
  if (b.key) saveDraft(b.key, value);
  if (shown(c) && text.value !== value) text.value = value;
}

export function openComposer() {
  text.value = "";
  drawFiles();
  $("slash").hidden = true;
  for (const id of ["mode", "model", "offer"]) $(id).hidden = true;
}

// forgetOther empties the box when another Claude runs in the pane than the one it was filled for,
// as after a tmux restart. The draft stays saved for its own session.
function forgetOther(c, r) {
  if (!r?.id) return;
  const b = boxOf(c);
  if (b.key && b.pid !== r.pid && b.key !== r.id + " " + (c.agent ?? "")) {
    boxes.delete(chatKey(c));
    text.value = "";
    dropPending(c);
    drawFiles();
  }
  boxOf(c).pid = r.pid;
}

// drawComposer fits the message box to the session's state.
export function drawComposer(r) {
  const c = current();
  forgetOther(c, r);
  const b = boxOf(c);
  const key = r?.id ? r.id + " " + (c.agent ?? "") : b.key;
  if (r && (key !== b.key || b.text === null)) { // a new session gets its id late, and /clear changes it: the draft moves along
    const words = b.text || text.value || drafts[key] || "";
    if (b.key) saveDraft(b.key, "");
    b.key = key;
    setText(c, words);
  } else if (r && !c.filled) text.value = b.text;
  if (r) c.filled = true;
  const asking = r?.status === "waiting" && !c.agent;
  box.hidden = (store.loaded && !r && !isStarting(c.pane)) || (asking && !$("prompt").hidden);
  const busy = r?.status === "working" && !c.agent && !r.activity?.turn_ended;
  const offered = b.files.length || b.sending ? "" : suggestion(c, r);
  text.placeholder = c.agent ? "Message this agent" : busy ? "Add to what Claude is doing" : offered || "Message Claude";
  $("offer").hidden = !offered || !!text.value;
  $("offer").setAttribute("aria-label", "Take the suggestion: " + offered);
  $("attach").hidden = !!c.agent;
  $("stop").hidden = !busy;
  $("send").disabled = !r || (!text.value.trim() && !b.files.length) || b.sending || b.files.some((f) => !f.path);
  if (r && !c.agent && !asking && c.session && c.controlsFor !== r.status + r.model) { c.controlsFor = r.status + r.model; loadControls(c); }
}

// suggestion is the next prompt Claude offers in the terminal's empty box, asked for after each turn.
function suggestion(c, r) {
  if (c.agent || !c.session || !["idle", "done"].includes(r?.status)) { c.offered = c.offerFor = ""; return ""; }
  if (c.offerFor !== r.last_activity) { c.offerFor = r.last_activity; loadSuggestion(c, r.last_activity); }
  return c.offered || "";
}
async function loadSuggestion(c, turn) {
  for (const wait of [0, 2000, 3000, 5000]) { // Claude thinks of it only after its reply is out
    await new Promise((done) => setTimeout(done, wait));
    if (c !== current() || c.offerFor !== turn) return;
    let offer = "";
    try { offer = (await api(query("/api/suggestion", { pane: c.pane, session: c.session }))).text; } catch { /* the box works without it */ }
    if (c !== current() || c.offerFor !== turn) return;
    if (offer !== (c.offered || "")) { c.offered = offer; drawChrome(); }
    if (offer) return;
  }
}
// takeSuggestion only fills the box: sending stays a tap of its own.
function takeSuggestion() {
  const c = current();
  setText(c, c.offered);
  drawChrome();
  if (!matchMedia("(pointer: coarse)").matches) text.focus(); // on a phone the keyboard would cover the chat
}
$("offer").addEventListener("click", takeSuggestion);

box.addEventListener("submit", async (e) => {
  e.preventDefault();
  const c = current();
  if (!c || $("send").disabled) return;
  const b = boxOf(c);
  const files = b.files;
  const typed = text.value;
  const title = rowOf(c.pane)?.title;
  const to = at();
  const message = [typed.trim(), ...files.map((f) => "@" + f.path)].filter(Boolean).join(" "); // Claude reads an @ file without asking first
  b.sending = true;
  c.offered = ""; // it was about the turn before this message
  note("");
  const sent = addPending(c, { text: message, label: "sending" });
  b.files = [];
  b.text = text.value = ""; // the saved draft stays until the message is out
  drawFiles();
  $("slash").hidden = true;
  drawChrome();
  try {
    await api("/api/send", { ...to, text: message });
    if (b.key) saveDraft(b.key, b.text); // what was typed meanwhile
    if (to.session && rowOf(c.pane)?.id !== to.session) { dropPending(c, sent); refresh(); return; } // it was a /clear
    const queued = rowOf(c.pane)?.status === "working" && !c.agent;
    sent.label = queued ? "queued" : "sent";
    if (queued) sent.takeBack = (button) => takeBack(c, button);
    drawPending();
    refresh();
  } catch (err) {
    dropPending(c, sent);
    if (boxOf(c) !== b) { note("Not sent to “" + title + "”: it has ended. " + err.message, true); return; } // the box is another session's now
    b.files = [...files, ...b.files];
    setText(c, [typed, b.text].filter(Boolean).join("\n"));
    drawFiles();
    if (!shown(c)) note("Not sent to “" + title + "”, it is back in its message box. " + err.message, true);
    else if (err.kind === "draft") offerDraft(c, err.message);
    else if (!err.offline || $("offline").hidden) note(err.message, true); // the bar above says it already
  } finally {
    b.sending = false;
    if (current()) drawChrome();
  }
});
// takeBack returns what Claude has not read yet to the message box.
async function takeBack(c, button) {
  button.disabled = true;
  try {
    const r = await api("/api/unqueue", { pane: c.pane, session: c.session });
    dropPending(c);
    giveBack(c, r);
    if (shown(c)) text.focus();
  } catch (err) { button.disabled = false; if (shown(c)) note(err.message, true); }
}
// giveBack puts a message that was in the terminal into the message box, before what is there.
function giveBack(c, r) {
  const { files, words } = splitFiles(r.text);
  const b = boxOf(c);
  b.files = [...files, ...b.files];
  setText(c, [words, b.text].filter(Boolean).join("\n"));
  if (!shown(c)) return;
  note(r.note ?? "", !!r.note);
  drawFiles();
  drawChrome();
}
// offerDraft is the way out when text left in the terminal keeps messages from being sent.
function offerDraft(c, message) {
  note(message, true);
  const b = el("button.link", { type: "button", onclick: async () => {
    b.disabled = true;
    try { giveBack(c, await api("/api/draft", { pane: c.pane, session: c.session })); } catch (err) { if (shown(c)) note(err.message, true); }
  } }, "Bring it here");
  $("note").append(" ", b);
}
text.addEventListener("input", () => {
  const c = current();
  if (!c) return;
  setText(c, text.value);
  drawChrome();
  drawSlash();
});
text.addEventListener("keydown", (e) => {
  if ((e.key === "Tab" || e.key === "ArrowRight") && !e.shiftKey && !$("offer").hidden) { // as in the terminal
    e.preventDefault();
    takeSuggestion();
    return;
  }
  // On a phone Enter is the only way to start a new line.
  if (e.key === "Enter" && !e.shiftKey && !e.isComposing && !matchMedia("(pointer: coarse)").matches) {
    e.preventDefault();
    box.requestSubmit();
  }
});
$("stop").addEventListener("click", async () => {
  const c = current();
  $("stop").disabled = true;
  try {
    const r = await api("/api/stop", { pane: c.pane, session: c.session });
    if (r?.text) giveBack(c, r); // Claude had not answered yet, so the message is yours again
    if (shown(c) && !r?.note) { note("Stopping…"); setTimeout(() => $("note").textContent === "Stopping…" && note(""), 3000); }
  } catch (err) { if (shown(c)) note(err.message, true); }
  $("stop").disabled = false;
  messages.kick();
  refresh();
});

// Photos and files

$("attach").addEventListener("click", () => $("pick").click());
$("pick").addEventListener("change", () => { for (const f of $("pick").files) attach(f); $("pick").value = ""; });
text.addEventListener("paste", (e) => { for (const f of e.clipboardData?.files ?? []) { e.preventDefault(); attach(f); } });

async function attach(file) {
  const c = current();
  if (!c || c.agent) return;
  const f = { name: file.name || "photo.jpg" };
  const b = boxOf(c);
  b.files.push(f);
  drawFiles();
  drawChrome();
  try {
    const blob = await shrink(file, f);
    f.path = (await api(query("/api/upload", { pane: c.pane, session: c.session, name: f.name }), blob)).path;
  } catch (err) {
    b.files = b.files.filter((x) => x !== f);
    if (shown(c)) note(f.name + " was not sent: " + err.message, true);
  }
  if (shown(c)) { drawFiles(); drawChrome(); }
}

// shrink turns a phone's photo into a JPEG Claude can read, no larger than it uses.
async function shrink(file, f) {
  if (!/^image\/(jpeg|png|webp|hei[cf])$/.test(file.type) || (file.size < 1.5e6 && !/hei[cf]/.test(file.type))) return file;
  try {
    const img = await createImageBitmap(file);
    const by = Math.min(1, 2000 / Math.max(img.width, img.height));
    const cv = Object.assign(document.createElement("canvas"), { width: Math.round(img.width * by), height: Math.round(img.height * by) });
    cv.getContext("2d").drawImage(img, 0, 0, cv.width, cv.height);
    const blob = await new Promise((r) => cv.toBlob(r, "image/jpeg", .88));
    if (!blob) return file;
    f.name = f.name.replace(/\.\w+$/, "") + ".jpg";
    return blob;
  } catch { return file; }
}

function drawFiles() {
  const c = current();
  const b = c && boxOf(c);
  const list = b?.files ?? [];
  $("files").hidden = !list.length;
  $("files").replaceChildren(...list.map((f) => el("li", null, icon(f.path ? "file" : "working", f.path ? "" : "s-working"), el("span", null, f.name),
    el("button", { type: "button", "aria-label": "Remove " + f.name, onclick: () => { b.files = b.files.filter((x) => x !== f); drawFiles(); drawChrome(); } }, icon("x")))));
}

// Slash commands

const commands = new Map(); // session -> its commands
async function drawSlash() {
  const c = current();
  const typed = text.value.match(/^\/([\w:.-]*)$/)?.[1].toLowerCase();
  if (typed === undefined || c.agent || !c.session) { $("slash").hidden = true; return; }
  if (!commands.has(c.session)) commands.set(c.session, api(query("/api/commands", at())).then((r) => r.commands).catch(() => { commands.delete(c.session); return []; }));
  const all = await commands.get(c.session);
  if (c !== current() || !text.value.startsWith("/" + typed)) return;
  const hits = all.filter((x) => x.name.toLowerCase().includes(typed)).sort((a, b) => b.name.toLowerCase().startsWith(typed) - a.name.toLowerCase().startsWith(typed));
  $("slash").hidden = !hits.length;
  $("slash").replaceChildren(...hits.slice(0, 40).map((x) => el("li", null, el("button", { type: "button", onclick: () => {
    setText(c, "/" + x.name + " ");
    $("slash").hidden = true;
    drawChrome();
    text.focus();
  } }, el("b", null, "/" + x.name), x.hint && el("span.dim", null, " " + x.hint), x.description && el("small", null, x.description)))));
  $("slash").scrollTop = 0;
}

// Mode, model and effort

const modeSays = {
  manual: "Asks before it edits files or runs commands", "accept edits": "Edits files without asking, asks before other commands",
  plan: "Looks around and proposes a plan, changes nothing", auto: "Works on its own and asks only when something looks risky",
};
async function loadControls(c) {
  let k;
  try { k = await api(query("/api/controls", at())); } catch { return; } // the chips stay away
  if (c !== current()) return;
  c.controls = k;
  chip("mode", k.modes?.length > 1 && (k.modes.find((m) => m.key === k.mode)?.label ?? k.mode), () => modeSheet(c));
  // Before the first reply nothing says which model runs, and it can be changed all the same.
  chip("model", k.models?.length && (rowOf(c.pane)?.model || (k.models.find((m) => m.key === k.model)?.label ?? k.model) || "Model"), () => modelSheet(c));
}
const labels = { mode: "Mode", model: "Model" };
function chip(id, label, onclick) {
  const b = $(id);
  b.hidden = !label;
  b.setAttribute("aria-label", label === labels[id] ? label : labels[id] + ": " + label);
  b.onclick = onclick;
  b.replaceChildren(el("span", null, label || ""), icon("chevron", "turn"));
}

function choices(c, field, list, now, says = {}) {
  const error = el("p.error", { role: "alert" });
  return el("div.picks", { role: "group", "aria-label": field }, list.map((o) => {
    const b = el("button.pick", { type: "button", "aria-pressed": String(o.key === now), onclick: async () => {
      const done = await act(b, error, async () => { await api("/api/controls", { ...at(), [field]: o.key }); return true; });
      if (!done || c !== current()) return;
      for (const x of b.parentElement.querySelectorAll(".pick")) x.setAttribute("aria-pressed", String(x === b));
      loadControls(c);
      refresh();
    } }, el("span", null, o.label, says[o.key] && el("small", null, says[o.key])), icon("check"));
    return b;
  }), error);
}
const modeSheet = (c) => openSheet("Mode", choices(c, "mode", c.controls.modes, c.controls.mode, modeSays));
const modelSheet = (c) => openSheet("Model", [el("p.dim", null, "Claude also keeps your choice for new sessions."), choices(c, "model", c.controls.models, c.controls.model),
  c.controls.efforts?.length ? [el("p.label", null, "Effort"), choices(c, "effort", c.controls.efforts, c.controls.effort)] : []].flat());
