// Plays one case (argv[4]) against the rendered extension with a fake Pi API, and prints the live file after each step.
import { existsSync, readFileSync } from "node:fs";
import { pathToFileURL } from "node:url";

const [, , extPath, liveDir, name] = process.argv;
const liveFile = liveDir + "/" + process.pid + ".json";
const mod = await import(pathToFileURL(extPath).href);

// Each Pi session runs the extension's factory again in the same process.
const load = () => {
  const handlers = {};
  mod.default({ on(event, fn) { handlers[event] = fn; } });
  return handlers;
};
const steps = [];
const step = (label, result) =>
  steps.push({ step: label, result: result === undefined ? null : result, live: existsSync(liveFile) ? JSON.parse(readFileSync(liveFile, "utf8")) : null });
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

const branch = [];
const context = (mode, id) => ({
  mode, cwd: "/Users/me/work", hasUI: mode === "tui", isIdle: () => false,
  sessionManager: { getSessionId: () => id, getSessionFile: () => "/Users/me/" + id + ".jsonl", getSessionName: () => undefined, getBranch: () => branch },
});
const ctx = context(name === "headlessNested" ? "print" : "tui", "sid-1");
let pi = load();
const fire = (event, e = {}) => pi[event] && pi[event](e, ctx);

const failReply = () => {
  const message = { role: "assistant", stopReason: "error", errorMessage: "bad port", content: [] };
  branch.push({ type: "message", id: "a1", message });
  fire("message_end", { message });
  fire("agent_end");
};
// Pi does this to a failed reply before a retry wait or an overflow compaction.
const omit = () => branch.push({ type: "context_edit", id: "x1", targetId: "a1", replacement: null, timestamp: new Date().toISOString() });
const compactOverflow = async (escaped, aborted) => {
  const ctl = new AbortController();
  fire("session_before_compact", { reason: "overflow", willRetry: true, signal: ctl.signal });
  await sleep(600);
  if (escaped) ctl.abort();
  fire("session_compact_failed", { reason: "overflow", aborted, willRetry: false });
};
const settle = () => fire("agent_settled", { aborted: false });
// A subagent an extension runs as a second session of this process.
const child = (childMode) => {
  const c = load(), childCtx = context(childMode, "sid-child");
  step("trust", c.project_trust({ cwd: "/tmp" }, context("print", "sid-child")));
  c.session_start({ reason: "startup" }, childCtx);
  c.agent_start({}, childCtx);
  c.ui_prompt_start({ kind: "select", title: "child asks" }, childCtx);
  step("child runs");
  c.ui_prompt_end({}, childCtx);
  c.agent_settled({ aborted: false }, childCtx);
  c.session_shutdown({ reason: "quit" }, childCtx);
  step("child gone");
};
const nested = (childMode) => {
  fire("agent_start");
  fire("tool_execution_start", { toolCallId: "c1", toolName: "Agent", args: { prompt: "x" } });
  child(childMode);
  fire("message_end", { message: { role: "assistant", stopReason: "stop", content: [{ type: "text", text: "all done" }] } });
  settle();
};
// Pi makes every read from the context of a replaced session throw.
const stale = new Proxy({}, { get() { throw new Error("stale ctx"); } });

const cases = {
  async nested() { nested("print"); },
  // The extension lent the subagent the parent's dialogs, and with them its mode.
  async nestedTUI() { nested("tui"); },
  async headlessNested() { child("print"); },
  // The user starts a new session while a subagent of the old one still runs.
  async replaced() {
    const c = load(), childCtx = context("tui", "sid-child");
    c.session_start({ reason: "startup" }, childCtx);
    fire("session_shutdown", { reason: "new" });
    c.session_shutdown({ reason: "quit" }, childCtx);
    pi = load();
    fire("session_start", { reason: "new" });
    fire("agent_start");
  },
  // Another extension's agent_end handler holds the settle back.
  async slowHandler() { fire("agent_start"); failReply(); await sleep(600); settle(); },
  async escapedRetry() { fire("agent_start"); failReply(); omit(); await sleep(600); settle(); },
  async retriesUsedUp() {
    fire("agent_start"); failReply(); omit(); await sleep(600);
    const message = { role: "assistant", stopReason: "error", errorMessage: "bad port", content: [] };
    branch.push({ type: "message", id: "a2", message });
    fire("agent_start"); fire("message_end", { message }); fire("agent_end"); await sleep(600); settle();
  },
  async overflow() { fire("agent_start"); failReply(); omit(); await compactOverflow(false, false); settle(); },
  async overflowEscaped() { fire("agent_start"); failReply(); omit(); await compactOverflow(true, true); settle(); },
  // An extension refused the compaction: Pi says aborted, but nobody pressed Escape.
  async overflowRefused() { fire("agent_start"); failReply(); omit(); await compactOverflow(false, true); settle(); },
  // The same after an Escape, by an extension that loads first: Pi then skips our handler.
  async overflowRefusedUnseen() {
    fire("agent_start"); failReply(); omit(); await compactOverflow(true, true); settle();
    branch.length = 0;
    fire("agent_start"); failReply(); omit();
    fire("session_compact_failed", { reason: "overflow", aborted: true, willRetry: false }); settle();
  },
  // The user opens /mcp in an idle session, then an extension asks during a run.
  async dialogs() {
    fire("ui_prompt_start", { kind: "custom" });
    step("idle menu");
    fire("ui_prompt_end");
    fire("agent_start");
    fire("ui_prompt_start", { kind: "custom" });
    step("dialog in a run");
  },
  async reload() {
    // Stands in for the wait after which an extension that did not come back is gone.
    const real = globalThis.setTimeout, waits = new Map();
    globalThis.setTimeout = (fn) => { const id = waits.size + 1; waits.set(id, fn); return id; };
    const realClear = globalThis.clearTimeout;
    globalThis.clearTimeout = (id) => waits.delete(id);
    const wait = () => { for (const fn of waits.values()) fn(); waits.clear(); };
    fire("session_shutdown", { reason: "reload" });
    step("reloading");
    pi = load();
    fire("session_start", { reason: "reload" });
    wait();
    step("reloaded");
    fire("session_shutdown", { reason: "reload" });
    wait();
    step("unloaded");
    pi = load();
    fire("session_start", { reason: "reload" });
    globalThis.setTimeout = real; globalThis.clearTimeout = realClear;
  },
  // An extension's menu reloads Pi and closes only then.
  async dialogReload() {
    fire("ui_prompt_start", { kind: "custom" });
    fire("session_shutdown", { reason: "reload" });
    const old = pi;
    pi = load();
    fire("session_start", { reason: "reload" });
    old.ui_prompt_end({ kind: "custom" }, stale);
  },
};

fire("session_start", { reason: "startup" });
await cases[name]();
step("end");
// Leave time for detached hook processes to start.
await sleep(400);
console.log(JSON.stringify(steps));
