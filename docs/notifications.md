[Docs index](README.md)

# Notifications

Sounds, tmux window markers and desktop banners for when Claude needs you or finishes.

- [Set up the hooks](#set-up-the-hooks)
- [What each event does](#what-each-event-does)
- [When alerts fire](#when-alerts-fire)
- [Desktop banners](#desktop-banners)
- [Clicking a banner](#clicking-a-banner)
  - [How it finds naviClaude](#how-it-finds-naviclaude)
- [Customize sounds, markers and banners](#customize-sounds-markers-and-banners)
- [Window markers](#window-markers)

## Set up the hooks

naviClaude can ring a bell and mark the tmux window when a session needs you. It works through each agent's own hooks, so it fires whether or not the dashboard is open:

```sh
naviclaude hooks install    # Claude: adds async hooks to ~/.claude/settings.json, or $CLAUDE_CONFIG_DIR (backup: settings.json.bak in the naviclaude cache dir)
naviclaude hooks status     # exits 1 when the hooks are outdated, not approved yet (Codex) or their binary is gone
naviclaude hooks uninstall
naviclaude hooks install codex   # one agent: claude, codex or pi
```

Without an agent name each command covers every agent in use (Claude always, Codex and Pi when they are found or enabled), so on a Claude-only machine it does what it always did. `status` and `uninstall` also cover an agent that is disabled or gone but still has naviClaude's hooks. `install all` skips an agent that is not found or is disabled, and says so; name the agent to install its hooks anyway. Codex and Pi have their own steps: see [Codex and Pi](codex-and-pi.md).

Restart running Claude sessions afterwards; hooks are read at session start.

The hooks call this binary by absolute path. Under Homebrew, `install` stores the stable `/opt/homebrew/bin/naviclaude` symlink rather than the versioned `Cellar` path, so `brew upgrade` keeps them working; re-run `install` if you move the binary.

Each entry carries a version stamp (`# naviclaude-hook v2`); `hooks status` reports whether the hooks are current, outdated (older stamp, different events, or a `Cellar` path), broken (binary missing or not executable) or not installed, and prints the fix: `naviclaude hooks install`.

## What each event does

| Event | What happens |
|---|---|
| Permission prompt, question (`AskUserQuestion`), plan approval, MCP input | **request** sound, a yellow bell `` is appended to the window name -- the marker clears as soon as Claude stops waiting (answered, Esc, ...) or you switch to the pane |
| Turn finished with no background tasks left, or failed, in a pane you are not looking at | **done** sound, a green check `` is appended until you visit it or send the next prompt |
| Turn finished while you are looking at it | nothing (unless `done_sound_when_focused`) |
| Prompt submitted | a blue spinner `` is appended while Claude works, even in the pane you are looking at; the bell and check take precedence over it |
| Session ended | its pane's marker is cleared |

## When alerts fire

Hooks are only triggers: before ringing, naviClaude confirms the state with Claude's own status file (`~/.claude/sessions/<pid>.json`), so prompts that auto mode approves instantly stay silent and the marker never sticks.

Sounds respect a global cooldown so several sessions finishing together ring once.

Outside tmux, or with `notifications.enabled: false`, the hooks do nothing.

Sounds are macOS-only (`afplay`); elsewhere the markers still work.

## Desktop banners

With `notifications.desktop` set, the same request and done events also post a desktop banner.

Its title is the session's name (your rename, else Claude's title, else the project), its subtitle the project and branch (`naviClaude ⎇ main`), and its text says what happened: the start of Claude's reply when a turn finishes, `Approve Bash: go test ./...` for a permission prompt, the question Claude asks, `Plan ready: …`, or `Failed: …` with the error.

There is no banner while you are looking at the pane (a session you last messaged from the [web page](remote.md) counts as not looked at until you use the terminal again, and has neither banner nor sound here when a phone is notified instead), and the sound cooldown does not apply: banners for the same pane replace each other instead.

"Looking at" needs `set -g focus-events on` in `tmux.conf` to notice you switched to another app; without it, the active pane of an attached session never gets a banner.

- `system` (the default on macOS; `off` elsewhere): uses [terminal-notifier](https://github.com/julienXX/terminal-notifier), which the Homebrew formula installs with naviClaude, so clicking a banner brings your terminal forward and takes you to the session (see [Clicking a banner](#clicking-a-banner)).
  - Without it (a manual install), or when macOS denies it notification permission, the banner goes through your terminal's OSC 9 support when it has one (iTerm2, Ghostty, WezTerm, kitty; inside tmux this needs `allow-passthrough on`), else through `osascript`, whose banners only open Script Editor when clicked; either way a click does not select the session.
  - macOS decides how long a banner stays: set System Settings > Notifications > terminal-notifier to Alerts to keep them until you dismiss them.
  - On Linux it uses `notify-send`.
- `terminal`: sends an OSC 9 notification through tmux to the terminal of each attached client, for iTerm2, Ghostty, WezTerm, kitty and other terminals that support OSC 9. tmux drops it unless passthrough is on: add `set -g allow-passthrough on` to `tmux.conf`.
- `off`: no banners.

Try it with `naviclaude notify test` (optionally `done`, `system` or `terminal`). macOS may first ask you to allow notifications for terminal-notifier or Script Editor.

## Clicking a banner

Clicking a banner (terminal-notifier only) brings your terminal forward and shows naviClaude (the running dashboard, or a new one) with that session selected and focused, so you can type your answer straight away; it leaves passthrough on another session or a search to do so.

With `notifications.click: pane` it jumps straight to the session's pane instead.

`naviclaude notify test` takes the same path, targeting the pane you run it in.

### How it finds naviClaude

A running dashboard marks its own pane and watches it for a request, so the click selects the session in the dashboard already open (preferring one in the session you are looking at) and switches to it, floating pane included.

With none running, the click opens a new one over your current window, as `naviclaude open` does.

`naviclaude focus <pane-or-session-id> [-c client] [-S socket]` is that command: the client defaults to the most recently active one, and the socket to `$TMUX`, since a click runs without either.

A session that is not listed yet is retried for a few seconds, then ignored.

## Customize sounds, markers and banners

The default sounds are herdr's (Apache-2.0). Preview them with `naviclaude sound request` / `naviclaude sound done`. To customize:

```yaml
notifications:
  enabled: true
  request_sound: ""                # "" = built-in, a file path (mp3/aiff/wav), or "none"
  done_sound: "/System/Library/Sounds/Glass.aiff"
  done_sound_when_focused: false
  volume: 1                        # above 0, up to 1; set the sounds to "none" to mute
  cooldown: "2s"
  window_marker: true              # false disables all three markers
  waiting_marker: "#[fg=yellow,bold]#[nobold]"   # nf-fa-bell; any text, tmux #[...] styles allowed
  done_marker: "#[fg=green,bold]#[nobold]"      # nf-fa-check
  busy_marker: "#[fg=blue,bold]#[nobold]"       # nf-fa-spinner; "none" hides it
  desktop: system                  # off | system | terminal (default system on macOS, off elsewhere)
  click: naviclaude                # naviclaude | pane: what clicking a banner opens (default naviclaude)
```

## Window markers

The markers need a [Nerd Font](https://www.nerdfonts.com/); swap in plain text such as `!` / `+` if you do not use one.

The marker is a suffix, so your `window-status-format` colors after `#W` stay intact; the original name and its `automatic-rename` setting are restored when it clears. If you rename the window while it is marked, your new name is kept.

To debug, create `naviclaude/hook.log` under your user cache dir (`~/Library/Caches` on macOS, `~/.cache` on Linux) and watch it.
