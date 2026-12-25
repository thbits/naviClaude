// Drives the rendered extension with a fake Pi API and prints the live file after each step.
import { existsSync, readFileSync } from "node:fs";
import { pathToFileURL } from "node:url";

const [, , extPath, liveDir, mode, hostileToo] = process.argv;
const liveFile = liveDir + "/" + process.pid + ".json";
const handlers = {};
const mod = await import(pathToFileURL(extPath).href);
mod.default({ on(name, fn) { handlers[name] = fn; } });
// A Pi API that throws, or none at all, must not escape the factory.
mod.default({ on() { throw new Error("boom"); } });
mod.default(undefined);

const steps = [];
const live = () => (existsSync(liveFile) ? JSON.parse(readFileSync(liveFile, "utf8")) : null);
const fire = async (name, e, ctx, label) => {
  const result = handlers[name] ? await handlers[name](e, ctx) : "no handler";
  steps.push({ step: label || name + (e && e.reason ? ":" + e.reason : ""), result: result === undefined ? null : result, live: live() });
};

let idle = true;
const branch = [];
const ctx = {
  mode, cwd: "/Users/me/work", hasUI: mode === "tui", isIdle: () => idle, model: { provider: "litellm", id: "gpt-6.2-astra" },
  getContextUsage: () => ({ tokens: 1500, contextWindow: 1000000, percent: 0.15 }),
  sessionManager: { getSessionId: () => "sid-1", getSessionFile: () => "/Users/me/.pi/agent/sessions/s.jsonl", getSessionName: () => "alpha run", getBranch: () => branch },
};
const hostile = new Proxy({}, { get() { throw new Error("stale ctx"); } });

await fire("project_trust", { cwd: "/Users/me/work" }, { cwd: "/Users/me/work", mode, hasUI: mode === "tui" });
await fire("session_start", { reason: "startup" }, ctx);
idle = false;
await fire("before_agent_start", { prompt: "go" }, ctx);
await fire("agent_start", {}, ctx);
await fire("tool_execution_start", { toolCallId: "c1", toolName: "subagent", args: { agent: "", task: "", agentScope: "user", confirmProjectAgents: true,
  tasks: [{ agent: "scout", task: "T".repeat(1000) }, { agent: "worker", task: "short" }] } }, ctx);
await fire("tool_execution_update", { toolCallId: "c1", toolName: "subagent", partialResult: { details: { mode: "parallel", results: [
  { agent: "scout", task: "long", status: "running", exitCode: null }, { agent: "worker", task: "short", status: "completed", exitCode: 0 }] } } }, ctx);
// A bash output chunk: not a subagent update, so nothing is rewritten.
await fire("tool_execution_update", { toolCallId: "c2", toolName: "bash", partialResult: { content: [{ type: "text", text: "out" }] } }, ctx);
await fire("ui_prompt_start", { kind: "select", title: "Dangerous command:\n\n  rm -rf x\n\nAllow?" }, ctx);
await fire("ui_prompt_end", { kind: "select" }, ctx);
await fire("tool_execution_end", { toolCallId: "c1", toolName: "subagent" }, ctx);
await fire("message_end", { message: { role: "assistant", stopReason: "stop", content: [{ type: "text", text: "all done" }] } }, ctx);
await fire("agent_end", {}, ctx);
idle = true;
await fire("agent_settled", { aborted: false }, ctx);

// A turn that fails, then one the user escapes while Pi waits to retry the same error.
for (const [label, wait] of [["failed turn", 0], ["escaped retry", 600]]) {
  await fire("before_agent_start", { prompt: "go" }, ctx, label + " starts");
  await fire("message_end", { message: { role: "assistant", stopReason: "error", errorMessage: "bad port", content: [] } }, ctx, label + " errors");
  await fire("agent_end", {}, ctx, label + " ends");
  // Pi omits a failed reply from its context when it is going to retry.
  branch.push({ type: "message", id: label, message: { role: "assistant" } });
  if (wait) branch.push({ type: "context_edit", targetId: label, replacement: null, timestamp: new Date().toISOString() });
  await new Promise((r) => setTimeout(r, wait));
  await fire("agent_settled", { aborted: false }, ctx, label);
}

// Garbage events and a ctx whose every property throws: handlers swallow all of it.
let threw = "";
for (const name of hostileToo ? Object.keys(handlers) : []) {
  if (name === "session_shutdown") continue;
  for (const args of [[undefined, undefined], [null, hostile], [{ message: 7, args: "x", partialResult: { details: { results: [null] } } }, hostile]]) {
    try {
      const out = await handlers[name](...args);
      if (name === "project_trust" && (!out || out.trusted !== "undecided")) threw += name + " gave no trust answer; ";
    } catch (err) {
      threw += name + ": " + err.message + "; ";
    }
  }
}
steps.push({ step: "hostile", result: threw, live: live() });

await fire("session_shutdown", { reason: "quit" }, ctx);
// Leave time for detached hook processes to start, or fail to.
await new Promise((r) => setTimeout(r, 400));
console.log(JSON.stringify(steps));
