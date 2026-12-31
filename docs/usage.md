[Docs index](README.md)

# Usage

How to start naviClaude and work with the session list, filters, preview search and restore.

- [Commands](#commands)
- [Title bar and footer](#title-bar-and-footer)
- [Status filters](#status-filters)
- [Preview search](#preview-search)
- [Sections](#sections)
- [Restore after restart](#restore-after-restart)

## Commands

Launch naviClaude from any terminal inside tmux:

```
naviclaude
```

Other commands:

```sh
naviclaude open [-c client] [-t pane] [-popup]   # open over the current window (floating pane or popup)
naviclaude focus <pane-or-session-id>            # show naviClaude with that session selected and focused (what a clicked banner runs)
naviclaude --select <pane-or-session-id>         # start with that session selected and focused (tmux pane id like %12, or a session id)
naviclaude hooks install | status | uninstall [claude|codex|pi|all]   # attention alerts (see Notifications); no action = status, no agent = every agent in use
naviclaude notify test [request|done] [system|terminal]   # fire a sample desktop banner
naviclaude sound request | done                  # preview the alert sounds
naviclaude list [--json]                         # live sessions and their status (see Scripting)
naviclaude wait <target> --until <state>         # block until a session is waiting/working/idle/done/any-attention
naviclaude send <target> <text...> [--wait]      # type a prompt into a session and submit it
naviclaude skill                                 # print the Claude Code skill for the commands above
naviclaude remote [status|check|start|stop|devices|allow|remove] [--link]   # the Remote: is it open, open it, close it
naviclaude analytics [show|on|off]               # the daily usage report: is it on, print the next one, turn it on or off
naviclaude --version                             # or -v
```

More on these: [`open`](installation.md#run-as-a-floating-pane-tmux-38-recommended), [`focus`](notifications.md#clicking-a-banner), [`hooks`, `notify` and `sound`](notifications.md), [`list`, `wait`, `send` and `skill`](scripting.md), [`remote`](remote.md#from-a-script), [`analytics`](analytics.md#see-the-next-report).

## Title bar and footer

The title bar shows live counts (`↻ 1 restoring · ● 2 working · ◎ 1 needs you · ◉ 1 done · ○ 3 idle`, zero counts left out, shortened to bare counts when narrow) and the current tmux session, plus a `filter: done` tag while a status filter is on.

The footer lists the most useful keys for the current mode, dropping the less important ones when narrow, plus the version and `update available` when a newer release exists; `? more` opens the help overlay. While the [remote](remote.md) is reachable from outside, `● tunnel open` stands left of the version, and stays when the hints no longer fit.

Errors and notices briefly replace the hints.

## Status filters

`w`, `d`, `a` and `i` show only the sessions in one status, counted as the title bar counts them: waiting on you, done unseen, working (background subagents, shells, monitors and workflows included) or idle. Pinned sessions are filtered by their status like any other.

- Only matching rows show. Groups without a match and the Closed group are hidden, and matches inside a collapsed group are shown anyway; group headers count the matches.
- The title bar shows `filter: <status>`. The same key again, or `Esc`, shows everything again and keeps the selected session selected.
- The row under the cursor stays listed while you are on it, even after it stops matching (selecting a done session marks it seen). It leaves once you move on.
- `Space` cycles within the filtered rows only.
- Search (`/`) ignores the filter and lists every match; the filter is back when you leave the search. Opening a result the filter would hide, or starting a new session, clears the filter.

## Preview search

`S` opens a one-line query in the preview's header and searches what the preview holds right now: a live pane's screen and tmux history, a closed session's conversation turns, or a group summary. It is smart-case: an all-lower-case query ignores case, one with a capital letter matches exactly.

All matches are highlighted and the current one stands out; the preview scrolls to it and the header shows its position (`3/17`). `Enter` closes the input and keeps the matches: until you press `Esc`, `n` / `N` step to the next / previous match instead of starting a new session, and the footer says so. The search ends when you select another session or focus the pane.

A live agent pane keeps its transcript out of tmux history, so only the text on its screen is searchable; scroll it (`Ctrl+U` / `Ctrl+D`) and the matches follow.

## Sections

Each tmux session group splits its rows into sections, top to bottom. When a group's rows span more than one section, each section is headed by a one-row line (`─ working ─────`):

| Section | Holds |
|---|---|
| pinned | Live sessions you pinned with `p`, whatever their status (marked with a pin) |
| waiting | Sessions waiting on you: a permission prompt or a question |
| done | Sessions that finished while you weren't looking, until you select them |
| working | Sessions working, including background subagents, shells, Monitor watches and Workflow runs |
| idle | Everything else |

A row moves to its section as its status changes. The sort order applies within pinned and working; waiting, done and idle list the most recent first, so a session that just finished lands on top. Dragging reorders a row within the pinned or working section.

Closed sessions sit in a separate Closed group: always last, collapsed until you open it, newest first, and not pinnable or draggable. Pins, pinned tmux sessions and the dragged group order are saved in `~/.config/naviclaude/view-state.json` and kept across restarts.

## Restore after restart

While naviClaude is open it records which conversation runs in which tmux pane, in `naviclaude/live-sessions.json` under your user cache dir (`~/Library/Caches` on macOS), one list per tmux server. The first time you open naviClaude on a new tmux server (after a reboot or `tmux kill-server`), it resumes each recorded session with `claude --resume <id>` (or [the agent's own command](codex-and-pi.md)):

- in the **same pane**, when it is back as a plain shell in the same directory ([tmux-resurrect](https://github.com/tmux-plugins/tmux-resurrect) / continuum restore panes like this);
- otherwise in a **new window** of the same tmux session;
- otherwise in a **recreated tmux session** of the same name.

It waits until the server is at least 15 seconds old and the pane list has stopped changing, so resurrect can finish first; the status bar shows `↻ restoring N sessions…` meanwhile and `restored N sessions` once done.

Resumes are staggered 100ms apart, and a resumed window drops to a login shell if `claude` exits instead of closing.

Each resumed session shows `↻ restoring` until Claude reports its own status (at most a minute), instead of a guess made from its loading screen; a prompt Claude itself reports always shows.

It never resumes anything on the server it recorded on, skips sessions that are already running, only types into a pane that is still an idle shell, lets one naviClaude restore at a time, and does not move your cursor or switch windows.

Set `restore_sessions: false` to turn it off.

Limitations, by design (no hooks or daemon are involved):

- The list is only as fresh as the last time naviClaude was open. A session started after that is not restored, and a pane whose conversation changed since (`/clear`, `/resume`) comes back with the earlier one.
- A session you quit while naviClaude was closed is still on the list, so it comes back after a restart. Quitting while naviClaude is open drops it from the list about 10 seconds later (the delay keeps a reboot, which kills agents before naviClaude, from emptying the list).
