# Account usage

Date: 2026-12-29
Status: Implemented
Verified against: Claude Code 2.1.358 on macOS. Codex from its source and a stand-in only, never with a real ChatGPT login.

## Intent

Show how much of the account's plan is used, in the title bar, so
you see a limit coming without opening `/usage` in a session.

Goals
- The account's real numbers, as the vendor reports them, for all machines.
- Read them from files the agent already keeps. Ask the agent only to refresh them.
- Let the user log a logged-out agent in from naviClaude, without the title bar nagging about it.

Non-goals
- No estimates from transcripts, and no price table.
- No spend for API-key accounts: the real figure needs an organization admin key.
- Nothing for Pi: no account usage was found in its files.

Anti-goals
- naviClaude never reads, stores or sends a login token. The agent's own CLI does that.
- Never suggest a login that would change how a working agent is billed.
- Never show an old number as if it were current.

## What it looks like

```
 naviClaude  ● 2 working · ◎ 1 needs you      Claude 5h ■■■───┃─── 34% ↻18:30  week ■■■■■┃──── 52% ↻Fri    Codex …    home
```

It started as a line under the key hints and moved to the title bar: usage is status,
like the session counts there, and it no longer costs a row.

- `■` is the used part, `─` what is left. `┃` marks how much of the window's time has
  passed, so use can be read against it.
- Gray while use is behind the pace, amber from 80% of it, red past it. Under 10% used
  stays gray, because a window that has just started is always near its mark.
- A limit without a known length has no mark: amber from 75%, red from 90%.
- `↻` is the reset: a time within 24 hours, else a weekday. Every limit shows it when there
  is room; the gray ones lose it first.
- A weekly limit on one model, such as Fable, is shown while there is room, and from 75%
  always. Paid extra usage joins from 75%, unless `usage_extra: false`.
- On a narrow terminal it shortens the bars, then drops the gray limits' resets, a low
  model limit, the bars and the names, in that order. The session counts lose their
  labels before the usage goes, and are never pushed out.
- An agent with nothing to show, or logged out, is left out.
- Data older than 20 minutes is gray, without bars, and shows its age (`25m ago`).
- `usage_line: false` in the config turns it off and stops all refreshes.

`U`, or a click on the usage, opens a **Usage popup**: every window of each agent
(including Claude's per-model weekly limits), extra spend, when it was read, and the
login state. `r` refreshes now. `Enter` on a logged-out agent starts its login.

## Where the numbers come from

### Claude

1. **File.** `cachedUsageUtilization` in Claude's `.claude.json`: `fetchedAtMs`,
   `accountUuid` and `utilization` with `five_hour`, `seven_day`, `limits[]` (per
   model) and `extra_usage` (`used_credits`, `monthly_limit`, `decimal_places`).
   Ignore it when `accountUuid` differs from `oauthAccount.accountUuid`.
2. **Refresh.** Claude updated that entry when `/usage` ran, and not from the normal
   sessions open at the time. So when it is over 10 minutes old, run in the background:
   `claude -p "/usage" --output-format json --no-session-persistence
   --strict-mcp-config --settings '{"disableAllHooks":true}'`, then read the file again.
   It uses no tokens, and took 10-12 s and about 10 s of CPU, so it runs at low priority.
   Its text output is ignored.

The entry is undocumented. Every field is optional: a missing one hides its part.

### Codex

1. **File.** The newest `rate_limits` in the rollout files naviClaude already parses:
   `primary` and `secondary`, each with `used_percent`, `window_minutes`, `resets_at`.
   Labels come from `window_minutes` (300 is `5h`, 10080 is `week`).
2. **Refresh.** When that is over 10 minutes old, start `codex app-server` on stdio, send
   `initialize`, `account/read` and `account/rateLimits/read`, and stop it. Codex uses its
   own login. The answer is saved in naviClaude's cache directory.

The newer of the two wins. `individual_limit` (used, limit, unit) fills the `extra` slot.

### Both

- Refresh only while naviClaude is open and the agent is enabled, one at a time.
- File timestamps are the throttle, so two open naviClaudes do not both refresh.
- A failed refresh keeps the last numbers, which then age, and is retried 10 minutes later.
- A window whose reset has passed is dropped, and a refresh starts at once.
- Helpers run in their own session, so closing the tmux popup does not cut a refresh short.
- Nothing is refreshed while no tmux client shows naviClaude's window.
- Helpers run without `TMUX` and `TMUX_PANE`, so they never mark a pane.

## Login

Checked only when there are no usable numbers after a refresh.

| | Claude | Codex |
|---|---|---|
| Check | `claude auth status --json` | `account/read` |
| Logged out | not in the title bar; the popup offers `claude auth login` | same, with `codex login` |
| API key, Bedrock or gateway | left out of the title bar; the popup says there are no plan limits | same |

`Enter` hands the terminal to the login command, the way the editor opens today
(`tea.ExecProcess`). The user finishes in the browser, naviClaude comes back and
refreshes. Cancelling returns to the popup with nothing changed.

## Approaches considered

1. Estimate from transcripts. Rejected: not the account's usage.
2. Call the vendors' private usage endpoints. Rejected: undocumented, needs the login
   token, and Claude's has reports of persistent 429s.
3. Claude's status line data. Rejected: documented for Pro, Max and Ultra only, and
   it means wrapping the user's own status line.
4. **Chosen:** read the agents' files, and let their CLIs refresh and log in.

## Code

- `internal/usage`: the shared types (agent, windows, extra, read time, login state).
- `harness.UsageProvider`: optional, like `StatsProvider`. Methods to read the files,
  refresh, and name the login command. Claude and Codex implement it.
- `ui`: the title bar summary and a usage popup. `app`: the timer, `U`, clicks and login.

## Tests

- Fixtures with invented numbers: full, missing fields, another account, expired
  window, API key, logged out.
- The summary at every width up to 200 columns, beside the session counts; clicks on it.
- Refresh throttling, failure and login return, with fake `claude` and `codex` commands.
- Still open: Codex checked against a real ChatGPT login.
