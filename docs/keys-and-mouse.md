[Docs index](README.md)

# Keys and mouse

Every key binding, mouse action and context menu item.

- [Key bindings](#key-bindings)
  - [Session list](#session-list)
  - [In search](#in-search)
  - [In the preview search (`S`)](#in-the-preview-search-s)
  - [In the changed-files sidebar](#in-the-changed-files-sidebar)
  - [In pickers and menus](#in-pickers-and-menus)
  - [Rebinding keys](#rebinding-keys)
- [Mouse](#mouse)
- [Context menu](#context-menu)

## Key bindings

### Session list

| Key | Action |
|---|---|
| `j` / `k`, `↑` / `↓` | Navigate sessions. Prefix a count to move that many sessions, e.g. `5j` (group headers are skipped; the pending count shows in the footer, `Backspace` drops its last digit and `Esc` cancels it) |
| `g` / `G` | Jump to the first / last row; `5g` or `5G` jumps to session 5 |
| `{` / `}` | Jump to the previous / next group header |
| `#` | Toggle row numbers (see `line_numbers`); the choice is saved to the config, unless `line_numbers_auto_hide` makes it a temporary show |
| `Tab` / `Shift+Tab` | Cycle focus across the visible panes (session list -> preview passthrough -> changed files). Inside passthrough `Tab` goes to the agent, so only `Shift+Tab` leaves |
| `Ctrl+]` | Exit passthrough straight to the session list |
| `Ctrl+U` / `Ctrl+D` | Scroll the preview half a page. A live agent pane, which keeps its transcript out of tmux history, gets `PgUp` / `PgDn` instead and scrolls itself |
| `Space` | Jump to the next session that needs you: the ones waiting on you (a permission prompt or a question) in list order, then the ones done unseen, wrapping around. With none of either it cycles the working sessions. A collapsed group opens for its session, and visiting a done session marks it seen, so it leaves the cycle |
| `w` / `d` / `a` / `i` | Show only waiting / done / working (active) / idle sessions. One filter at a time; the same key again or `Esc` shows all. See [Status filters](usage.md#status-filters) |
| `/` | Search |
| `S` | Search the preview's text. See [Preview search](usage.md#preview-search) |
| `Enter` | Focus an active session (passthrough mode); on a closed session, open the resume picker; on a group header, collapse / expand it. Rebind with `focus` |
| `f` | Jump to pane. On a closed session, open the resume picker, then jump to the resumed pane |
| `Ctrl+F` | Jump to pane (from passthrough or search). In search, a closed result opens the resume picker, then jumps to the resumed pane |
| `n` | New session in the selected session's (or group's) tmux session, after picking its directory (the selected session's is preselected). With more than one agent in use, `Shift+Tab` in the picker switches the agent; it starts on the selected session's agent, else on `default_harness` |
| `N` | New tmux session: pick a directory (starting at `new_session_dir`; `Shift+Tab` switches the agent as for `n`), then name it |
| `r` | Rename session; on a group header, rename that tmux session |
| `m` | Move a live session's window to another tmux session (pick one, or type a new name to create it) |
| `y` | Copy the session's name: Claude Code's own name for it, the address other sessions message it by (`SendMessage`) |
| `p` | Pin a live session to the top of its group, whatever its status; on a group header, pin that tmux session to the top of the list (again to unpin) |
| `K` | Kill session (asks for `y`; any other key cancels) |
| `F` | Open the changed-files sidebar and focus it |
| `D` | Detail popup (any key closes) |
| `s` | Statistics popup (`Tab` cycles All time / This week / Today, any other key closes) |
| `U` | Account usage popup (`r` refreshes, `Enter` logs in a logged-out agent, `Esc` closes) |
| `R` | Remote: opens the tunnel and shows its QR code (`x` stops the tunnel, `d` lists the devices and signs them out, `c` copies the link, `h` checks the connection, `Esc` or `R` closes). See [Remote](remote.md) |
| `T` | Theme picker: `j` / `k` preview themes live, `Enter` saves the theme to the config, `Esc` restores the previous one |
| `?` | Help overlay (any key closes) |
| `Esc` | Clear the preview search if one is on, else the status filter |
| `q` / `Ctrl+C` | Quit (in passthrough `Ctrl+C` goes to the session) |

### In search

| Key | Action |
|---|---|
| typing | Filter (`j`, `k` and the action keys type too) |
| `↑` / `↓`, `Ctrl+P` / `Ctrl+N` | Move through the results |
| `Enter` | Same as `Enter` in the list: focus an active result, open the resume picker for a closed one. `Esc` in the picker goes back to the search |
| `Ctrl+F` | Jump to the result's pane (resuming a closed one first) |
| `PgUp` / `PgDn` | Scroll the preview, e.g. a closed session's conversation |
| `Esc` | Leave search and restore the list |

### In the preview search (`S`)

| Key | Action |
|---|---|
| typing | Search as you type, from where the preview stands (`j`, `k` and the action keys type too) |
| `↑` / `↓`, `Ctrl+P` / `Ctrl+N` | Previous / next match |
| `Enter` | Close the input and keep the matches highlighted; in the list `n` / `N` then go to the next / previous match |
| `Esc` | Clear the search and put the preview back where it was |

### In the changed-files sidebar

| Key | Action |
|---|---|
| `j` / `k`, `↑` / `↓`, `g` / `G` | Navigate files |
| `e` / `Enter` | Open the selected file in your editor |
| `F` | Close the sidebar |
| `Esc` | Back to the session list, keeping the sidebar open |
| `q` | Quit |

### In pickers and menus

In pickers (resume target, move target, directory) type to filter, `↑` / `↓` or `Ctrl+P` / `Ctrl+N` to move, `Enter` to select and `Esc` to cancel; the directory picker also takes `→` / `Tab` to enter a directory and `←` for its parent.

Context menus take `j` / `k` or the arrows, `Enter` and `Esc`.

### Rebinding keys

The keys listed under `keys:` in the [config](configuration.md) can be rebound, using Bubble Tea key names (`F`, `ctrl+x`, `enter`). Write the space bar as `space`.

Navigation, `Enter` outside the session list, `Ctrl+U` / `Ctrl+D`, `T`, the preview search's `n` / `N` and the passthrough and menu keys (`Tab`, `Shift+Tab`, `Ctrl+]`, `Ctrl+F`, `Esc`, `Ctrl+C`) are fixed.

A config error (naviClaude then runs on the defaults), or a key bound twice or to a reserved key, is reported in the status bar at startup.

The detail popup moved from `d` to `D` when `d` became the done filter. A config that still says `detail: "d"` (a saved config lists every key) is read as `D`; to keep detail on `d`, give `filter_done` another key.

## Mouse

| Action | Effect |
|---|---|
| Hover a session | Highlight it |
| Click a session | Select it (and focus the session list) |
| Double-click a session | Same as `Enter`: focus an active session, open the resume picker for a closed one |
| Click a group header | Collapse / expand the group |
| Drag a live session | Drop it on another row to move its tmux window there, or on a group header to move it to the end of that tmux session (the group expands). Hold it at the top or bottom edge to scroll. Sets `session_sort_order` to `manual` |
| Drag a group header | Reorder the tmux session groups (pinned and attention groups still rank first). Sets `group_sort_order` to `manual` |
| Right-click a session | Open its [context menu](#context-menu) without changing the selection or preview (also on search results; `Esc` returns to the search) |
| Right-click a group header | Rename the tmux session, start a new session in it, pin it to the top, or collapse / expand it |
| Long-press a session (hold ~450ms, then release) | Open the context menu -- for tmux setups whose `MouseDown3Pane` binding swallows right-click |
| Wheel over the session list | Move the selection up / down (in search, through the results; in passthrough, it first returns to the list) |
| Wheel over the preview / changed files | Scroll them. A live agent pane gets the wheel itself and scrolls its own transcript |
| Click the preview / changed files | Focus that pane (the preview only for a live session) |
| Drag over the preview | Select text and copy it to the clipboard on release, then focus the preview if the session is live |
| Right-click the preview | Paste the clipboard's text into the live session (bracketed, as tmux pastes) and focus it |
| Drag the session list's right border | Resize the session list; the width is saved to `sidebar_width` on release |
| `Cmd+Shift`+click a link | Open it, in the preview or in a session's own pane (Ghostty on macOS; there tmux's mouse mode takes a plain `Cmd`+click) |
| Click a hint in the bottom bar | Run that key |
| Click the usage in the title bar | Open the account usage popup |
| Click `● tunnel open` in the bottom bar | Open the Remote popup |
| Click **stop tunnel** or another key named in the Remote popup | Run it |
| Click a menu item | Run it |
| Click a picker row | Select it (click the selected row again to confirm) |
| Click a filter tab in the statistics popup | Switch to that filter |
| Click outside a popup or menu | Close it (right-clicking another session row reopens the menu there) |
| Back / Forward mouse buttons | Step back through the sessions you recently clicked or focused (most recent first, each listed once, up to 50), and forward again. Back first returns to the last one if you moved the selection away from it with the keyboard; sessions that have gone are skipped |

Mouse events only reach naviClaude when tmux has `set -g mouse on`.

## Context menu

| Row | Items |
|---|---|
| Live session | Focus, Jump to pane, Detail, Set as unread (idle sessions), Pin to top / Unpin, Move to tmux session… (to another or a new one), Open in editor, Open in Finder / file manager, Copy session name (Claude's name for it, the address `SendMessage` uses), Copy session ID, Copy project path, Copy branch name, Kill session |
| Closed session | Resume, Resume & jump, Fork & Resume, Detail, Open in editor, Open in Finder / file manager, Copy session ID, Copy project path, Copy branch name, Copy resume command |
| Group header | Rename tmux session, New session here (one item per agent, e.g. New Codex session here, when more than one is in use), Pin to top / Unpin, Collapse / Expand |
