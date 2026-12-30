// Small DOM helpers. Text always goes in as text: transcripts are untrusted.
export const $ = (id) => document.getElementById(id);

export function el(spec, props, ...kids) {
  const [tag, ...classes] = spec.split(".");
  const e = document.createElement(tag || "div");
  if (classes.length) e.className = classes.join(" ");
  for (const [k, v] of Object.entries(props ?? {})) {
    if (v === undefined || v === null || v === false) continue;
    if (k in e && !k.startsWith("aria-")) e[k] = v;
    else e.setAttribute(k, v === true ? "" : v);
  }
  e.append(...kids.flat().filter((k) => k !== null && k !== undefined && k !== false));
  return e;
}

const SVG = "http://www.w3.org/2000/svg";
export function icon(name, cls = "") {
  const s = document.createElementNS(SVG, "svg");
  s.setAttribute("class", "i " + cls);
  s.setAttribute("aria-hidden", "true");
  const u = document.createElementNS(SVG, "use");
  u.setAttribute("href", "#i-" + name);
  s.append(u);
  // Icons drawn at different moments still blink together, as in the terminal.
  if (name === "working" || name === "waiting") s.style.animationDelay = -(Date.now() % 4800) + "ms";
  return s;
}

export const statusIcon = (r) => icon(r.restoring ? "restore" : r.status, "s-" + (r.restoring ? "restoring" : r.status));
export const plural = (n, one, many = one + "s") => n + " " + (n === 1 ? one : many);

export function ago(iso) {
  const s = (Date.now() - Date.parse(iso)) / 1000;
  if (!iso || Number.isNaN(s)) return "";
  if (s < 60) return "now";
  if (s < 3600) return Math.floor(s / 60) + "m";
  if (s < 86400) return Math.floor(s / 3600) + "h";
  return Math.floor(s / 86400) + "d";
}
export function elapsed(iso) {
  const s = Math.max(0, Math.floor((Date.now() - Date.parse(iso)) / 1000));
  if (s < 60) return s + "s";
  if (s < 3600) return Math.floor(s / 60) + "m " + (s % 60) + "s";
  return Math.floor(s / 3600) + "h " + Math.floor((s % 3600) / 60) + "m";
}
// ticking is a duration that keeps counting without a redraw.
export const ticking = (iso) => el("span.time", { "data-since": iso }, elapsed(iso));
// toolName is a tool in the user's words where its own name is internal.
// doingName is the same for a tool at work.
export const doingName = (t) => ({ AskUserQuestion: "Asking you", ExitPlanMode: "Proposing a plan", Poll: "Waiting for a script", REPL: "Running a script" })[t] ?? toolName(t);
export const toolName = (t) => ({ AskUserQuestion: "Asked", ExitPlanMode: "Proposed a plan", Poll: "Waited", REPL: "Script" })[t] ?? t.replace(/^mcp__(.+?)__/, "$1 ");
setInterval(() => {
  if (!document.hidden && $("offline").hidden) for (const e of document.querySelectorAll("[data-since]")) e.textContent = elapsed(e.dataset.since);
}, 1000);

export const tokens = (n) => (n >= 1e6 ? +(n / 1e6).toFixed(1) + "M" : n >= 1000 ? Math.round(n / 1000) + "K" : String(n));

// auth.renew signs this device in again; key.js sets it.
export const auth = { renew: null };
const open = /^\/api\/(login|pair|challenge)\b/; // what is asked without being signed in

// touched is whether the user did something since the last request: only that keeps the page open.
let touched = true;
for (const e of ["pointerdown", "keydown", "wheel", "touchmove"]) addEventListener(e, () => { touched = true; }, { capture: true, passive: true });

export async function api(url, body, signal, again) {
  let r;
  const active = touched ? { "X-Touched": "1" } : {};
  touched = false;
  const raw = body instanceof Blob;
  try {
    r = await fetch(url, body ? { method: "POST", headers: { ...active, "Content-Type": raw ? "application/octet-stream" : "application/json" }, body: raw ? body : JSON.stringify(body), signal } : { headers: active, signal });
  } catch (err) {
    touched ||= !!active["X-Touched"];
    if (signal?.aborted) throw err;
    throw Object.assign(new Error("Can't reach your Mac."), { offline: true });
  }
  if (r.status === 404 && r.headers.get("Content-Type")?.startsWith("text/html")) { // what the Mac tells strangers
    if (!open.test(url)) dispatchEvent(new Event("signedout"));
    throw Object.assign(new Error("Your Mac doesn't know this device, or the code was used or has expired. Scan a new one."), { status: 401 });
  }
  if (r.status === 401 && !open.test(url)) {
    // A session is short; the device's key opens the next one without a word.
    let known = !again;
    if (known) try { await auth.renew(); } catch (err) { if (err.status !== 401) throw err; known = false; }
    if (known) return api(url, body, signal, true);
    dispatchEvent(new Event("signedout"));
  }
  if (!r.ok) throw Object.assign(new Error((await r.text()).trim() || "Something went wrong (" + r.status + ")."), { status: r.status, kind: r.headers.get("X-Naviclaude") });
  return r.status === 204 ? null : r.json();
}
export const query = (path, params) => path + "?" + new URLSearchParams(Object.entries(params).filter(([, v]) => v !== undefined && v !== ""));

// follow keeps asking the server, which holds each question until something changes.
// ask answers with how long to pause before the next one.
export function follow(ask) {
  let run = 0;
  let ctl = null;
  async function loop(mine) {
    // Hidden, it still asks once: a page opened in the background is not empty when you get to it.
    for (let first = true; mine === run && (first || !document.hidden) && !$("app").hidden; first = false) {
      ctl = new AbortController();
      const { signal } = ctl;
      const cut = setTimeout(() => ctl.abort(), 40000); // a phone that slept leaves dead connections behind
      let pause = 2000;
      try { pause = await ask(signal) ?? 0; } catch { if (signal.aborted) pause = 0; }
      clearTimeout(cut);
      await new Promise((r) => setTimeout(r, Math.max(120, pause)));
    }
  }
  return { kick() { run++; ctl?.abort(); loop(run); }, stop() { run++; ctl?.abort(); } };
}

// block shows text as it is; a diff gets its lines coloured.
export function block(text, diff, cls = "") {
  const p = el("pre" + cls, { tabIndex: 0 });
  if (!diff) p.textContent = text;
  else p.append(...text.split("\n").map((l) => el("span" + (/^(@@|diff |index |[-+]{3} )/.test(l) ? ".dim" : l[0] === "+" ? ".add" : l[0] === "-" ? ".del" : ""), null, l + "\n")));
  return p;
}
// copyButton copies what text() gives and says so.
export function copyButton(text) {
  const b = el("button.copy", { type: "button", "aria-label": "Copy", onclick: async () => {
    try { await navigator.clipboard.writeText(text()); b.replaceChildren(icon("check")); } catch { b.replaceChildren(icon("x")); }
    setTimeout(() => b.replaceChildren(icon("copy")), 1500);
  } }, icon("copy"));
  return b;
}

// Bottom sheet, one at a time.
const sheet = $("sheet");
let sheetClosed = null;
export function openSheet(title, body, onclose) {
  sheetClosed?.();
  sheetClosed = onclose ?? null;
  $("sheet-title").textContent = title;
  $("sheet-body").replaceChildren(...[body].flat());
  if (!sheet.open) sheet.showModal();
  $("sheet-title").focus(); // read first; no ring on the close button before a key is used
  $("sheet-body").scrollTop = 0;
}
export const closeSheet = () => sheet.open && sheet.close();
sheet.addEventListener("close", () => { sheetClosed?.(); sheetClosed = null; });
sheet.addEventListener("click", (e) => { if (e.target === sheet) sheet.close(); });
$("sheet-close").addEventListener("click", closeSheet);

// act runs a button's request: disabled meanwhile, its error shown beside it.
export async function act(button, errorBox, fn) {
  button.disabled = true;
  if (errorBox) errorBox.textContent = "";
  try { return await fn(); } catch (err) { if (errorBox) errorBox.textContent = err.message; return undefined; } finally { button.disabled = false; }
}
