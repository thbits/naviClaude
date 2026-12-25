// naviclaude-pi-extension v1 (managed by "naviclaude hooks install"; do not edit)
// Reports this Pi process to naviClaude: a live status file per process, plus
// "naviclaude hook pi" events from the interactive TUI. Nothing here may stop Pi.
import { spawn } from "node:child_process";
import { mkdirSync, readFileSync, renameSync, unlinkSync, writeFileSync } from "node:fs";

const BIN = "@@NAVICLAUDE_BIN@@";
const DIR = "@@NAVICLAUDE_LIVE_DIR@@";
const FILE = DIR + "/" + process.pid + ".json";
const MAX = 300;

// Field 22 of /proc/self/stat: unlike the wall-clock start time it survives a clock change.
const startTicks = () => {
  try {
    if (process.platform !== "linux") return undefined;
    const s = readFileSync("/proc/self/stat", "utf8");
    return Number(s.slice(s.lastIndexOf(")") + 2).split(" ")[19]) || undefined;
  } catch { return undefined; }
};

// Kept on globalThis: /reload re-runs this module in the same process mid-turn.
const G: any = globalThis as any;
const st: any = (G.__naviclaudePi = G.__naviclaudePi || {
  startedAt: Date.now() - Math.round(process.uptime() * 1000), startTicks: startTicks(),
  mode: "", trust: false, running: false, started: false, compacting: false, dialog: null,
  turnStartedAt: 0, lastError: "", lastText: "", overflow: "", compactSignal: null, status: "", statusUpdatedAt: 0,
  info: {}, tools: {}, subagents: {}, gen: 0,
});

const cut = (v: any) => { const s = String(v); return s.length > MAX ? s.slice(0, MAX) : s; };

// Top-level scalars only, each cut short: the file stays small and always valid JSON.
const flat = (args: any) => {
  const out: any = {};
  if (!args || typeof args !== "object") return out;
  for (const k of Object.keys(args).slice(0, 24)) {
    const v = args[k];
    if (typeof v === "string" || typeof v === "number" || typeof v === "boolean") out[k] = cut(v);
  }
  return out;
};

const isTask = (t: any) => !!t && typeof t === "object" && typeof t.agent === "string" && t.agent !== "" && typeof t.task === "string";

// Tools shaped like Pi's "subagent" example: one agent+task, or tasks[] / chain[] of them.
const subagentsOf = (name: any, args: any) => {
  if (!/agent/i.test(String(name)) || !args || typeof args !== "object") return null;
  let list: any[] = [];
  if (Array.isArray(args.tasks) && args.tasks.length) list = args.tasks;
  else if (Array.isArray(args.chain) && args.chain.length) list = args.chain;
  else if (isTask(args)) list = [args];
  list = list.filter(isTask).slice(0, 16);
  if (!list.length) return null;
  const chain = list === args.chain;
  return list.map((t, i) => ({ agent: cut(t.agent), task: cut(t.task), status: chain && i > 0 ? "pending" : "running" }));
};

const STATUSES = ["pending", "running", "completed", "failed", "aborted"];

// Progress of those tools arrives as details.results[] {agent, task, status}.
const subagentsFrom = (partial: any) => {
  const rs = partial && partial.details && partial.details.results;
  if (!Array.isArray(rs) || !rs.length) return null;
  const out: any[] = [];
  for (const r of rs.slice(0, 16)) {
    if (!r || typeof r.agent !== "string" || STATUSES.indexOf(r.status) < 0) return null;
    out.push({ agent: cut(r.agent), task: cut(typeof r.task === "string" ? r.task : ""), status: r.status });
  }
  return out;
};

const write = () => {
  try {
    const next = st.dialog ? "waiting" : st.running || st.compacting ? "busy" : "idle";
    if (next !== st.status) { st.status = next; st.statusUpdatedAt = Date.now(); }
    const subagents: any[] = [];
    for (const id of Object.keys(st.subagents)) for (const s of st.subagents[id]) subagents.push({ toolCallId: id, ...s });
    const body = {
      version: 1, pid: process.pid, startedAt: st.startedAt, startTicks: st.startTicks, mode: st.mode, tmuxPane: process.env.TMUX_PANE,
      ...st.info, trust: st.trust || undefined, status: st.status, statusUpdatedAt: st.statusUpdatedAt,
      waitingFor: st.dialog ? st.dialog.title : undefined, dialogKind: st.dialog ? st.dialog.kind : undefined,
      compacting: st.compacting || undefined, turnStartedAt: st.running ? st.turnStartedAt : undefined,
      tools: Object.keys(st.tools).map((id) => st.tools[id]), subagents,
      lastError: st.lastError || undefined, updatedAt: Date.now(),
    };
    mkdirSync(DIR, { recursive: true, mode: 0o700 });
    writeFileSync(FILE + ".tmp", JSON.stringify(body), { mode: 0o600 });
    renameSync(FILE + ".tmp", FILE);
  } catch {}
};

const refresh = (ctx: any) => {
  if (!ctx) return;
  try { if (typeof ctx.cwd === "string") st.info.cwd = ctx.cwd; } catch {}
  try {
    const sm = ctx.sessionManager;
    if (sm) {
      st.info.sessionId = sm.getSessionId();
      st.info.sessionFile = sm.getSessionFile();
      st.info.sessionName = sm.getSessionName();
    }
  } catch {}
  try { if (ctx.model) st.info.model = ctx.model.provider + "/" + ctx.model.id; } catch {}
  try {
    const u = ctx.getContextUsage && ctx.getContextUsage();
    if (u) st.info.context = { tokens: typeof u.tokens === "number" ? u.tokens : null, window: u.contextWindow };
  } catch {}
};

// Only the interactive TUI in a tmux pane raises events; a missing binary stays silent.
const hook = (event: string, extra: any = {}) => {
  try {
    if (st.mode !== "tui" || !process.env.TMUX_PANE) return;
    const c = spawn(BIN, ["hook", "pi"], { detached: true, stdio: ["pipe", "ignore", "ignore"] });
    c.on("error", () => {});
    if (c.stdin) {
      c.stdin.on("error", () => {});
      c.stdin.end(JSON.stringify({ event, pid: process.pid, mode: st.mode, session_id: st.info.sessionId,
        session_file: st.info.sessionFile, session_name: st.info.sessionName, cwd: st.info.cwd, ...extra }));
    }
    c.unref();
  } catch {}
};

const reset = () => {
  st.running = st.started = st.compacting = false;
  st.dialog = null; st.tools = {}; st.subagents = {};
  st.lastError = st.lastText = ""; st.gen++;
};

const begin = () => {
  if (st.running) return write();
  st.running = true; st.started = false; st.turnStartedAt = Date.now(); st.lastError = st.lastText = "";
  write(); hook("busy");
};

// Pi omits a failed reply from its context before it waits to retry it, so settling well
// after that without a newer reply is an Escape. An overflow it cannot compact settles at once.
const retryEscaped = (ctx: any) => {
  try {
    const branch = ctx.sessionManager.getBranch();
    const omitted: any = {};
    for (let i = branch.length - 1; i >= 0; i--) {
      const e = branch[i];
      if (e.type === "context_edit" && e.replacement === null) omitted[e.targetId] = Date.parse(e.timestamp);
      if (e.type === "message" && e.message.role === "assistant") return Date.now() - omitted[e.id] > 500;
    }
  } catch {}
  return false;
};

function setup(pi: any) {
  // Pi runs this once per session it creates, and an extension can run subagents as further
  // sessions of this process. The pane shows the one that started first, until it shuts down.
  const me = {};
  const nested = (name: string) => {
    if (st.owner === undefined || st.owner === me || name === "project_trust") return false;
    if (name !== "session_start") return true;
    // Pi makes every read from a replaced session's context throw.
    try { return !!st.ownerCtx.mode; } catch { return false; }
  };
  const on = (name: string, fn: (e: any, ctx: any) => void) => {
    try {
      pi.on(name, (e: any, ctx: any) => {
        try {
          const mode = ctx && typeof ctx.mode === "string" ? ctx.mode : st.mode;
          // Another mode inside the TUI's process is such a subagent too.
          if (!nested(name) && (st.mode !== "tui" || mode === "tui")) {
            st.mode = mode;
            // Headless runs and subagent children only announce themselves, so they are never listed.
            if (mode === "tui" || name === "session_start" || name === "session_shutdown") {
              refresh(ctx);
              fn(e || {}, ctx || {});
            }
          }
        } catch {}
        // project_trust must answer; "undecided" leaves the decision to Pi.
        return name === "project_trust" ? { trusted: "undecided" } : undefined;
      });
    } catch {}
  };

  // The built-in trust prompt has no dialog event; naviClaude reads it off the screen meanwhile.
  on("project_trust", (e) => { st.trust = true; if (typeof e.cwd === "string") st.info = { cwd: e.cwd }; write(); });
  on("session_start", (e, ctx) => {
    st.owner = me; st.ownerCtx = ctx;
    clearTimeout(st.unload);
    st.trust = false;
    st.dialog = null; // one that reloaded Pi closes unseen: its session is gone by then
    if (e.reason !== "reload") reset();
    else if (typeof ctx.isIdle === "function" && ctx.isIdle()) { st.running = false; st.tools = {}; st.subagents = {}; }
    write();
  });
  on("session_info_changed", write);
  on("model_select", write);
  on("turn_end", write);
  on("before_agent_start", (_e, ctx) => {
    begin();
    // A prompt that never starts a run (no API key, say) must not leave the pane busy.
    const gen = st.gen;
    const t = setTimeout(() => {
      try {
        if (gen !== st.gen || !st.running || st.started || st.dialog || !ctx.isIdle()) return;
        st.running = false; write(); hook("clear");
      } catch {}
    }, 8000);
    if (t && typeof t.unref === "function") t.unref();
  });
  on("agent_start", () => { begin(); st.started = true; });
  on("message_end", (e) => {
    const m = e.message;
    if (!m || m.role !== "assistant") return;
    st.lastError = m.stopReason === "error" ? cut(m.errorMessage || "error") : "";
    st.overflow = "";
    const text = (Array.isArray(m.content) ? m.content : []).filter((c: any) => c && c.type === "text").map((c: any) => c.text).join(" ");
    if (text) st.lastText = cut(text);
  });
  on("tool_execution_start", (e) => {
    const id = String(e.toolCallId);
    st.tools[id] = { id, name: cut(e.toolName), args: flat(e.args), parent: e.parentToolCallId ? String(e.parentToolCallId) : undefined, startedAt: Date.now() };
    const subs = subagentsOf(e.toolName, e.args);
    if (subs) st.subagents[id] = subs;
    write();
  });
  // Fires for every output chunk of any tool, so only a changed subagent list is written.
  on("tool_execution_update", (e) => {
    const subs = subagentsFrom(e.partialResult);
    if (!subs) return;
    const id = String(e.toolCallId);
    if (JSON.stringify(subs) === JSON.stringify(st.subagents[id])) return;
    st.subagents[id] = subs;
    write();
  });
  on("tool_execution_end", (e) => { const id = String(e.toolCallId); delete st.tools[id]; delete st.subagents[id]; write(); });
  on("session_before_compact", (e) => { st.compacting = true; st.compactSignal = e.signal; write(); });
  on("session_compact", () => { st.compacting = false; st.compactSignal = null; write(); });
  on("session_compact_failed", (e) => {
    st.compacting = false;
    // The event's own "aborted" is also true when an extension refused; only Escape trips the signal.
    if (e.reason === "overflow") st.overflow = st.compactSignal && st.compactSignal.aborted ? "escaped" : "failed";
    st.compactSignal = null; // an extension that refuses before this one runs shows no new signal
    write();
  });
  on("ui_prompt_start", (e) => {
    const kind = cut(e.kind || "dialog");
    const title = String(e.title || "").replace(/\x1b\[[0-9;]*m/g, "").replace(/\s+/g, " ").trim();
    st.dialog = { kind, title: cut(title || (kind === "custom" ? "dialog" : kind)) };
    write();
    // Outside a run it is a menu the user just opened, such as /mcp, not a request.
    if (!st.running) return;
    const ids = Object.keys(st.tools);
    hook("waiting", { detail: st.dialog.title, tool: ids.length ? st.tools[ids[ids.length - 1]].name : undefined });
  });
  on("ui_prompt_end", () => { st.dialog = null; write(); });
  on("agent_settled", (e, ctx) => {
    const was = st.running;
    st.running = false; st.tools = {}; st.subagents = {}; st.gen++;
    // Escape during a retry wait or an overflow compaction settles as an error, not as aborted.
    const interrupted = e.aborted || (st.lastError && (st.overflow ? st.overflow === "escaped" : retryEscaped(ctx)));
    if (interrupted) st.lastError = "";
    write();
    if (!was) return;
    if (interrupted) hook("clear");
    else if (st.lastError) hook("failed", { detail: st.lastError });
    else hook("done", { detail: st.lastText });
  });
  on("session_shutdown", (e) => {
    st.owner = st.ownerCtx = null;
    if (e.reason === "reload") {
      // The next session_start cancels this, unless the extension is gone by then. Removing the
      // file at once would leave the pane without a session while Pi loads its extensions.
      st.unload = setTimeout(() => { try { unlinkSync(FILE); } catch {} }, 5000);
      if (typeof st.unload.unref === "function") st.unload.unref();
      return;
    }
    const active = st.running || !!st.dialog;
    reset();
    if (e.reason === "quit") {
      try { unlinkSync(FILE); } catch {}
      hook("clear");
    } else if (active) hook("clear");
  });
}

export default function (pi: any) {
  try { setup(pi); } catch {}
}
