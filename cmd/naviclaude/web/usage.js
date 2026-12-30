import { $, act, ago, api, el, follow, openSheet } from "./ui.js";

// The account's plan usage: a ring in the list's header, and every limit in its sheet.

const names = { "5h": "5 hours", week: "Week" };
const nameOf = (w) => (names[w.label] ?? w.label) + (w.model ? ", " + w.model : "");
const percent = (n) => Math.round(n) + "%";
const oldAfter = 20 * 60 * 1000; // from this age numbers are no longer shown as current
const isOld = (a) => Date.now() - Date.parse(a.read_at) > oldAfter;
let agents = [];
let body = null; // the open sheet's content

export const usage = follow(async (signal) => {
  try { agents = (await api("/api/usage", null, signal)).agents; } catch (err) {
    if (signal.aborted) throw err;
    return 10000;
  }
  draw();
  return agents.some((a) => a.refreshing) ? 2000 : 60000;
});

function draw() {
  const a = agents.find((x) => x.windows.some((w) => !w.expired)) ?? agents.find((x) => x.read_at);
  $("usage").hidden = !a;
  if (a) {
    const live = a.windows.filter((w) => !w.expired);
    const w = live[0]; // the 5 hours come first
    $("usage").className = !w || isOld(a) ? "old" : w.level;
    $("usage-ring").setAttribute("stroke-dasharray", Math.min(100, w?.percent ?? 0) + " 100");
    $("usage").setAttribute("aria-label", ["Usage", ...live.map((x) => nameOf(x) + " " + percent(x.percent))].join(", "));
  }
  if (body) body.replaceChildren(...content());
}

function when(iso) {
  const at = new Date(iso);
  const left = at - Date.now();
  const time = at.toLocaleTimeString([], { timeStyle: "short" });
  if (left < 864e5) return time;
  return at.toLocaleDateString([], left < 7 * 864e5 ? { weekday: "short" } : { month: "short", day: "numeric" }) + " " + time;
}
const amount = (n, unit) => { const s = Number.isInteger(n) ? String(n) : n.toFixed(2); return unit === "USD" ? "$" + s : s + " " + unit; };

function limit(name, level, part, pace, ...notes) {
  const bar = part !== null && el("span.gauge", null, Object.assign(el("i"), { style: "width:" + Math.min(100, part) + "%" }),
    pace !== undefined && Object.assign(el("b"), { style: "left:" + Math.min(99, pace) + "%" }));
  return el("div.limit." + level, null, el("p", null, el("span", null, name), part !== null && el("strong", null, percent(part))), bar,
    el("small", null, notes.filter(Boolean).join(" · ")));
}

function content() {
  const shown = agents.filter((a) => a.read_at || a.note);
  return [...shown.flatMap((a) => [
    el("p.usagehead", null, el("b", null, a.label), a.plan && " " + a.plan,
      el("span", null, a.refreshing ? "updating…" : a.read_at ? "read " + (ago(a.read_at) === "now" ? "just now" : ago(a.read_at) + " ago") : "")),
    a.note && el("p.dim", null, a.note),
    ...a.windows.map((w) => w.expired ? limit(nameOf(w), "calm", null, undefined, "Has reset since")
      : limit(nameOf(w), isOld(a) ? "calm" : w.level, w.percent, w.pace, w.resets_at && "Resets " + when(w.resets_at), w.level === "over" && w.pace !== undefined && "ahead of pace")),
    a.extra && limit("Extra usage", isOld(a) ? "calm" : a.extra.level, a.extra.limit ? a.extra.percent : null, undefined,
      amount(a.extra.used, a.extra.unit) + (a.extra.limit ? " of " + amount(a.extra.limit, a.extra.unit) : "")),
  ]), shown.some((a) => a.windows.some((w) => !w.expired && w.pace !== undefined)) && el("p.dim.legend", null, "The line on a bar is how much of the time has passed.")].filter(Boolean);
}

$("usage").addEventListener("click", () => {
  const error = el("p.error", { role: "alert" });
  const again = el("button.wide", { type: "button", onclick: async () => {
    if (await act(again, error, async () => { agents = (await api("/api/usage", {})).agents; return true; })) { draw(); usage.kick(); }
  } }, "Update now");
  const box = el("div.limits", null, content());
  openSheet("Usage", [box, error, again], () => { if (body === box) body = null; });
  body = box;
  usage.kick();
});
