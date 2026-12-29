[Docs index](README.md)

# Codex and Pi

Codex CLI and Pi sessions are found, listed and driven like Claude Code's.

- [What each agent needs](#what-each-agent-needs)
- [Codex](#codex)
- [Pi](#pi)
- [Left out on purpose](#left-out-on-purpose)

## What each agent needs

| | Claude Code | Codex CLI | Pi |
|---|---|---|---|
| Found by | process `claude` | process `codex` (not `codex exec`, `review` or the app server) | process `pi` |
| Status from | its status file | its terminal title, then the screen | the naviClaude extension's live file, else the screen |
| `hooks install` adds | hooks in `~/.claude/settings.json` | hooks in `$CODEX_HOME/hooks.json` and `session-id` in `[tui] terminal_title` | the extension `<agent dir>/extensions/naviclaude.ts` |
| Background work | agents, shells, monitors, workflows | subagents (by agent path), background terminals | runs of a `subagent` tool, when one is installed |
| Account usage | Claude Code's saved usage, refreshed with `claude -p "/usage"` | the limits in its session files, refreshed through `codex app-server` | none reported |
| Resume / fork | `claude --resume <id>` | `codex resume <id>` / `codex fork <id>` | `pi --session <file>` / `pi --fork <file>` |
| New session | `claude_command` | `harnesses.codex.command` | `harnesses.pi.command` |

## Codex

`naviclaude hooks install codex` does two things, and you do a third:

1. It adds naviClaude's hook groups after your own in `$CODEX_HOME/hooks.json` (default `~/.codex/hooks.json`). Codex trusts hooks by position and content, so your groups stay where they are, and installing again updates naviClaude's groups in place. `hooks uninstall` can move up hooks that you or another tool added after naviClaude's. It names them, and Codex skips them until you approve them again in `/hooks`.
2. It adds `session-id` (with the activity and run state items) to `[tui] terminal_title` in `config.toml`, keeping the items you already have, after a backup. This is how naviClaude tells which Codex thread a pane shows and whether it is working: Codex's TUI is a client of one shared `codex app-server`, so its hooks cannot say which pane they belong to. Your pane titles in Codex panes change accordingly. When the file is read-only (Nix, home-manager) or written in a way naviClaude cannot edit safely, it prints the line to set instead. `hooks uninstall` puts the old title back, from a record in `~/.config/naviclaude/codex-install-<id>.json`.
3. **Approve the hooks in Codex**: run `/hooks` in a Codex session and review the new entries. Codex does not run a new or changed hook until you trust it, and naviClaude never writes that trust for you. Until then `hooks status` says "not approved yet" and names the hooks. The same happens when a hook was moved or changed after you approved it. A running session picks the hooks up once they are trusted, but shows the new title only after a restart.

Without the hooks Codex sessions still show their status; the hooks add the sounds, banners and window marks. Codex runs no hook when a turn ends in an error, so naviClaude reads that from the thread's file: it raises the done event with `Failed: …`, and the selected session's row says `failed` with the error. Quitting Codex does not clear a done mark; visiting the pane does. Without `session-id` in the title a Codex pane is matched to its thread only when that is unambiguous (`codex resume <id>` on the command line while the title still shows that thread, a TUI without the shared app server that has one thread open, or a thread name unique in its directory); otherwise it is listed without a thread rather than guessed.

## Pi

`naviclaude hooks install pi` writes one dependency-free extension to Pi's agent directory (`$PI_CODING_AGENT_DIR`, default `~/.pi/agent`). It is Pi's counterpart to hooks: it keeps a small live status file per Pi process and, in interactive sessions only, raises the same request and done events. Subagents that an extension runs inside the same Pi process do not change the row. It is written so that a failure of its own never stops Pi. Start Pi again (or `/reload`) to load it. Pi has no permission prompts of its own, so a Pi session waits only on a dialog one of its extensions opens, whose question the row shows, or on the project trust prompt. A dialog you open while Pi is idle, such as a menu, shows as waiting but raises no alert. A turn that ends in an error raises the done event with `Failed: …`, and the row says `failed` with the error. Without the extension a Pi pane is still listed, with its status read from the screen.

## Left out on purpose

Ultracode, Monitor watches, workflows, the copyable session name (`y`) and the prompt-cache tag are Claude Code features and stay Claude-only. Passthrough still reserves `Shift+Tab`, `Ctrl+]` and `Ctrl+F`, which Codex and Pi also bind.
