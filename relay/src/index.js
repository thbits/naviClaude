import names from "../names.json" with { type: "json" };

const POSTHOG_URL = "https://eu.i.posthog.com/batch/";
const MAX_BYTES = 4096;
// Below the client's 3 seconds, so that it hears of a failure instead of giving up.
const POSTHOG_TIMEOUT_MS = 2000;

const COUNTS = ["1", "2-5", "6+"];
const SESSIONS = ["0", "1", "2-5", "6-10", "11-20", "21+"];
const VERSION = /^\d{1,4}\.\d{1,4}\.\d{1,4}(-[0-9A-Za-z.]{1,20})?$/;
const TMUX = /^(next-)?\d{1,4}\.\d{1,4}[a-z]?$/;
const MONTH = /^20\d\d-(0[1-9]|1[0-2])$/;

// RegExp.test turns a list into text, so the type is checked first.
const matches = (pattern, value) => typeof value === "string" && pattern.test(value);

/** Returns the known names that are in the list. */
function knownNames(known, list) {
  return Array.isArray(list) ? known.filter((name) => list.includes(name)) : [];
}

/** Returns the counts that have a known name and a known range. */
function knownCounts(known, counts) {
  return Object.fromEntries(
    known.filter((name) => COUNTS.includes(counts?.[name])).map((name) => [name, counts[name]]),
  );
}

/** Returns the report with only known fields and values, or null if it is not a report. */
export function clean(body, names) {
  const valid =
    matches(VERSION, body?.version) &&
    ["darwin", "linux"].includes(body.os) &&
    ["amd64", "arm64"].includes(body.arch) &&
    SESSIONS.includes(body.sessions) &&
    matches(MONTH, body.first_month) &&
    typeof body.new_week === "boolean" &&
    typeof body.new_month === "boolean";
  if (!valid) return null;

  return {
    version: body.version,
    os: body.os,
    arch: body.arch,
    tmux: matches(TMUX, body.tmux) ? body.tmux : "other",
    agents: knownNames(names.agents, body.agents),
    sessions: body.sessions,
    first_month: body.first_month,
    new_week: body.new_week,
    new_month: body.new_month,
    features: knownCounts(names.features, body.features),
    settings: knownNames(names.settings, body.settings),
    errors: knownCounts(names.errors, body.errors),
  };
}

/** Turns a cleaned report into PostHog events that share the given id. */
export function events(report, id) {
  const { version, os, agents, features, settings, errors, ...daily } = report;
  const event = (name, properties) => ({
    event: name,
    distinct_id: id,
    properties: {
      ...properties,
      version,
      os,
      $process_person_profile: false,
      $geoip_disable: true,
    },
  });
  const counted = (name, counts) =>
    Object.entries(counts).map(([key, count]) => event(name, { name: key, count }));

  return [
    event("daily_report", daily),
    ...agents.map((name) => event("agent_used", { name })),
    ...counted("feature_used", features),
    ...settings.map((name) => event("setting_changed", { name })),
    ...counted("error_seen", errors),
  ];
}

/** Sends the events to PostHog and reports whether it took them. */
async function store(batch, token) {
  try {
    // Only this header: the incoming ones carry the sender's address.
    const res = await fetch(POSTHOG_URL, {
      method: "POST",
      headers: { "content-type": "application/json" },
      body: JSON.stringify({ api_key: token, batch }),
      signal: AbortSignal.timeout(POSTHOG_TIMEOUT_MS),
    });
    return res.ok;
  } catch {
    return false;
  }
}

function parse(bytes) {
  try {
    return JSON.parse(new TextDecoder().decode(bytes));
  } catch {
    return null;
  }
}

const answer = (status) => new Response(null, { status });

export default {
  async fetch(request, env) {
    if (request.method !== "POST" || new URL(request.url).pathname !== "/v1/report") {
      return answer(404);
    }
    if (Number(request.headers.get("content-length")) > MAX_BYTES) return answer(413);
    const bytes = await request.arrayBuffer();
    if (bytes.byteLength > MAX_BYTES) return answer(413);

    const report = clean(parse(bytes), names);
    if (!report) return answer(400);

    // PostHog needs an id per event; a new one each time, so no id links two reports.
    const stored = await store(events(report, crypto.randomUUID()), env.POSTHOG_TOKEN);
    return answer(stored ? 204 : 502);
  },
};
