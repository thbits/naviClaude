# Codex and Pi harnesses

Date: 2026-12-24
Status: Implemented
Verified against: Codex CLI 0.180.0, Pi 1.11.0 (macOS, tmux 3.8a)

## Intent

naviClaude lists, monitors and drives Claude Code sessions. Give OpenAI Codex CLI
and Pi the same treatment: live status, hooks, subagents, background work,
context, history and resume. Each agent keeps its own terms and shows only what
it really supports.

Goals
- A Codex or Pi pane shows up like a Claude pane: status, title, activity line,
  subagents, context bar, changed files, preview, resume and fork, history, restore.
- `naviclaude hooks install` sets up whatever each agent offers: Claude hooks,
  Codex hooks, a Pi extension.
- `list`, `wait` and `send` work for all three.
- Claude-only users see no change: same rows, keys, config, hook command and version.
  Small differences are listed under [Changes for Claude](#changes-for-claude).

Non-goals
- No external plugin protocol. No sqlite dependency; the one new module is go-toml
  (see Codex). No Codex Cloud or Codex app threads.
- Nothing invented to fill gaps: no approval state for Pi (it has no permission
  prompts), no ultracode, monitors or workflows outside Claude.

Anti-goals
- Marking the wrong pane. An unidentified session is better than a guess.
- Weakening an agent's safety: naviClaude never writes Codex's hook trust hashes
  or suggests bypassing the review. A broken Pi extension must never stop Pi.

## Approaches considered

1. Same as Claude: the hook reads `$TMUX_PANE` and marks that pane. Rejected for
   Codex. Its TUI is a thin client of one shared `codex app-server` daemon, and
   hooks run in the daemon with the environment of whichever pane started it.
2. Force `codex --no-daemon` so hooks and files belong to the pane. Rejected: it
   changes how the user runs Codex and misses sessions naviClaude did not start.
3. **Chosen:** observe from outside, and use each agent's best native signal. Codex:
   terminal title plus rollout files, hooks only as events. Pi: a small extension
   that writes a live status file. Screen text is the fallback for both.

## Generic seam

Dependencies: `session` <- `harness` <- `harness/{claude,codex,pi}` <- `agents`
(registry builder) <- `app`, `cmd`. `attention` imports `harness`, never a
concrete harness. `ui` imports neither.

```go
// harness
type LiveQuery struct { PID int; SessionID, PaneID string }
type LiveState struct {
    Status, WaitingFor string // busy | waiting | idle
    UpdatedAt int64
    Failed *HookEvent // alert for a failed turn the agent fires no hook for
}
type StateProvider interface { LiveState(q LiveQuery) (LiveState, bool) }

type HookEvent struct {
    Kind      EventKind // attention | done | busy | clear | "" (ignore)
    SessionID, Title, Detail, Subtitle string
    PID       int
    Panes     []string  // resolved panes; nil means $TMUX_PANE
    Headless  bool      // nested or scripted run: never touches a pane
}
type HookParser  interface { ParseHook(payload []byte, getenv func(string) string) (HookEvent, error) }
type Integration interface { // what "naviclaude hooks" manages
    Install(exe string) (notes []string, err error)
    Uninstall() (notes []string, err error)
    Check() (hookfile.Report, error)
}
```

- `Info` gains `Badge` ("" for Claude, "cx", "pi").
- `SessionActivity` gains `AgentRuns []AgentRun{Name, Detail}` (subagents running
  now, by name) and `Terms{Agent, Shell}`, copied to `Background`. Zero Terms means
  Claude's words, so Claude output does not change.
- `naviclaude hook` without a name stays Claude's. Others: `naviclaude hook codex|pi`.
- The JSON hooks editor (`hookfile`: ordered keys, symlink-safe, backup) is shared by
  Claude and Codex. Every file an install touches is written in one step (temporary file,
  then rename), so a crash or a full disk leaves the old one. Backups have mode 0600.
- A pane matches the agent's own process, in the foreground first, and never a child
  of a scripted run. Codex is matched by its whole command line (`ProcMatcher`).
- Names and prompts from transcripts and models lose control characters before they
  are drawn: an escape sequence in them would reach the terminal.
- A done event that ends in a plan prompt (`WaitingPlan`) is raised as attention.

## Codex

| Need | Source |
|---|---|
| Pane is Codex | live process `codex` under the pane; not `app-server`, `exec-server`; first non-flag argument not `exec`, `e`, `review` or another utility command |
| Session | thread id prefix in the pane title (`session-id` title item), resolved to its root thread; then argv `resume <id>`, unless the title shows another thread; then, only without the daemon, the open non-subagent rollout; then the thread name if unique in that directory; else unidentified |
| Waiting | title `Action Required`, or an approval, question or plan dialog on screen |
| Working | title spinner or `Working` while the process that runs the turns is alive, or `Ready` while subagents run |
| Idle | title `Ready` with nothing running |
| Failed turn | the rollout: Codex fires no hook for it, so the busy watcher raises the alert |
| Activity, tokens, files, turns | rollout JSONL, tailed incrementally; a thread is its newest rollout plus the kept part of the older ones (rewind); legacy event names are read too |
| Titles | `session_index.jsonl`, last entry wins |
| Subagents | parent rollout started minus ended, minus children whose own last turn record is complete or aborted, and those last heard of before the process that runs them started (a crash); named by agent path, or nickname for v1 agents |
| Background terminals | rollout `command_sessions`, with the same crash rule; Codex calls them background terminals |
| Resume / fork | `codex resume <id>` / `codex fork <id>` |

A title without a live Codex process is stale and ignored.

Hooks are events only (sound, banner, pane mark). The parser maps the root
`session_id` to panes through the title scan. `$TMUX_PANE` counts only when the
hook's parent is a Codex TUI process. Events with `agent_id` never set busy.
Stop with running subagents is not done yet: the last subagent to stop reports it. A
scripted run (`codex exec`) touches no pane. Hooks print nothing: Codex would add
it to the model's context.

`hooks install codex`
- Updates naviClaude's groups in place in `$CODEX_HOME/hooks.json` and appends new ones
  last. Trust is keyed by position and content, so existing groups must not move.
  Uninstall can move hooks added after ours; it names them, and Codex asks again.
- Adds `session-id` (with activity and run state) to `[tui] terminal_title` in
  `config.toml`, merging into the existing table and value, with a backup. The
  edited text is parsed (go-toml) and must differ in that one value only, else nothing is
  written and the line to set is printed. A read-only file gets the same message.
- Records what it changed in `~/.config/naviclaude/codex-install-<id>.json`, one per
  Codex home, so uninstall can put the title back.
- Tells the user to approve the hooks in Codex (`/hooks`), unless all are approved.
  `hooks status` compares the stored trust hashes with the ones Codex 0.180.0 computes.

## Pi

A dependency-free extension, `<agent dir>/extensions/naviclaude.ts`, is Pi's
counterpart to hooks. It is wrapped so that no failure of its own can stop Pi.

- Writes one live file per process, atomically: pid, start time, mode, session id
  and file, name, cwd, status, waiting reason, tools in flight, subagents, context.
  On Linux also the start time in kernel ticks, which a clock change does not affect.
- Status: `agent_start` busy; `ui_prompt_start`/`_end` waiting (any extension's
  dialog); `agent_settled` idle. The waiting hook is sent only during a run: a dialog
  opened while Pi is idle is a menu, not a request.
- Only `mode == "tui"` runs `naviclaude hook pi`, so headless runs and subagent
  children stay silent, and `mode` positively identifies them.
- The first session of a process owns the live file until it shuts down or Pi replaces
  it. Subagents an extension runs in the same process are ignored.
- Aborted runs and mid-turn `/new` clear the pane without an alert. Escape during a retry
  wait settles as an error in Pi; the extension tells it apart by the context edit Pi
  writes before it waits.
- `/reload` keeps the live file for 5 seconds, so it goes away only if the extension did.

The reader joins by pid, and accepts a file only if the pid is alive and started
when the file says. Of several Pi processes in a pane, the foreground one counts.
Without the extension, a Pi pane is still listed, with status from the screen.

Subagents: Pi has none built in. The extension reports runs of tools that follow
the shape of Pi's own `subagent` example, and child processes are not listed as sessions.

Resume / fork: `pi --session <file>` / `pi --fork <file>`.

## App

- `n` / `N`: the directory picker gets `Shift+Tab` to switch agent, starting from the
  selected session's agent, else `default_harness`. Hidden with one agent. No added step.
- Rows of Codex and Pi sessions carry a dim badge; Claude rows are unchanged.
- The selected session lists its running subagents by name, like workflow runs.
- Detail popup shows the agent; search matches it; stats merge all agents, with a
  per-agent block when more than one has data, joining projects by directory. The popup
  shortens its lists and drops the chart until it fits the terminal.
- Startup lists live sessions first. Each agent's history then loads on its own, so a slow
  one delays only its own closed sessions. An agent installed later needs a restart.
- Config: `default_harness` and `harnesses.{codex,pi}.{enabled,command,process_names}`,
  `enabled: auto|true|false`. Auto means its state directory or command exists.
  A value it does not know counts as auto and is reported at startup.
- `naviclaude hooks install|uninstall|status [claude|codex|pi|all]`; without a name,
  every agent in use. Status and uninstall also cover a disabled agent that still has the
  hooks; `install all` skips an agent that is absent or disabled. The hooks of a disabled
  agent do nothing.
- `list --json` gains `harness`.

## Changes for Claude

Compared screen by screen and command by command with the version before this work:

- `pid` in `list --json`, and the CPU and memory shown, are Claude's own. They were the
  shell's when Claude was started from a prompt. `K` therefore ends Claude at once; it
  used to signal the shell and wait 15 seconds.
- The backup of `settings.json` has mode 0600.
- The statistics popup fits a short terminal.
- `list --json` has `harness`; help texts name the other agents.

## Known limits

- A pane left with a done mark keeps it after Codex quits, until it is visited.
- Two Codex subagents that finish while the user's own slow `SubagentStop` hook runs can
  each see the other as running, and then no done alert is raised.
- Escape within half a second of a failed Pi attempt counts as a failure.
- A Pi reload longer than 5 seconds leaves the row without a session id until it ends.
- Legacy Codex rollouts do not record v1 subagents, so those stay invisible.
- Codex rollouts compressed to `.jsonl.zst` are not read: those sessions are missing from the
  Closed group, search, preview and statistics until Codex unpacks them.

## Verification

Unit tests on trimmed real transcripts, titles and screens. Then live, in a
throwaway home and tmux server: detection, working, waiting, done, interrupt,
subagents, background work, two sessions in one directory, resume, fork, kill -9.
