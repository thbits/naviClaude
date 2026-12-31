# naviClaude

TUI for managing Claude Code, [Codex CLI](https://github.com/openai/codex) and [Pi](https://github.com/earendil-works/pi) sessions across tmux sessions.

Like [cmux](https://github.com/manaflow-ai/cmux) or [herdr](https://github.com/herdrdev/herdr), but "bring your own tmux" --
it layers on top of your existing tmux setup instead of replacing it.

[Website](https://naviclaude.nullflix.uk/) · [Documentation](docs/README.md)

![naviClaude](assets/naviclaude.png)

## Features

- **One list of every session** -- active and recently closed Claude Code, Codex and Pi sessions, grouped by tmux session
- **Status at a glance** -- working, waiting on you, done or idle, with what the agent is doing right now
- **Attention first** -- sessions that need you sort to the top, and `Space` jumps to the next one
- **Live preview and passthrough** -- watch a session, search its text, or type into it without leaving the TUI
- **Session management** -- create, rename, move, kill and resume sessions, by keyboard or mouse
- **Account usage** -- how much of your Claude and Codex plan is used against the time that has passed, in the title bar; `U` shows every limit
- **Changed files** -- see what the selected session edited and open any file in your editor
- **Alerts** -- a sound, a tmux window marker and an optional desktop banner, even while naviClaude is closed
- **Restore after restart** -- after a reboot or tmux restart, the first launch resumes the sessions that were running
- **Scripting** -- list, wait on and prompt sessions from scripts or other agent sessions
- **Remote** -- `R` shows a QR code that opens the same sessions on your phone, through a tunnel you can stop at any time
- **Usage report** -- once a day, which parts are used, with no ID ([what it sends](docs/analytics.md)); on by default, `naviclaude analytics off` turns it off

The full list is in [Features](docs/features.md).

## Requirements

- [tmux](https://github.com/tmux/tmux/wiki) 3.2 or newer; 3.8+ is recommended
- [Claude Code CLI](https://docs.anthropic.com/en/docs/claude-code) (`claude`)
- Optional: [Codex CLI](https://github.com/openai/codex) (`codex`) and [Pi](https://github.com/earendil-works/pi) (`pi`)
- [Go](https://go.dev/dl/) 1.26 or newer, only for a manual install

A [Nerd Font](https://www.nerdfonts.com/) in your terminal is needed for the icons and window markers; the markers can be
[changed to plain text](docs/notifications.md#window-markers). Alert sounds play only on macOS.

## Installation

With Homebrew:

```sh
brew install thbits/tap/naviclaude
```

Or from source, which installs to `~/.local/bin/naviclaude`:

```sh
git clone https://github.com/thbits/naviClaude.git
cd naviClaude
make install
```

Then add this to `~/.config/tmux/tmux.conf` to open naviClaude over the current window with `<prefix> g`:

```tmux
bind g run-shell -b 'naviclaude open -c "#{client_name}" -t "#{pane_id}"'
```

Reload the config with `tmux source-file ~/.config/tmux/tmux.conf`.

It opens a floating pane on tmux 3.8 and newer, and a popup on older versions. If `naviclaude` is not on the tmux
server's `PATH`, use its full path in the binding. See [Installation](docs/installation.md) for the details.

## Quick start

1. Inside tmux, press `<prefix> g`, or run `naviclaude` in any window or pane.
2. Move to a session with `j` / `k`; its live pane shows in the preview.
3. Press `Enter` to type into it, and `Ctrl+]` to return to the list.
4. Press `f` to jump to its tmux pane, or `n` to start a new session.
5. Press `?` for all the keys.

For mouse support, set `set -g mouse on` in your tmux config.

### Keys

| Key | Action |
|---|---|
| `j` / `k` | Move through the sessions |
| `Space` | Jump to the next session that needs you |
| `Enter` | Type into an active session, or resume a closed one |
| `Ctrl+]` | Leave the session and return to the list |
| `f` | Jump to the session's pane |
| `/` | Search sessions |
| `w` / `d` / `a` / `i` | Show only waiting / done / working / idle sessions |
| `n` | New session |
| `F` | Changed files |
| `U` | Account usage, and logging in |
| `R` | Remote: naviClaude on your phone (QR code; `x` there stops the tunnel) |
| `K` | Kill the session (asks first) |
| `?` | Help |
| `q` | Quit |

Most keys can be rebound. See [Keys and mouse](docs/keys-and-mouse.md) for the rest.

## Alerts

Alerts work through each agent's own hooks, so they fire whether or not naviClaude is open:

```sh
naviclaude hooks install
```

Restart running Claude sessions afterwards; hooks are read at session start. Codex also asks you to approve
them; see [Codex and Pi](docs/codex-and-pi.md). Sounds, markers and banners are covered in
[Notifications](docs/notifications.md).

## Scripting

```sh
naviclaude list
naviclaude wait %185 --until idle --timeout 30m
naviclaude send %185 --wait -- "run the tests and fix what fails"
```

`%185` is a tmux pane id, shown by `list`. See [Scripting](docs/scripting.md) for targets, exit codes and the Claude Code skill.

## Documentation

| Page | Covers |
|---|---|
| [Installation](docs/installation.md) | Requirements, Homebrew, manual install, floating pane and popup |
| [Features](docs/features.md) | Everything naviClaude does, in full |
| [Usage](docs/usage.md) | Commands, status filters, preview search, sections, restore after restart |
| [Keys and mouse](docs/keys-and-mouse.md) | All key bindings, mouse actions and context menus |
| [Configuration](docs/configuration.md) | The config file, every option, themes |
| [Notifications](docs/notifications.md) | Hooks, sounds, window markers, desktop banners |
| [Codex and Pi](docs/codex-and-pi.md) | What each agent needs, their hooks, and what is left out |
| [Scripting](docs/scripting.md) | `list`, `wait`, `send` and the Claude Code skill |
| [Remote](docs/remote.md) | The QR code, what the tunnel exposes, how it is protected, how to stop it |
| [Usage analytics](docs/analytics.md) | The daily usage report, every name it can hold, what is never sent, how to turn it off |

## License

[MIT](LICENSE)
