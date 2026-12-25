[Docs index](README.md)

# Scripting

Drive sessions from scripts or from other Claude sessions.

- [Commands](#commands)
- [Statuses](#statuses)
- [Targets](#targets)
- [wait](#wait)
- [send](#send)
- [Skill](#skill)

## Commands

Scripts and other agent sessions can drive the sessions naviClaude sees. These commands use the dashboard's own detection, so they agree with it, and they work while the dashboard is closed.

```sh
naviclaude list                     # PANE TARGET NAME STATUS PROJECT BRANCH MODEL LAST ID; * marks your own pane
naviclaude list --json              # [{id, name, peer_name, status, reason, background, tmux_session, target, pane_id,
                                    #   cwd, project, branch, model, last_activity, pid, self, subprocess, harness}]
naviclaude wait %185 --until idle --timeout 30m
naviclaude send %185 --wait -- "run the tests and fix what fails"
git diff | naviclaude send api-tests - --wait   # prompt from stdin
```

With a Codex or Pi session listed, the table gains an `AGENT` column after `TARGET` (`claude`, `codex`, `pi`); the JSON always carries it as `harness`.

## Statuses

Statuses match the sidebar:

- `working`: also covers an idle session whose background agents, shells or monitors are still running (`background` uses the agent's own words, e.g. `1 subagent, 2 background terminals` for Codex).
- `waiting`: `reason` says why, e.g. `needs approval: Edit`, `question` or `plan approval`.
- `done`: idle, with the hooks' unseen-finish marker set.
- `idle`

`done` needs `naviclaude hooks install` (see [Notifications](notifications.md#set-up-the-hooks)). Without hooks, or once you have viewed the pane, such a session is `idle`.

## Targets

A target is a session id or unique prefix (6+ characters), a pane id (`%185`), a tmux target (`work:2.0`) or a unique name.

An ambiguous target fails and lists the candidates.

A wait follows the pane, so it survives `/clear`.

## wait

`--until` takes `waiting`, `working`, `idle`, `done` or `any-attention` (waiting or done). `idle` also matches `done`. It must hold for two polls, so a pause between tool calls doesn't count.

Other flags:

- `--timeout` (default `10m`; `0` means never)
- `--interval` (default `1s`)
- `--json` prints the final record instead of the status line

Exit codes: 0 when the state is reached, 1 on timeout, 2 on bad arguments, an unknown or ambiguous target, or when the session is gone.

## send

- Pass the prompt as one quoted argument or after `--`. Flags are parsed anywhere among the words.
- Pastes the text as a bracketed paste, so multi-line text stays one prompt, then presses Enter.
- Unless you pass `--force`, it refuses a session that is `waiting`, since the text would answer its prompt or question. It also refuses your own session and one embedded in another app (e.g. nvim).
- It re-checks the session just before pressing Enter. If a prompt opened after the paste, it leaves the text in the input, does not press Enter and exits 2.
- `--wait` first checks that the turn started, then blocks until it ends (idle/done) or the session needs you (waiting). It prints that status. Exit codes are the same as `wait`, plus 3 when the prompt did not start a turn within 5s (it does not wait further).

## Skill

`skills/naviclaude/SKILL.md` teaches an agent these commands. Install it with `mkdir -p ~/.claude/skills/naviclaude && naviclaude skill > ~/.claude/skills/naviclaude/SKILL.md`.
