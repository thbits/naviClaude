[Docs index](README.md)

# Features

Everything naviClaude does, grouped by area; the other pages explain how to use and configure it.

- [Session list](#session-list)
  - [Rows and status](#rows-and-status)
  - [Activity and background work](#activity-and-background-work)
  - [Order and grouping](#order-and-grouping)
  - [Finding and filtering](#finding-and-filtering)
  - [Title bar and scripting](#title-bar-and-scripting)
- [Preview and details](#preview-and-details)
- [Managing sessions](#managing-sessions)
- [Customization](#customization)

## Session list

### Rows and status

- **Session sidebar** -- lists active and recently closed Claude Code sessions, grouped by tmux session. Each row shows the session's name (your rename, else Claude's own session title, else its slug), how long ago it was last active, and its first prompt as a summary. Scripted runs (`claude -p`, the SDK) that inherit a session's pane are not listed
- **Codex and Pi sessions** -- OpenAI Codex CLI and Pi panes are listed next to Claude Code's, with the same status, activity line, context bar, changed files, preview, history, resume / fork and restore. Their rows carry a dim tag before the time (`cx`, `pi`); Claude rows are unchanged, and with only Claude installed nothing else changes either. Each agent keeps its own words and shows only what it supports: Codex has subagents and background terminals, Pi has no permission prompts, and ultracode, Monitor watches and workflows are Claude's alone (see [Codex and Pi](codex-and-pi.md))
- **Native status detection** -- reads Claude Code's own status file (`~/.claude/sessions/<pid>.json`) for working / waiting / idle and what a waiting session waits for; older Claude versions fall back to the pane's text, process CPU and recent transcript writes
- **Breathing status dots** -- active sessions pulse green (including ones whose subagents, background shells or Monitor watches are still running), waiting sessions pulse amber, a blue `◉` marks a session that finished while you were away
- **Ultracode marker** -- a purple `󰉁` before the row's time marks a session running with ultracode on (`/effort ultracode`), detected from the transcript and cleared when it is turned off or the process restarts
- **Context usage bar** -- current token usage vs the context window (`ctx ━━━──── 62K/1M (6%)`), amber from 60% and red above 85%; the window size is inferred from the model id (1M for Claude 5 models, Fable, Opus and `[1m]` variants, 200K otherwise, bumped if usage already exceeds it)
- **Repo, branch and changes line** -- the session's git repo, branch and its edited files at a glance (` naviClaude ⎇ main ↑2↓1 · 3 files +120/−8`); `↑2↓1` is how many commits the branch is ahead of / behind its upstream as of your last fetch (naviClaude never fetches), left out when level, detached or without an upstream; the repo name is dropped when the pane is too narrow for both

### Activity and background work

- **Live activity line** -- under the selected session, what Claude is doing right now: running subagents, background shells and Monitor watches first (`󰚩 2 agents ·  1 shell · 󰈈 1 monitor`, Nerd Font glyphs), then the tool in flight, its target and the turn time (`Bash · go test ./... · 42s`, or `󰧑 thinking` between tools); what it is waiting on you for (`needs approval: Edit`, `question: ...`, `plan approval`); or `✓ done 5m ago`
- **Background work on every row** -- sessions you are not on show the same `󰚩 2 agents ·  1 shell · 󰈈 1 monitor` counts under their summary while anything is still running, plus `󰧑 thinking` while the main thread is mid-turn
- **Subagents by name** -- an agent that names its running subagents (Codex's agent paths, Pi's `subagent` tool runs) gets one line each under the selected session (`󰚩 explorer · map the auth flow`), in the style of the workflow lines below; other rows show the count (`󰚩 2 subagents`)
- **Workflow runs** -- running Workflow tool runs count as background work, so the session stays working while only a workflow is left: rows show ` 1 workflow (3 agents)`, and the selected session gets one line per run with its name, current phase and the agents running now (` native-arch-build-design · Review · review:infra, review:tests`)

### Order and grouping

- **Attention-first ordering** -- each group splits into pinned, waiting, done, working and idle sections (see [Sections](usage.md#sections)); pinned tmux sessions, then groups with a pinned session, then groups with a session waiting on you or done unseen sort to the top
- **Auto-collapse** -- a group collapses once all its sessions have been idle for `collapse_after_hours`, and the Closed group starts collapsed; groups you toggle yourself are left alone

### Finding and filtering

- **Fuzzy search** -- filter by project name (the directory name, not a name you set with `r`), first prompt, directory, git branch or tmux session name (and, with more than one agent in use, the agent: `codex`), across every closed session still on disk (not just the last `closed_session_hours`)
- **Next-attention key** -- `Space` jumps to the next session waiting on you, then to the ones that finished unseen, and when there are none cycles the working ones, opening a collapsed group on the way
- **Status filters** -- `w` / `d` / `a` / `i` narrow the list to waiting, done, working or idle sessions, with a `filter: done` tag in the title bar

### Title bar and scripting

- **Scripting and agents** -- `naviclaude list`, `wait` and `send` read and drive Claude, Codex and Pi sessions from scripts or other agent sessions, and `naviclaude skill` prints a Claude Code skill that teaches them (see [Scripting](scripting.md))
- **Status title bar** -- one row with live counts of sessions restoring / working / needing you / done / idle; the footer shows a few hints for the current mode and `? more` opens the help overlay

## Preview and details

- **Live preview** -- real-time tmux pane capture of the selected session. A closed session shows its last conversation turns (`You` / `Claude`) instead, and a group header shows a summary of its sessions (status counts, total CPU/memory, models, projects, and agents when it mixes them)
- **Preview search** -- `S` searches the text in the preview (a live pane with its tmux history, or a closed session's conversation), highlights every match and steps through them with `n` / `N`, showing a `3/17` counter
- **Rich preview header** -- project, branch, tmux target, status badge (including what a waiting session waits for), uptime, model (e.g. `Opus 5.5`; another vendor's id as written, e.g. `gpt-5.5`, when more than one agent is in use), CPU/memory, and a red `cache expired` tag once the session has idled past Claude's 1-hour prompt cache
- **Passthrough mode** -- type directly into a session without leaving the TUI
- **Changed-files sidebar** -- a right-hand panel listing the files the selected session edited, with per-file `+/-` counts (live `git diff` while uncommitted, a persistent transcript estimate afterwards, shown faint); open any file in your editor. Only the main thread's edits are listed, not subagents'
- **Detail popup** -- view session metadata (project, the agent when more than one is in use, CWD, branch, status, session ID, tmux target, transcript file, slug, model, Claude Code version, start time / uptime, message count, and CPU/memory for live sessions)
- **Account usage** -- the title bar shows how much of your Claude and Codex plan is used, as the vendor reports it for the whole account, for the 5-hour and the weekly limit. A mark on each bar (`■■■──┃────`) shows how much of that time has passed: the squares are what you used, the thin line what is left. The usage stays gray while it is well behind the mark, turns amber at 80% of the way to it and red once past it. With room, each limit says when it resets: the time for the 5-hour one, the day for the weekly one (`↻18:30`, `↻Sat`). A window with less than 10% used stays gray. A limit on one model (`fable`) is there too, and paid extra usage joins from 75% (`usage_extra: false` keeps it out). On a narrower terminal the bars get shorter, then the gray limits lose their reset, then a model's limit under 75% goes, then the bars and the names of the limits; the session counts stay. `U`, or a click on the usage, opens a popup with every limit, where `r` refreshes and `Enter` logs in an agent that is logged out. An agent that is logged out, or runs on an API key, is not in the title bar. The numbers come from files the agents keep; when they are over 10 minutes old, naviClaude has the agent refresh them in the background (`claude -p "/usage"`, which calls no model, or Codex's app server). It never reads a login token. Pi reports no account usage
- **Remote** -- `R` opens naviClaude on your phone: it starts a web server on this computer and an [OpenTunnel](https://github.com/anomalyco/opentunnel) tunnel to it, and shows a QR code that adds a device once you allow it. The same sessions, their conversations, subagents and shells, and you can type into them and answer their questions. While the tunnel is open the bottom right of the screen says `● tunnel open`; `x` in the popup stops it, `d` lists the devices and signs them out. Nothing starts until you press `R`; left open, it comes back when naviClaude starts (see [Remote](remote.md))
- **Usage statistics** -- rebuilt from your Claude Code transcripts, merged with those of every other agent that reports usage (a `By agent` block breaks the totals down once two agents have data; projects are joined by directory): sessions, prompts, output and total tokens (each API response counted once; cache reads/writes and subagents included), top projects, prompts per day (per hour for Today), model share and busiest hour, filtered by All time / This week / Today. It only covers transcripts the agents still keep on disk. For Claude, per-file summaries are cached in `naviclaude/transcript-stats.gob` under your user cache dir (`~/Library/Caches` on macOS) so reopening it is fast; Codex and Pi files are read again after each launch. On a short terminal the popup shows fewer projects and models and drops the chart so that it fits

## Managing sessions

- **Session management** -- create new sessions (from an fzf-style directory picker, see below; with more than one agent in use, `Shift+Tab` there switches between Claude, Codex and Pi), kill existing ones after a `y` confirm, rename them, move them between tmux sessions, and resume closed sessions into any tmux session (or a brand-new one) via a target picker
  - The directory picker searches the dirs under the current dir (6 levels) and your home dir (4 levels, hidden dirs skipped), plus your other sessions' dirs and, if installed, [zoxide](https://github.com/ajeetdsouza/zoxide) dirs
  - It uses fzf's matching algorithm and extended syntax: `'exact`, `^prefix`, `suffix$`, `!exclude`
- **Mouse support** -- click and double-click rows, drag sessions and groups to reorder or move windows between tmux sessions, right-click context menus, drag to copy preview text, right-click to paste into a session (see [Mouse](keys-and-mouse.md#mouse))
- **Restore after restart** -- after a reboot or tmux restart, the first launch resumes the sessions that were running, back in the same pane when tmux-resurrect restored it (see [Restore after restart](usage.md#restore-after-restart))
- **Attention alerts** -- a sound, a colored bell / check after the tmux window name and an optional desktop banner (click it to land on that session) when Claude needs you or finishes, even while naviClaude is closed (see [Notifications](notifications.md))

## Customization

- **Tips** -- now and then a launch shows one dim tip in the bottom bar for a few seconds; turn them off with `tips: false`
- **Usage report** -- once a day, which parts of naviClaude are used, with no ID; on by default, and `naviclaude analytics off` turns it off (see [Usage analytics](analytics.md))
- **11 built-in color themes** with a live theme picker, and an opt-in mode that follows the OS light / dark appearance (see [Themes](configuration.md#themes))
- **Configurable key bindings** and layout options
