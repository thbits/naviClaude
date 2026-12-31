# Usage Analytics Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Each install sends at most one small report a day, with no ID, that shows how many people use naviClaude and which parts they use.

**Architecture:** `internal/analytics` keeps counts in a locked JSON file and sends one report a day in the background. A one-time box asks before anything is counted. A Cloudflare Worker in `relay/` checks each report against fixed lists and passes it to PostHog EU as events.

**Tech Stack:** Go 1.27, Bubble Tea, standard library only. Cloudflare Workers in plain JavaScript with no dependencies, tested with `node --test`, deployed with wrangler 4.177.0.

**Spec:** `docs/superpowers/specs/2026-12-31-analytics-design.md`

## Global Constraints

- No git commits or pushes: the user commits on request only. Work in a `wt` worktree on branch `feat/analytics` and leave changes there.
- Comments: 1-2 lines, the why only. One-line docstrings. No new Go dependencies.
- No ID of any kind is stored or sent. Never sent: prompts, transcripts, session, project or host names, paths, commands, setting values, error text.
- On by default. Off with `analytics: false`, `naviclaude analytics off` or `DO_NOT_TRACK` (any value but empty, `0` or `false`). Never sends in a development build or when `CI` is set the same way.
- A config file that cannot be read counts as off: it may say `analytics: false`.
- Nothing is counted before the box is answered. Nothing is sent on the UTC day it was answered.
- Every failure is silent. The request has a 3 second limit, and the UI goroutine never waits on the file or the network, except for one file write at quit.
- Counts are sent as `1`, `2-5` or `6+`. Most sessions at once: `0`, `1`, `2-5`, `6-10`, `11-20` or `21+`.
- Tests never touch the real home directory, tmux server or network: use `t.Setenv("HOME", t.TempDir())` and `httptest`.
- Every Go task ends with `go build ./... && go vet ./... && go test ./...`, all passing.

## Review Focus

1. The config is broken and contains `analytics: false`: nothing is counted or sent (Task 2).
2. `naviclaude analytics off` runs while a dashboard or the phone server is open: they stop at their next write, and do not put the counts back (Task 2).
3. `Enter` is pressed out of habit as the popup opens: keys do nothing for the box's first second (Task 4).
4. The popup closes, or the network hangs, during a send: the day is never reported twice (Task 2).
5. An alert's banner opened the dashboard on a session: the box waits for the next launch (Task 4).

## Decisions made while planning

- **The day is marked as reported before sending**, and unmarked if sending fails. A dashboard killed mid-send loses that day instead of counting it twice.
- **One report becomes several PostHog events**, because PostHog charts events better than nested values. At about 15 events a day per user, the free 1M a month covers about 2,000 daily users.
- **The relay's size limit is 4 KB, not 2:** a report that names every feature, setting and error comes to about 2 KB.
- **`Esc` leaves the box unanswered:** nothing is counted, and it returns at the next launch.

---

### Task 1: The relay

**Files:**
- Create: `relay/names.json`, `relay/src/index.js`, `relay/test/index.test.js`, `relay/wrangler.jsonc`, `relay/package.json` (`"type": "module"`, `"private": true`, no dependencies), `relay/README.md`
- Modify: `.github/workflows/ci.yml`

**Interfaces:**
- Produces: `POST /v1/report`, answering 204 when stored, 400 when invalid, 413 over 4096 bytes, 404 for any other path or method, 502 when PostHog refuses.
- Produces: `relay/names.json` = `{"agents": [], "features": [], "settings": [], "errors": []}`. Task 2 tests that the Go lists are in it. Names are only ever added, since old versions keep sending theirs.
- Report body, all fields present:

```json
{"version":"0.12.0","os":"darwin","arch":"arm64","tmux":"3.8","agents":["claude"],"sessions":"6-10",
 "first_month":"2027-01","new_week":true,"new_month":false,
 "features":{"remote":"1","search":"2-5"},"settings":["theme"],"errors":{"session_scan":"1"}}
```

- `names.json` values:
  - agents: `claude codex pi`
  - features: `open resume fork jump search preview_search help detail stats usage remote phone theme filter next_attention line_numbers new_session new_tmux_session kill rename pin move reorder_groups copy_name copy_other copy_preview paste mark_unread changed_files open_editor open_folder history restore cli_list cli_wait cli_send`
  - settings: every top-level yaml key of `config.Config` except `analytics`
  - errors: `config keys config_write session_scan stats editor new_session new_tmux_session resume kill move restore remote usage_login copy paste other`

- [ ] **Step 1: Write the failing tests**, calling `worker.fetch(request, env)` with `globalThis.fetch` replaced by a recorder:
  - `valid report`: 204, and one call to `https://eu.i.posthog.com/batch/` whose `api_key` is `env.POSTHOG_TOKEN`.
  - `events`: the example gives one `daily_report`, one `agent_used` (`name`), two `feature_used` (`name`, `count`), one `setting_changed` (`name`) and one `error_seen` (`name`, `count`). Each also has `version`, `os`, `$process_person_profile: false` and `$geoip_disable: true`.
  - `no lasting id`: all events of one report share a `distinct_id`; the same report sent twice gives two different ones.
  - `drops what it does not know`: an extra field `"host":"x"`, feature `"/Users/me"`, count `"7"` and agent `"foo"` appear nowhere in the outgoing body, and the rest is stored.
  - `rejects`: 400 for bad JSON, an array, version `"dev"`, os `"/etc"` or first_month `"January"`; 413 for 4097 bytes; 404 for GET and for `/`.
  - `no address`: with `cf-connecting-ip: 203.0.113.9` on the request, that text is in neither the outgoing headers nor body.
  - `PostHog down`: 502 when the fetch throws or answers 500.
- [ ] **Step 2: Run** `node --test relay/test/`. Expected: fails, `index.js` not found.
- [ ] **Step 3: Implement** `export function clean(body, names)` (the cleaned report, or `null`), `export function events(report, id)` and the default `fetch`. Accepted shapes: version `^\d+\.\d+\.\d+(-[0-9A-Za-z.]{1,20})?$`; os `darwin|linux`; arch `amd64|arm64`; tmux `^(next-)?\d+\.\d+[a-z]?$`, else `other`; first_month `^20\d\d-(0[1-9]|1[0-2])$`. The outgoing request gets new headers, never the incoming ones. Nothing is logged.
- [ ] **Step 4: Write `wrangler.jsonc`:** name `naviclaude-stats`, main `src/index.js`, compatibility_date `2026-12-31`, `workers_dev: false`, `preview_urls: false`, `observability: {"enabled": false}`, route `{"pattern": "stats.nullflix.uk", "custom_domain": true}`. `POSTHOG_TOKEN` is a secret, never in the file.
- [ ] **Step 5: Add a CI step** `node --test relay/test/` after the Go tests.
- [ ] **Step 6: Run** `node --test relay/test/`. Expected: all pass.

---

### Task 2: Counting and sending

**Files:**
- Create: `internal/analytics/{names,store,report,send}.go` and their tests
- Modify: `internal/config/config.go` and its test, `internal/session/livestate.go` (export `lockFile` as `LockFile`), `internal/update/update.go` (export `isReleaseVersion` as `IsRelease`)

**Interfaces:**
- Produces: `config.Config.Analytics bool` with tag `yaml:"analytics"`, default `true`.
- Produces, in package `analytics`:

```go
type Feature string   // constants for every feature in names.json: Open, Resume, CLIList...
type ErrorKind string // constants for every error in names.json: ErrConfig, ErrOther...

func New(version string) *Store                  // state in ~/.config/naviclaude/analytics.json
func (s *Store) Status() (on bool, why string)
func (s *Store) NeedsNotice() bool               // on, and never answered
func (s *Store) Answer(on bool) error            // records it; off also deletes the counts
func (s *Store) Count(f Feature)                 // memory only
func (s *Store) CountError(k ErrorKind)          // memory only
func (s *Store) SawSessions(agents []string)     // one agent name per live session; memory only
func (s *Store) Used()                           // a key or click happened
func (s *Store) Flush() error                    // adds memory to the file
func (s *Store) Next(tmux string) (Report, bool) // false before the box is answered
func (s *Store) Send(ctx context.Context, tmux func() string) error // no-op unless due
```

- A nil `*Store` is valid, and every method on it does nothing, so test models need no setup.
- `why` is one of `on`, `analytics: false in the config`, `the config cannot be read`, `DO_NOT_TRACK is set`, `CI is set`, `development build`, `turned off, but the config could not be saved`.

- [ ] **Step 1: Write the failing tests**
  - Config: `TestLoadAnalytics`, like `TestLoadCheckForUpdates`.
  - `TestNamesAreInTheRelay`: every Go feature, error and setting name is in `../../relay/names.json`.
  - `TestNothingBeforeTheAnswer`: `Count` then `Flush` writes no counts, and `Send` makes no request.
  - `TestOffMeansOff`: for each reason in `why` except `on`, `Flush` writes no counts, `Send` makes no request, and `NeedsNotice` is false.
  - `TestBrokenConfigIsOff`: the config `analytics: false\n  bad: [` gives off and no request.
  - `TestTurnedOffElsewhere`: count, then write `analytics: false` to the config. The next `Flush` deletes the stored counts and drops those in memory.
  - `TestSendsOnceADay`: answered on 2027-01-04. No request that day; one on 01-05 after `Used`; none for a second `Store` that day; none on 01-06 without `Used`.
  - `TestNewWeekAndMonth`: reports on Fri 2027-01-29, Mon 02-01 and Tue 02-02 give `new_week` true, true, false and `new_month` true, true, false.
  - `TestFailedSendKeepsCounts`: after a 500, the counts and the previous report day are unchanged. No retry within the hour; the next one sends them.
  - `TestCountsDuringASend`: a count flushed while the server is answering survives into the next report.
  - `TestKilledDuringASend`: while the server is answering, a second `Store` makes no request, and the file already holds today as the report day.
  - `TestReportFields`: the JSON has exactly the 12 keys of Task 1; counts 1, 2, 5, 6 give `1`, `2-5`, `2-5`, `6+`; sessions 0, 1, 5, 10, 20, 21 give `0`, `1`, `2-5`, `6-10`, `11-20`, `21+`; `theme: dracula` gives `["theme"]`.
- [ ] **Step 2: Run** `go test ./internal/analytics/ ./internal/config/`. Expected: compile errors.
- [ ] **Step 3: Implement.**
  - `Flush` and `Send` read the config again each time, so a change made elsewhere applies at once.
  - Two locks: `analytics.json.lock` around each file change, and `analytics.json.send` through `session.TryLockFile` for the whole send. The first is never held during the request.
  - Order of a send: store today as the report day; make the request; on 2xx subtract what was sent, otherwise restore the previous day.
  - Changed settings: compare each top-level field with `config.DefaultConfig()` by reflection, ignoring `keys.RemoteSet`.
  - Address `https://stats.nullflix.uk/v1/report`; `NAVICLAUDE_ANALYTICS_URL` overrides it for tests. User-Agent `naviclaude/<version>`. The clock is a `now` field.
  - Write the file with `hookfile.WriteFile`, mode `0o600`.
- [ ] **Step 4: Verify** with the Go command above, plus `go test -race ./internal/analytics/`.

---

### Task 3: `naviclaude analytics`

**Files:**
- Create: `cmd/naviclaude/cli_analytics.go`, `cmd/naviclaude/cli_analytics_test.go`
- Modify: `cmd/naviclaude/subcommands.go`, `cmd/naviclaude/main.go` (usage text), `cmd/naviclaude/cli_skill.go`

**Interfaces:**
- Consumes: `analytics.New`, `Status`, `Answer`, `Next`, `Count`, `Flush`; `config.Load`, `config.SaveSince`.
- Produces: `func runAnalytics(args []string) int`.

- [ ] **Step 1: Write the failing tests**
  - `TestAnalyticsStatus`: prints `Analytics are on.` or `Analytics are off: <why>.`, exit 0.
  - `TestAnalyticsOffAndOn`: `off` writes `analytics: false`, keeps the file's comments and deletes the counts. `on` writes `true` and counts as answering the box. With `DO_NOT_TRACK=1`, `on` also says it still stays off, and why.
  - `TestAnalyticsOffWithABrokenConfig`: exit 1, the file is unchanged, and the message says that nothing is sent while the config cannot be read.
  - `TestAnalyticsShow`: stdout is byte for byte the body `Send` posts. Before the box is answered it prints `Nothing is collected yet.`
  - `TestAnalyticsUsage`: an unknown word gives exit 2.
  - `TestScriptingCounts`: `list`, `wait` and `send` each count once; `skill` and `hook` never do.
- [ ] **Step 2: Run** `go test ./cmd/naviclaude/ -run 'Analytics|ScriptingCounts'`. Expected: compile errors.
- [ ] **Step 3: Implement.** `runScripting` counts and flushes before it runs the command, because `wait` can last for hours.
- [ ] **Step 4: Verify** with the Go command above.

---

### Task 4: The box

**Files:**
- Create: `internal/ui/notice.go`, `internal/ui/notice_test.go`, `internal/app/handle_analytics.go`, `internal/app/handle_analytics_test.go`
- Modify: `internal/app/app.go` (`Model`, `New`, `View`, `handleKey`, `resizeComponents`), `internal/app/modes.go`, `internal/app/mouse.go` (`overlayOpen`, `handleOverlayMouse`, `overlayHintKey`), `internal/app/select.go` (`WithSelect`)

**Interfaces:**
- Consumes: `Store.NeedsNotice`, `Store.Answer`.
- Produces: `Model.analytics *analytics.Store`, `ModeNotice` (label `analytics`), and `ui.NoticeModel` with `Show`, `Hide`, `IsVisible`, `SetSize`, `View` and `ActionAt(x, y int) (string, bool)`, as in `ui.RemoteModel`.

Text of the box, wrapped to fit 40 columns or more:

```text
Help improve naviClaude

Once a day it can send a small usage report: version, system,
agents, which features you used, which settings you changed, and
the kinds of errors.

No ID. Never prompts, names, paths or commands.
See it any time: naviclaude analytics show

Enter  keep it on      x  turn it off
```

- [ ] **Step 1: Write the failing tests**
  - `TestNoticeShowsOnce`: shown when `NeedsNotice`; after `Enter` a new model on the same home directory does not show it.
  - `TestNoticeOff`: `x` saves `analytics: false` through `writeConfig`. If that save fails, it is off all the same and the status bar says the config write failed.
  - `TestNoticeIgnoresEarlyKeys`: `Enter` and `x` within 1 second of the first draw do nothing; `Ctrl+C` still quits.
  - `TestNoticeEsc`: closes it, records nothing, and the next launch shows it again.
  - `TestNoticeWaitsForAJump`: a model with `WithSelect("%12")` does not show it.
  - `TestNoticeMouse`: a click on either action works like its key; a click elsewhere does nothing.
  - `TestNoticeFits`: at 40x15 and 120x40, every line of `View()` is within the width and both actions are visible.
- [ ] **Step 2: Run** `go test ./internal/ui/ ./internal/app/ -run Notice`. Expected: compile errors.
- [ ] **Step 3: Implement**, following how `ModeRemote` is wired. The first second is measured with `m.clock()`.
- [ ] **Step 4: Verify** with the Go command above.

---

### Task 5: Counting in the dashboard and on the phone

**Files:**
- Modify: `internal/app/app.go`, `mouse.go`, `reorder.go`, `restore.go`, `motion.go`, `history.go`, `handle_{filter,previewsearch,usage,remote,themepicker,analytics}.go`
- Modify: `cmd/naviclaude/serve.go`, `cmd/naviclaude/serve_auth.go`
- Test: `internal/app/handle_analytics_test.go`, `cmd/naviclaude/serve_auth_test.go`

**Interfaces:**
- Consumes: `Store.Count`, `CountError`, `SawSessions`, `Used`, `Flush`, `Send`.
- Produces: `func (m *Model) fail(kind analytics.ErrorKind, err error)`, replacing `fail(err)`; `func (m Model) analyticsCmd() tea.Cmd`.

Each feature is counted in the one function that every route to it passes through:

| Feature | Where |
|---|---|
| `open` | `setFocus`, on entering `ModePassthrough` |
| `resume`, `fork` | `resumeInSessionCmd`, `forkResumeCmd` |
| `jump`, `history` | `jumpToPane`, `stepFocusHistory` |
| `search`, `help`, `stats`, `theme`, `changed_files` | their cases in `handleListKey` |
| `preview_search`, `detail`, `usage`, `remote` | `openPreviewSearch`, `openDetail`, `openUsage`, `openRemote` |
| `filter`, `next_attention`, `line_numbers` | `toggleStatusFilter`, `nextAttention`, `toggleLineNumbers` |
| `new_session`, `new_tmux_session` | `createAgentSessionIn`, `confirmNewTmuxSession` |
| `kill` | `killSessionCmd` |
| `rename` | `startRenameSession`, `startRenameGroup` |
| `pin` | `togglePin`, `toggleGroupPin` |
| `move`, `reorder_groups` | `openMovePicker` and `dropSession`, `dropGroup` |
| `copy_name`, `copy_preview`, `paste` | `copySessionName`, `finishPreviewSelection` when text was copied, `pasteIntoPreview` |
| `copy_other`, `mark_unread`, `open_folder` | their cases in `executeContextAction` |
| `open_editor` | `openInEditor`, `openInEditorCmd` |
| `restore` | `applyRestoreDone`, when `restored > 0` |
| `phone` | `authed` in the web server, once per UTC day |

- [ ] **Step 1: Write the failing tests**
  - `TestEachFeatureCountsOnce`: a table over every feature above except `phone`, with its key and, where there is one, its menu action or mouse route. Each route adds exactly 1 to that feature and 0 to the others, except that `paste` and `copy_preview` may also add `open`.
  - `TestAnErrorCountsItsKind`: a failed session scan adds one `session_scan`, and the stored file does not contain the error's text.
  - `TestOnlyInputMakesAReportDue`: ticks, hovering and focus reports do not call `Used`; a key or a click does.
  - `TestQuitSavesCounts`: quitting straight after a key leaves its count in the file.
  - `TestPhoneCountsOncePerDay`: two signed-in requests on one day add 1; one that is not signed in adds 0.
- [ ] **Step 2: Run** `go test ./internal/app/ ./cmd/naviclaude/ -run 'Feature|Kind|Input|QuitSaves|PhoneCounts'`. Expected: failures.
- [ ] **Step 3: Implement.**
  - `analyticsCmd` runs from `tickSessionMsg`, one at a time, and does `Flush` then `Send` off the UI goroutine. The tick passes the live sessions to `SawSessions`.
  - `persistViewState` also calls `Flush`, since every way out goes through it.
  - Every call of `fail` gets the matching kind; `errMsg` gets `ErrOther`. The "config write failed" messages also count `ErrConfigWrite`, and failed copies and pastes `ErrCopy` and `ErrPaste`.
- [ ] **Step 4: Verify** with the Go command above, plus `go test -race ./internal/app/`.

---

### Task 6: Docs

**Files:**
- Create: `docs/analytics.md`
- Modify: `README.md`, `docs/README.md`, `docs/configuration.md`, `docs/usage.md`, `docs/superpowers/specs/2026-12-31-analytics-design.md`

- [ ] **Step 1: Write `docs/analytics.md`:** why it exists, every field with an example, the full lists from `names.json`, what is never sent, when it is sent, the three ways to turn it off, `naviclaude analytics show`, where it goes (the relay, then PostHog EU, kept 1 year), and the limits from the spec. Say that Cloudflare sees the address of the connection, as with any website, and that the relay does not read or pass it on. Do not call the data "anonymous".
- [ ] **Step 2: Link it** from both tables of docs, add the `analytics` option to the example and table in `docs/configuration.md`, the command to `docs/usage.md`, and one line to the README's features that says it is on by default and how to turn it off.
- [ ] **Step 3: Update the spec** with the four decisions made while planning.
- [ ] **Step 4: Test the lists:** `TestDocsNameEverything` in `internal/analytics` checks that every name in `names.json` is in `docs/analytics.md`. Then run the Go command above.

---

### Task 7: Go live (with the maintainer)

Each step here changes an outside service, so it waits for the maintainer's go-ahead.

- [ ] **Step 1 (maintainer):** create a PostHog project in the EU region, set "IP data capture configuration" to discard, and copy the project token.
- [ ] **Step 2 (maintainer):** in `relay/`, run `npx wrangler@4.177.0 login`, then `npx wrangler@4.177.0 secret put POSTHOG_TOKEN`.
- [ ] **Step 3: Deploy** with `npx wrangler@4.177.0 deploy`. Check that `curl -s -o /dev/null -w '%{http_code}' https://stats.nullflix.uk/` prints `404`.
- [ ] **Step 4: End-to-end check** with a binary built with `-ldflags "-X main.version=0.0.1"` and a temporary `HOME` whose state says the box was answered yesterday: press a key and see the events in PostHog with no IP address or location. Quit, open it again, and see no second report.
- [ ] **Step 5: Build the dashboard**, leaving out version `0.0.1`:

| Chart | Event | Shown by |
|---|---|---|
| Daily users | `daily_report` | day |
| Weekly / monthly users | `daily_report` where `new_week` / `new_month` is true | week / month |
| Who comes back | `daily_report` where `new_month` is true | month, split by `first_month` |
| Versions; systems; tmux | `daily_report` | split by `version`; `os`; `tmux` |
| Agents | `agent_used` | split by `name` |
| Features | `feature_used` | split by `name`, most used first |
| Changed settings | `setting_changed` | split by `name` |
| Errors | `error_seen` | split by `name` and `version` |

- [ ] **Step 6: Release** only when the maintainer asks, with this change first in the release notes.
