[Docs index](README.md)

# Installation

What naviClaude needs, how to install it, and how to open it over your current tmux window.

- [Requirements](#requirements)
- [Homebrew](#homebrew)
- [Manual](#manual)
- [Run as a floating pane (tmux 3.8+, recommended)](#run-as-a-floating-pane-tmux-38-recommended)
- [Run as a tmux popup](#run-as-a-tmux-popup)

## Requirements

- [tmux](https://github.com/tmux/tmux/wiki) 3.2 or newer -- naviClaude must be run inside a tmux session (`brew install tmux`). **tmux 3.8+ is recommended**: 3.7.x redraws popup borders on every status line or pane title redraw, so a popup blinks while Claude works, and 3.8 adds the floating panes naviClaude opens in (see [below](#run-as-a-floating-pane-tmux-38-recommended))
- [Claude Code CLI](https://docs.anthropic.com/en/docs/claude-code) (`claude`)
- Optional: [Codex CLI](https://github.com/openai/codex) (`codex`, tested with 0.180.0) and [Pi](https://github.com/earendil-works/pi) (`pi`, tested with 1.11.0). Each is picked up when its state directory or command exists (see `harnesses` under [Configuration](configuration.md#options)). Reopen the dashboard after installing one: a running dashboard does not pick it up
- For a manual install, [Go](https://go.dev/dl/) 1.26 or newer
- Alert sounds play only on macOS (via `afplay`); the window markers work everywhere
- Optional, for clickable desktop banners on macOS: [terminal-notifier](https://github.com/julienXX/terminal-notifier) (`brew install terminal-notifier`; the Homebrew formula installs it for you, see [Notifications](notifications.md))

## Homebrew

```
brew install thbits/tap/naviclaude
```

## Manual

```
git clone https://github.com/thbits/naviClaude.git
cd naviClaude
make install
```

This installs the binary to `~/.local/bin/naviclaude`. Set a custom prefix with `PREFIX=/usr/local make install`.

## Run as a floating pane (tmux 3.8+, recommended)

`naviclaude open` opens the dashboard over the current window: a **modal floating pane** on tmux 3.8 and newer, a `display-popup` on older tmux, so one binding works on every version. Add this to `~/.config/tmux/tmux.conf` to open it with `<prefix> g`:

```tmux
bind g run-shell -b 'naviclaude open -c "#{client_name}" -t "#{pane_id}"'
```

- `-b` runs the launcher in the background; `-c` / `-t` tell it which client and pane the key was pressed in (a `run-shell` job has neither of its own).
- `run-shell` uses the tmux server's `PATH`. If `naviclaude` is not on it, use the full path, e.g. `~/.local/bin/naviclaude open ...`.
- The pane is centered and sized by `popup_width` / `popup_height` (default 85% x 85% of the window).
- Pressing `<prefix> g` again while it is open does nothing. If the window already has some other modal pane, the launcher says so in the status line instead.
- Quit with `q`; jumping to a session (`f`) switches to it and closes naviClaude.
- Clicks outside the floating pane are ignored rather than closing it, `Esc` stays a naviClaude key, and the tmux prefix still works while it is open.
- Mouse support (click, wheel, menus) needs `set -g mouse on`.
- `naviclaude open -popup` forces the `display-popup` behaviour on tmux 3.8 too.

## Run as a tmux popup

`naviclaude open` already falls back to a popup on tmux 3.7 and older, so the binding above works as is. If you prefer a plain popup binding:

```tmux
bind g display-popup -E -w 85% -h 85% -x C -y C "naviclaude"
```

This binding sets its own size; `popup_width` / `popup_height` only apply to `naviclaude open`.

tmux 3.8 gives popups a grey theme by default; naviClaude resets its own popup to your terminal's colours (when a single client is attached to the session), so no tmux.conf change is needed.

You can also just run `naviclaude` in any tmux window or pane.
