import assert from "node:assert/strict";
import { test } from "node:test";

import worker from "../src/index.js";

const env = { POSTHOG_TOKEN: "phc_test" };

const example = {
  version: "0.12.0",
  os: "darwin",
  arch: "arm64",
  tmux: "3.8",
  agents: ["claude"],
  sessions: "6-10",
  first_month: "2027-01",
  new_week: true,
  new_month: false,
  features: { remote: "1", search: "2-5" },
  settings: ["theme"],
  errors: { session_scan: "1" },
};

/** Replaces fetch for one test and returns the calls it records. */
function recordFetch(t, reply = () => new Response("{}")) {
  const calls = [];
  t.mock.method(globalThis, "fetch", async (url, init) => {
    calls.push({ url: String(url), init, body: JSON.parse(init.body) });
    return reply();
  });
  return calls;
}

/** Posts a report: a string goes as it is, anything else as JSON. */
function post(body, headers = {}) {
  const text = typeof body === "string" ? body : JSON.stringify(body);
  return worker.fetch(
    new Request("https://stats.example/v1/report", { method: "POST", body: text, headers }),
    env,
  );
}

test("valid report", async (t) => {
  const calls = recordFetch(t);
  assert.equal((await post(example)).status, 204);
  assert.equal(calls.length, 1);
  assert.equal(calls[0].url, "https://eu.i.posthog.com/batch/");
  assert.equal(calls[0].init.method, "POST");
  assert.equal(calls[0].body.api_key, env.POSTHOG_TOKEN);
});

test("events", async (t) => {
  const calls = recordFetch(t);
  await post(example);

  const common = {
    version: "0.12.0",
    os: "darwin",
    $process_person_profile: false,
    $geoip_disable: true,
  };
  const sent = calls[0].body.batch.map(({ event, properties }) => ({ event, properties }));
  assert.deepEqual(sent, [
    {
      event: "daily_report",
      properties: {
        ...common,
        arch: "arm64",
        tmux: "3.8",
        sessions: "6-10",
        first_month: "2027-01",
        new_week: true,
        new_month: false,
      },
    },
    { event: "agent_used", properties: { ...common, name: "claude" } },
    { event: "feature_used", properties: { ...common, name: "search", count: "2-5" } },
    { event: "feature_used", properties: { ...common, name: "remote", count: "1" } },
    { event: "setting_changed", properties: { ...common, name: "theme" } },
    { event: "error_seen", properties: { ...common, name: "session_scan", count: "1" } },
  ]);
});

test("no lasting id", async (t) => {
  const calls = recordFetch(t);
  await post(example);
  await post(example);

  const ids = calls.map((call) => new Set(call.body.batch.map((e) => e.distinct_id)));
  assert.equal(ids[0].size, 1);
  assert.equal(ids[1].size, 1);
  const [[first], [second]] = ids;
  assert.ok(first);
  assert.ok(second);
  assert.notEqual(first, second);
});

test("drops what it does not know", async (t) => {
  const calls = recordFetch(t);
  const res = await post({
    ...example,
    host: "x",
    agents: ["claude", "foo", "claude"],
    features: { remote: "1", "/Users/me": "1", search: "7" },
    settings: ["theme", "my_secret"],
    errors: { session_scan: "1", "open /etc/hosts": "1" },
  });
  assert.equal(res.status, 204);

  const { batch } = calls[0].body;
  assert.deepEqual(
    batch.map((e) => [e.event, e.properties.name, e.properties.count]),
    [
      ["daily_report", undefined, undefined],
      ["agent_used", "claude", undefined],
      ["feature_used", "remote", "1"],
      ["setting_changed", "theme", undefined],
      ["error_seen", "session_scan", "1"],
    ],
  );
  // The random id could hold a 7, so it is left out of the text search.
  const text = JSON.stringify(batch.map((e) => ({ ...e, distinct_id: "" })));
  for (const unknown of ['"host"', '"x"', "foo", "/Users/me", '"7"', "my_secret", "/etc/hosts"]) {
    assert.ok(!text.includes(unknown), `${unknown} was passed on`);
  }
});

test("empty lists still count as a report", async (t) => {
  const calls = recordFetch(t);
  const none = { agents: null, features: null, settings: null, errors: null };
  assert.equal((await post({ ...example, ...none })).status, 204);
  assert.deepEqual(calls[0].body.batch.map((e) => e.event), ["daily_report"]);
});

test("tmux versions", async (t) => {
  const calls = recordFetch(t);
  const sent = ["3.5a", "next-3.9", "my-tmux", ["3.8"], "12345.1", "3.12345"];
  for (const tmux of sent) await post({ ...example, tmux });
  assert.deepEqual(
    calls.map((call) => call.body.batch[0].properties.tmux),
    ["3.5a", "next-3.9", "other", "other", "other", "other"],
  );
});

test("rejects", async (t) => {
  const calls = recordFetch(t);
  const invalid = {
    "bad JSON": "{",
    "an array": [],
    null: "null",
    "version dev": { ...example, version: "dev" },
    "a version in a list": { ...example, version: ["0.12.0"] },
    "a version with a long number": { ...example, version: "0.12345.0" },
    "os /etc": { ...example, os: "/etc" },
    "unknown arch": { ...example, arch: "mips" },
    "first_month January": { ...example, first_month: "January" },
    "exact sessions": { ...example, sessions: "7" },
    "new_week as text": { ...example, new_week: "yes" },
  };
  for (const [name, body] of Object.entries(invalid)) {
    assert.equal((await post(body)).status, 400, name);
  }

  const json = JSON.stringify(example);
  assert.equal((await post(json.padEnd(4097))).status, 413);
  assert.equal(calls.length, 0);
  assert.equal((await post(json.padEnd(4096))).status, 204);
});

test("a body announced as too large is not read", async (t) => {
  const calls = recordFetch(t);
  const request = new Request("https://stats.example/v1/report", {
    method: "POST",
    body: JSON.stringify(example),
    headers: { "content-length": "4097" },
  });
  assert.equal((await worker.fetch(request, env)).status, 413);
  assert.equal(request.bodyUsed, false);
  assert.equal(calls.length, 0);
});

test("other paths and methods", async (t) => {
  const calls = recordFetch(t);
  const get = new Request("https://stats.example/v1/report");
  assert.equal((await worker.fetch(get, env)).status, 404);
  const root = new Request("https://stats.example/", {
    method: "POST",
    body: JSON.stringify(example),
  });
  assert.equal((await worker.fetch(root, env)).status, 404);
  assert.equal(calls.length, 0);
});

test("no address", async (t) => {
  const calls = recordFetch(t);
  const names = ["cf-connecting-ip", "x-forwarded-for", "x-real-ip"];
  await post(example, Object.fromEntries(names.map((name) => [name, "203.0.113.9"])));
  const { init } = calls[0];
  assert.ok(!JSON.stringify([...new Headers(init.headers)]).includes("203.0.113.9"));
  assert.ok(!init.body.includes("203.0.113.9"));
});

test("PostHog down", async (t) => {
  let reply = () => {
    throw new TypeError("network down");
  };
  recordFetch(t, () => reply());
  assert.equal((await post(example)).status, 502);
  reply = () => new Response("", { status: 500 });
  assert.equal((await post(example)).status, 502);
});

// The client gives up after 3 seconds and would send the report again.
test("PostHog too slow", async (t) => {
  let limit;
  t.mock.method(AbortSignal, "timeout", (ms) => {
    limit = ms;
    return AbortSignal.abort(new DOMException("too slow", "TimeoutError"));
  });
  t.mock.method(globalThis, "fetch", async (_url, init) => {
    init.signal?.throwIfAborted();
    return new Response("{}");
  });
  assert.equal((await post(example)).status, 502);
  assert.ok(limit > 0 && limit < 3000, `${limit} ms`);
});
