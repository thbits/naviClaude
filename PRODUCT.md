# Product

<!-- impeccable:product-schema 1 -->

## Platform

web

## Users

Developers who run several Claude Code sessions at once inside tmux on their own Mac and manage them with naviClaude.
The web surface is for the same person away from the keyboard: on a phone, one-handed, often for under a minute at a time.

## Product Purpose

naviClaude is a terminal dashboard that lists, previews and drives Claude Code (also Codex and Pi) sessions running in tmux.
The web remote is the same dashboard on a phone. Success: from the phone you can see what every session is doing, unblock the
ones waiting on you, follow a session and its subagents, and start new work, without going back to the Mac.

## Positioning

It layers on the tmux setup you already have. Sessions stay ordinary Claude Code processes in tmux; the phone and the terminal
show the same list, in the same order, at the same time.

## Operating Context

- Opened by scanning a QR code naviClaude shows in the terminal (key `R`); reached through an OpenTunnel tunnel to the user's Mac.
- The connection stays up until the user stops it. The Mac must be awake.
- Up to about 20 live sessions, some with transcripts of hundreds of megabytes and hundreds of finished subagents.
- Main uses, all confirmed as equal: unblock and reply, watch progress, start new work.

## Capabilities and Constraints

- Confirmed phone powers: chat, answer prompts, stop a turn, talk to subagents, start, resume, kill, rename and pin sessions.
- Terms: session, tmux session (the group), waiting, done, working, idle, pinned, subagent (shown as "agent"), shell, monitor, workflow.
- Transcripts are written a block at a time, so replies appear in blocks, not word by word.
- Transcript text is untrusted and may be sensitive. It is never rendered as HTML, and nothing loads from other origins.
- Vanilla HTML, CSS and JavaScript embedded in a Go binary: no framework, no build step, no web fonts or CDNs.

## Brand Commitments

- Name: naviClaude. Plain, specific wording.
- The web version must look and behave like the terminal one: same grouping, sections, status marks, background counts and theme.
  (User: "we want an entirly similar web for naviclaude".)
- The user's naviClaude theme (Catppuccin Mocha by default) colours the page.

## Evidence on Hand

- Terminal screenshot: assets/naviclaude.png. Docs: docs/. Demo content must be fictional.

## Product Principles

1. Phone and terminal never disagree.
2. What needs the user comes first, and answering it takes one tap from the list and one from the session.
3. Work is summarised, never hidden: every tool call can be opened and read.
4. Destructive or irreversible actions name their target and ask once.

## Accessibility & Inclusion

Status is never colour alone. Touch targets are at least 44 px. Text of any direction (Hebrew, English) reads correctly. Reduced motion is honoured.
