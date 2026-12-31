[Docs index](README.md)

# Usage analytics

Once a day naviClaude can send a small report on which parts of it are used. It is on by default, has no ID in it, and is easy to [turn off](#turn-it-off).

- [Why](#why)
- [The box that asks](#the-box-that-asks)
- [The report](#the-report)
  - [Features](#features)
  - [Settings](#settings)
  - [Errors](#errors)
- [What is never sent](#what-is-never-sent)
- [When it is sent](#when-it-is-sent)
- [See the next report](#see-the-next-report)
- [Turn it off](#turn-it-off)
- [Where it goes](#where-it-goes)
- [What is kept on your computer](#what-is-kept-on-your-computer)
- [Limits](#limits)

## Why

Without it, nothing shows how many people use naviClaude, which parts they use or what breaks. The reports help to decide what to work on next.

## The box that asks

The first time you open a version that has this, a box says what is sent, and names this page for the full list. Nothing is counted before you answer it, and nothing is sent on the day you do (days here are UTC days).

| Key | Answer |
|---|---|
| `Enter` | Keep it on |
| `x` | Turn it off |
| `Esc` | Not now: nothing is counted, and the box is back at the next launch |

Keys and clicks do nothing for the box's first second, so that one meant for the list does not answer it (`Ctrl+C` still quits). When an alert opened the dashboard on a session, the box waits for the next launch. It does not appear while analytics is off, and it comes back when a no is lost (see [Turn it off](#turn-it-off)).

## The report

This is all of it, laid out here for reading:

```json
{
  "version": "0.12.0",
  "os": "darwin",
  "arch": "arm64",
  "tmux": "3.8",
  "agents": ["claude", "codex"],
  "sessions": "6-10",
  "first_month": "2027-01",
  "new_week": true,
  "new_month": false,
  "features": {"remote": "1", "search": "2-5"},
  "settings": ["theme", "line_numbers"],
  "errors": {"session_scan": "1"}
}
```

| Field | Example | What it is |
|---|---|---|
| `version` | `0.12.0` | The naviClaude version |
| `os`, `arch` | `darwin`, `arm64` | The system and processor type naviClaude was built for |
| `tmux` | `3.8` | The tmux version, or `other` when it is not a plain version number |
| `agents` | `claude`, `codex` | The agents that had a live session: `claude`, `codex`, `pi` |
| `sessions` | `6-10` | The most live sessions at once: `0`, `1`, `2-5`, `6-10`, `11-20` or `21+` |
| `first_month` | `2027-01` | The month you started: when the box was first answered |
| `new_week`, `new_month` | `true`, `false` | Whether this is the first report of the week (from Monday) or month |
| `features` | `search: 2-5` | What you used, and how often |
| `settings` | `theme` | The settings that differ from the default: the name, never the value |
| `errors` | `session_scan: 1` | The kinds of errors you saw, and how often: never the text |

Agents, sessions, features and errors cover the time since the last report; agents and sessions are only seen while a dashboard is open. How often is sent as `1`, `2-5` or `6+`, not as the exact number.

`new_week`, `new_month` and `first_month` take the place of an ID: they are enough to count the people who use naviClaude in a week or month, and how many come back.

Every name comes from the fixed lists below, so nothing you typed can get in.

### Features

A feature counts the same by key, mouse or menu.

| Name | What was used |
|---|---|
| `open` | Focusing a live session, to type into it from the dashboard |
| `resume` | Resuming a closed session |
| `fork` | **Fork & Resume** on a closed session |
| `jump` | Going to a session's own tmux pane |
| `search` | The session search |
| `preview_search` | The search inside the preview |
| `next_attention` | Going to the next session that needs you |
| `filter` | A status filter: waiting, done, working or idle |
| `history` | The mouse's Back and Forward buttons |
| `help` | The help overlay |
| `detail` | The detail popup of a session |
| `stats` | The statistics popup |
| `usage` | The account usage popup |
| `changed_files` | The changed-files sidebar |
| `open_editor` | Opening a changed file, or a session's folder, in the editor |
| `open_folder` | Opening a session's folder in Finder or the file manager |
| `new_session` | Starting a session |
| `new_tmux_session` | Starting a session in a new tmux session |
| `kill` | Killing a session |
| `rename` | Renaming a session or tmux session |
| `pin` | Pinning or unpinning a session or tmux session |
| `move` | Moving a session's window, by dragging it or with **Move to tmux session…** |
| `reorder_groups` | Dragging a tmux session to another place in the list |
| `mark_unread` | **Set as unread** |
| `copy_name` | Copying a session's name |
| `copy_other` | Copying a session's ID, path, branch or resume command |
| `copy_preview` | Copying text by dragging over the preview |
| `paste` | Pasting with a right-click on the preview |
| `theme` | The theme picker |
| `line_numbers` | Turning row numbers on or off with their key |
| `restore` | Sessions brought back after a restart, which naviClaude does by itself |
| `remote` | The popup with the QR code |
| `phone` | The [remote](remote.md) page. Counts once a day, when a signed-in device uses it, and again if its web server was restarted |
| `cli_list`, `cli_wait`, `cli_send` | The commands `naviclaude list`, `wait` and `send` |

Hooks are not counted.

### Settings

These are the options of the config file, as [Configuration](configuration.md#options) explains them. `keys`, `harnesses` and `notifications` are blocks: each is one name, whatever changed inside it.

- **List:** `sidebar_width`, `group_sort_order`, `session_sort_order`, `line_numbers`, `line_numbers_auto_hide`, `closed_session_hours`, `collapse_after_hours`, `focus_last_session`, `remember_group_state`
- **Look:** `theme`, `theme_auto`, `theme_light`, `theme_dark`, `popup_width`, `popup_height`, `title_tmux_session`, `usage_line`, `usage_extra`, `tips`
- **Agents and sessions:** `claude_command`, `process_names`, `default_harness`, `harnesses`, `window_name`, `new_session_dir`, `resume_in_current_session`, `restore_sessions`, `active_window_secs`, `cpu_active_threshold`
- **Other:** `keys`, `editor`, `notifications`, `refresh_interval`, `check_for_updates`, `multi_instance`, `multi_instance_winner`

### Errors

| Name | What failed |
|---|---|
| `config` | An option or value in the config file that naviClaude does not know |
| `keys` | Two actions on the same key |
| `config_write` | Saving a setting to the config file |
| `session_scan` | Looking for sessions |
| `stats` | Working out the statistics |
| `editor` | Opening something in the editor, or a folder |
| `new_session`, `new_tmux_session` | Starting a session, or one in a new tmux session |
| `resume` | Resuming or forking a session, or copying its resume command |
| `kill` | Killing a session |
| `move` | Moving a session's window |
| `restore` | Bringing sessions back after a restart |
| `remote` | Opening the remote, or keeping it open |
| `usage_login` | Logging in to an agent from the usage popup |
| `copy`, `paste` | Using the clipboard |
| `other` | Renaming a session or tmux session |

## What is never sent

Prompts, transcripts, the names of sessions, projects or hosts, paths, commands, the values of settings, the text of errors, and an ID of any kind: not of you, your computer or this install.

## When it is sent

- One report per UTC day of use, on the first key, click or scroll of the day. Only one that seems to have failed is sent again. It can also go out at startup, when you used naviClaude on an earlier day and no report has covered that yet.
- A dashboard that is open but not used sends nothing.
- The phone page and the commands `list`, `wait` and `send` add to the counts but never send. Their counts go with the dashboard's next report.
- It is sent in the background, and given up after 3 seconds. You are not told when it fails. The counts stay, and it is tried again an hour later at the earliest.
- The day is marked as reported before the report leaves, so that two dashboards, or one that is closed at that very moment, do not report a day twice. A report cut off that way may be lost; its counts go with a later one. When a report arrives but the relay's answer does not, it counts as failed and is sent again.
- Development builds never send, and that includes one you built from source with `make install`. Nothing is sent either while the environment variable `CI` is set to anything but `0`, `false` or nothing.

## See the next report

```sh
naviclaude analytics         # whether it is on, and if not, why
naviclaude analytics show    # the next report, as it stands now
```

Before the box is answered there is nothing to show, so `show` names this page instead.

`show` reads what is saved. What an open dashboard has counted but not saved yet is missing; it saves within seconds, and when you quit.

## Turn it off

Any one of these is enough:

- `x` in the box, or `naviclaude analytics off` at any time. Both write `analytics: false` to the config file.
- `analytics: false` in `~/.config/naviclaude/config.yaml`, set by hand.
- The environment variable `DO_NOT_TRACK`, set to anything but `0`, `false` or nothing. It works only for a naviClaude started after it was set.

**With a tmux key:** a `DO_NOT_TRACK` that is only exported in your shell's config, such as `~/.zshrc`, may not reach a naviClaude opened by a tmux key. That one gets the environment of the tmux server, which was set when the server started. Add this to `~/.config/tmux/tmux.conf`, and reload it with `tmux source-file ~/.config/tmux/tmux.conf`:

```tmux
set-environment -g DO_NOT_TRACK 1
```

A dashboard that is already open sends nothing more once the config says `false` or the command has run. It does not notice `DO_NOT_TRACK`: close it and open it again.

Turning it off also deletes the counts kept so far: at once with the command or the box, otherwise the next time a dashboard opens or saves its counts.

**When the config loses its no:** if the file is deleted or replaced, or the line is removed or changed to `true`, the box asks again at the next launch. Nothing is counted or sent until you answer it. A `false` set by hand has this effect once a dashboard has opened or saved its counts with it.

`naviclaude analytics on` turns it on again, and is a yes to the box.

`off` works even when the config file cannot be saved, because it is read-only for example. The choice is then kept in `analytics.json` (see [below](#what-is-kept-on-your-computer)). When that cannot be saved either, naviClaude says so, and `DO_NOT_TRACK` is the way left. A config file that cannot be read counts as off, since it may say so.

## Where it goes

1. naviClaude sends the report to `https://stats.nullflix.uk/v1/report`. Besides the report, the request names only the program and its version.
2. A small relay there, a Cloudflare Worker, drops every field, name and value it does not know. Its code is in the repository, in [relay/](../relay/README.md).
3. The relay passes the rest to [PostHog](https://posthog.com/) in the EU, which draws the charts and keeps the data for 1 year.

Cloudflare sees the address your connection comes from, as with any website. The relay does not read it, log it or pass it on.

PostHog gets a report as several events: one for the report itself, and one for each agent, feature, setting and error, all with the version and system. It asks for an ID with every event, so the relay makes up a new one for each report. No ID links one report to the next.

## What is kept on your computer

`~/.config/naviclaude/analytics.json` holds the counts since the last report, as exact numbers, when the box was answered (not while the config says no), the first month, the days of the last use and the last report, and when sending last failed. There is no ID in it. Two empty files next to it, `analytics.json.lock` and `analytics.json.send`, keep two naviClaudes from saving or sending at the same time.

You can delete it. The counts are gone, and the box appears again at the next launch, unless the config or `DO_NOT_TRACK` says no. A no that could only be kept in this file is gone with it.

## Limits

- While naviClaude has few users, an unusual mix of version, system and settings could still stand out. Sending ranges, and a month instead of a date, makes that less likely but does not rule it out.
- Anyone can send made-up reports, and a report can arrive twice, so the numbers are estimates.
- Someone who only uses the phone page or the scripting commands is not counted.
