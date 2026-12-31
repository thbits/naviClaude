[Docs index](README.md)

# Configuration

The config file, every option with its default, and the built-in themes.

- [Config file](#config-file)
- [Example](#example)
- [Options](#options)
- [Themes](#themes)
  - [Follow the OS appearance](#follow-the-os-appearance)

## Config file

Config file location: `~/.config/naviclaude/config.yaml`

naviClaude creates this file when you save a theme, drag to reorder, resize the session list or toggle row numbers.

It writes only the settings that changed, in place, so your comments, key order and keys it does not know survive, and it never overwrites a file that fails to parse (the status bar says so instead).

All fields are optional -- missing fields use defaults, and so do zero, negative or invalid values (except `collapse_after_hours: 0`, which disables auto-collapse).

A key naviClaude does not recognise (a typo such as `keys.detial`) is ignored but reported in the status bar on startup, and so is an `enabled` or `default_harness` value it does not know.

## Example

```yaml
keys:
  quit: "q"
  search: "/"
  focus: "enter"
  jump: "f"
  new_session: "n"
  new_tmux_session: "N"
  kill_session: "K"
  rename_session: "r"
  detail: "D"
  stats: "s"
  toggle_changed: "F"
  move_window: "m"
  pin_session: "p"
  copy_name: "y"
  toggle_line_numbers: "#"
  next_attention: "space"
  filter_waiting: "w"
  filter_done: "d"
  filter_working: "a"
  filter_idle: "i"
  preview_search: "S"
  usage: "U"
  remote: "R"
  help: "?"

sidebar_width: 30
refresh_interval: "200ms"
closed_session_hours: 8
group_sort_order: "name"
session_sort_order: "name"
line_numbers: "off"
line_numbers_auto_hide: "off"
popup_width: 85
popup_height: 85
resume_in_current_session: true
process_names: ["claude"]
collapse_after_hours: 8
active_window_secs: 5
cpu_active_threshold: 5
theme: "tokyo-night"
theme_auto: false
theme_light: "catppuccin-latte"
# theme_dark: "tokyo-night"   # empty uses theme
claude_command: "claude"
default_harness: "claude"
harnesses:
  codex: {enabled: auto, command: "codex", process_names: ["codex"]}
  pi: {enabled: auto, command: "pi", process_names: ["pi"]}
window_name: "{project}"
check_for_updates: true
analytics: true
tips: true
usage_line: true
usage_extra: true
title_tmux_session: true
focus_last_session: true
remember_group_state: true
restore_sessions: true
multi_instance: "merge"
multi_instance_winner: "latest"
# editor: "cursor"   # falls back to $EDITOR, then vi
# new_session_dir: "~/projects"
```

The `notifications:` block is described in [Notifications](notifications.md#customize-sounds-markers-and-banners).

## Options

| Option | Default | Description |
|---|---|---|
| `sidebar_width` | `30` | Width of the session list panel, in percent of the terminal width (also set by dragging its border) |
| `refresh_interval` | `200ms` | How often to refresh session data (under `50ms` falls back to the default) |
| `closed_session_hours` | `8` | Show closed sessions from the last N hours |
| `group_sort_order` | `name` | Sort tmux session groups: `name` (alphabetical), `activity`, or `manual` (the order you dragged them into; groups never dragged come last). Pinned tmux sessions come first, then groups holding a pinned session, then groups with a session waiting on you or done unseen |
| `session_sort_order` | `name` | Sort sessions within groups: `name` (alphabetical), `activity` (working sessions keep their slot, newest to start working on top, so they don't swap places as each writes), or `manual` (tmux window order, which dragging changes). The order applies within the pinned and working sections of a group; waiting, done and idle always list the most recent first (see [Sections](usage.md#sections)) |
| `line_numbers` | `off` | Number the sessions in the list, left of each status icon in the row's indent, so nothing shifts (the selected row keeps its bar instead): `absolute` (session 1, 2, 3...) or `relative` (the sessions between it and the selected row, which is the count to type before `j` / `k`). Group headers are not numbered, and counts skip them. The numbers are faint; while you type a count, the ones it starts (`1` lights `1`, `10`, `11`...) turn amber, `Backspace` drops the last digit and `Esc` cancels it. With `off`, typing a count still shows relative numbers until the motion runs. `#` toggles them, turning on the last mode used (`relative` if none) |
| `line_numbers_auto_hide` | `off` | Make `#` a temporary show instead of a saved toggle: `move` hides the numbers again after any cursor move, `jump` only after a counted move (`5j`, `7G`). `off` keeps `#` as a toggle saved to the config |
| `popup_width` | `85` | Width of the `naviclaude open` floating pane or popup (percentage of the window, up to 100) |
| `popup_height` | `85` | Height of the `naviclaude open` floating pane or popup (percentage of the window, up to 100) |
| `resume_in_current_session` | `true` | Resume sessions in the current tmux pane |
| `process_names` | `["claude"]` | Process names to detect as Claude sessions |
| `collapse_after_hours` | `8` | Auto-collapse groups idle longer than N hours (0 to disable) |
| `active_window_secs` | `5` | Seconds after last transcript write to keep a session "working" (fallback signal) |
| `cpu_active_threshold` | `5` | Process-subtree CPU% above which a session counts as "working" |
| `theme` | `tokyo-night` | Color theme name |
| `theme_auto` | `false` | Follow the OS light / dark appearance, switching between `theme_light` and `theme_dark` live (see [Themes](#themes)) |
| `theme_light` | `catppuccin-latte` | Theme while the OS is light (`theme_auto` only) |
| `theme_dark` | empty | Theme while the OS is dark (`theme_auto` only); empty uses `theme` |
| `claude_command` | `claude` | Command to start new Claude sessions (sent via send-keys, supports aliases). Resume and restore always run `claude --resume <id>` |
| `default_harness` | `claude` | Agent a new session starts with when the selection does not decide it: `claude`, `codex` or `pi`. Upper or lower case does not matter. An agent that is unknown or not enabled falls back to `claude` |
| `harnesses.codex`, `harnesses.pi` | see above | The agents besides Claude Code. `enabled`: `auto` (its state directory, `$CODEX_HOME` or `~/.codex`, `$PI_CODING_AGENT_DIR` or `~/.pi/agent`, or its command exists), `true` or `false` (`yes` / `no` and `on` / `off` work too, in any case; anything else counts as `auto`). With `false` the agent's sessions are not listed and its installed hooks do nothing. `command` starts a new session; `process_names` are the process names that mark a pane as running it. Claude keeps `claude_command` and `process_names` |
| `window_name` | `{project}` | tmux window name for sessions naviClaude creates or resumes; `{project}` (directory name) and `{harness}` (`claude`, `codex`, `pi`) expand, e.g. `"{harness}: {project}"`. The name is locked (`allow-rename off`) so your shell's title escapes cannot turn it into `cd` |
| `check_for_updates` | `true` | Check GitHub on startup for a newer release and show "update available" in the status bar (cached for 6 hours; release builds only) |
| `analytics` | `true` | Send a small usage report once a day, with no ID (see [Usage analytics](analytics.md)). `false` turns it off, and so does the environment variable `DO_NOT_TRACK=1` |
| `tips` | `true` | On some launches, at most once an hour, show a dim tip in the bottom bar for a few seconds. Any key or click dismisses it. `false` turns tips off |
| `usage_line` | `true` | Show how much of each account's plan is used, in the title bar (see [Features](features.md#preview-and-details)). `false` hides it and stops the background refreshes; the `U` popup still works |
| `usage_extra` | `true` | Include paid extra usage (`extra $80/$100`) there once 75% of its limit is used. `false` leaves it to the `U` popup |
| `title_tmux_session` | `true` | Name the tmux session naviClaude runs in, at the right of the title bar. `false` hides it |
| `focus_last_session` | `true` | On startup, re-focus the session you last had selected; if it no longer exists, the list starts on its first session |
| `remember_group_state` | `true` | On startup, restore the open/closed state of groups you manually toggled |
| `restore_sessions` | `true` | After a reboot or tmux restart, resume the sessions that were running, back in their panes (see [Restore after restart](usage.md#restore-after-restart)) |
| `multi_instance` | `merge` | What happens to pins, the dragged group order and open / closed groups when two naviClaudes are open and both change them: `merge` keeps the changes of both, `replace` keeps one side's version whole. Closing one that changed nothing never overwrites the other |
| `multi_instance_winner` | `latest` | Whose change stays when the two clash (both dragged the groups or, with `replace`, both changed anything): `latest`, or `first` to keep what was saved first. With `first`, the later naviClaude shows the kept version and says so; make the change again to apply it on top |
| `editor` | `$EDITOR`, else `vi` | Editor for opening changed files from the changed-files sidebar; may include flags. GUI editors (`cursor`, `code`, `zed`, ...) open in their own window; terminal editors (`vim`, `nvim`, `nano`, ...) take over the TUI and return on exit |
| `new_session_dir` | `~` | Directory the picker starts in for new tmux sessions created with `N` |

The keys under `keys:` are listed in [Keys and mouse](keys-and-mouse.md#key-bindings).

## Themes

Available built-in themes:

- `catppuccin-latte`
- `catppuccin-mocha`
- `dracula`
- `gruvbox`
- `kanagawa`
- `nord`
- `one-dark`
- `rose-pine`
- `rose-pine-dawn`
- `solarized-dark`
- `tokyo-night` (default)

`catppuccin-latte` and `rose-pine-dawn` are light themes. A theme can be named by its key or by the name the picker shows (`Catppuccin Latte`).

Press `T` to open the theme picker with live color swatches. Selected themes are saved to the config file.

### Follow the OS appearance

With `theme_auto: true` naviClaude uses `theme_light` while the OS is in light mode and `theme_dark` (or `theme`, when that is empty) while it is dark:

```yaml
theme_auto: true
theme_light: "catppuccin-latte"
theme_dark: "tokyo-night"
```

- On macOS it reads the system appearance (`defaults read -g AppleInterfaceStyle`) at startup and again every 5 seconds, and switches the theme live.
- Elsewhere it asks the terminal once at startup whether its background is dark, and does not follow later changes. Inside tmux that query usually cannot be answered and counts as dark.
- With `theme_auto` on, `Enter` in the theme picker saves the theme to `theme_light` or `theme_dark`, whichever matches the current appearance, and the footer says which.
