# Usage analytics

**Status:** approved 2026-12-31

**Why:** nothing shows who uses naviClaude, which parts they use or what breaks, so it is hard to
decide what to work on next.

**Goal:** a small daily report from each install, with no ID, that answers:

- How many people use it each day, week and month, and do they come back?
- Which features are used, and which are never touched?
- Which agents, systems, tmux versions and naviClaude versions matter?
- Which errors do people hit?

**Not goals:** following one install over time, crash reports, live data, tracking on the website,
analytics on the phone page beyond "the phone was used".

**It fails if:** a user is surprised by it, it slows a launch, or it ever sends session content.

## Decided

- No ID of any kind. On by default, and easy to turn off.

## Behaviour

- **Notice:** the first launch with this version shows a small box once. It says what is sent and
  what is not, and names the page with the full list. `Enter` keeps it on, `x` turns it off. `Esc` leaves it unanswered, and it is back at
  the next launch. Keys and clicks do nothing for its first second, so that one meant for the list
  does not answer it. When an alert opened the dashboard on a session, it waits for the next launch.
  Nothing is counted before the box is answered, and nothing is sent until the next UTC day.
- **Report:** one per UTC day of use, sent in the background on the first key, click or scroll of the
  day, or at startup when earlier use has not been reported yet: a popup is often closed before it could
  send. It carries the counts since the last report. A dashboard left open but unused sends nothing.
- **Failure:** silent, 3 second limit. The counts stay and go with a later report, tried again after
  an hour at the earliest. The day is marked as reported before sending, and unmarked if that fails.
  A dashboard killed mid-send loses that day's report, and its counts go with a later one.
  If only the relay's answer is lost, the report is sent again.
- **Off:** `analytics: false`, `naviclaude analytics off` or `DO_NOT_TRACK=1`. Turning it off
  deletes the counts kept so far. `off` works even when the config file cannot be saved: the refusal
  is then kept in `analytics.json`. When the config holds the no, the stored answer is cleared, also for
  a no written by hand once a dashboard has seen it: a config that is later deleted, replaced or edited
  back brings the box back, and nothing is counted or sent until it is answered. A config file that
  cannot be read counts as off. `DO_NOT_TRACK` works only for a naviClaude started after it was set.
- **Look:** `naviclaude analytics show` prints the next report as it stands now, without what an
  open dashboard has not saved yet. Before the box is answered it names the page with the full list.
  `naviclaude analytics` says whether it is on, and if not, why.
- Development builds and CI never send.

## The report

| Field | Example |
|---|---|
| `version`, `os`, `arch`, `tmux` | `0.12.0`, `darwin`, `arm64`, `3.8` |
| `agents` in use | `claude`, `codex` |
| `sessions`, the most open at once | `6-10` |
| `first_month`: the month the box was first answered in | `2027-01` |
| `new_week`, `new_month`: first report of this week / month | `true`, `false` |
| `features`: action and count | `remote: 1`, `search: 2-5` |
| `settings` that differ from the default, names only | `theme`, `line_numbers` |
| `errors`: kind and count | `session_scan: 1` |

- Counts are sent as `1`, `2-5` or `6+`. Errors are counted by kind, never by their text. Feature,
  setting and error names come from fixed lists in the code, so free text cannot get in.
- Never sent: prompts, transcripts, session, project or host names, paths, commands, setting
  values, error text.
- A feature counts however it was reached: key, mouse or menu. `list`, `wait` and `send` count too,
  and the phone page once a day, when a signed-in device uses it. They never send: their counts go
  with the dashboard's next report. Hooks do not count.

**How this counts people without an ID:** reports per day are the daily users. Those with
`new_week` or `new_month` are the weekly and monthly users. `first_month` against the current month
shows how many come back.

**Limits:** with few users, an unusual mix of version, system and settings could still stand out.
Ranges, and a month rather than a date, reduce that but do not remove it. Anyone can send fake
reports, so the numbers are estimates.

## Approaches

1. **PostHog through a small relay** (proposed): ready-made charts, free to 1M events a month.
   One report is about 15 events, so that covers about 2,000 daily users. A third party holds the
   data, for 1 year on the free plan.
2. Cloudflare Worker and D1: we hold the data for as long as we like, but build the charts.
3. A server at home: loses data while it is off, and needs upkeep and a public address.

## Parts

- **`internal/analytics`**: the counts, the report and sending it. State lives in
  `~/.config/naviclaude/analytics.json`, behind a file lock because several naviClaudes can run at
  once. A second lock is held while sending, so two dashboards do not report the same day. The file
  holds no ID and can be deleted: the box then appears again.
- **App**: the notice box, and one counting call where each action runs.
- **`naviclaude analytics [show|on|off]`**, and `analytics` (default `true`) in the config.
- **`relay/`**: a Cloudflare Worker at `stats.nullflix.uk`. It rejects anything over 4 KB, drops
  unknown fields and values, and passes the rest to PostHog EU as several events, which are easier to
  chart than nested values: one for the report, and one per agent, feature, setting and error. It
  never reads or logs the IP address, and keeps the PostHog token out of the app. PostHog requires an
  ID per event, so the relay makes up a new one for every report. Released versions know only this
  address, so the service behind it can change.
- **Docs**: a new `docs/analytics.md` listing every field, plus a line in the README and the option
  in `docs/configuration.md`.

## PostHog dashboard

Daily, weekly and monthly users; users by first month; versions; systems and tmux versions; agents;
features, most and least used; changed settings; errors by version.

## Tests

- Nothing is counted or sent before the notice is answered, when off, with `DO_NOT_TRACK`, in CI or
  in a development build.
- A no that the config held and lost brings the box back, and nothing is counted or sent before it is
  answered.
- Two dashboards at once send one report. A failed send keeps its counts, and one cut off by a kill is
  not repeated that day.
- The report holds only the listed fields and names, and `show` prints what is sent. A
  first month that is not a month is replaced.
- A redirect is not followed, and only a loopback address can replace the relay's.
- The relay drops unknown fields and passes on no IP address, and answers before the app gives up.
- `docs/analytics.md` names every field, feature, setting and error.

## Order

The PostHog project and the relay go live first, checked with a test report. Then the app release,
with the change at the top of its release notes.

**Needs the maintainer:** a PostHog account (EU), and access to the Cloudflare account that holds
`nullflix.uk`.
