---
version: 1
slug: "cmd-naviclaude-web-index-html"
primary_target: "cmd/naviclaude/web/index.html"
related_targets: ["cmd/naviclaude/web/app.js","cmd/naviclaude/web/style.css"]
---

# Web remote (sessions list, session chat, subagent chat)

Mode: Operate. Primary viewport 390x844 (9:16 and taller); also 320 px wide and desktop two-pane.
Audience and job: see PRODUCT.md. One hand, a minute at a time: see what needs me, answer it, follow work, start work.
Constraints: vanilla files under cmd/naviclaude/web, strict CSP, theme from /theme.css, untrusted text.
Scene: a phone in a hallway, on a train or on the sofa at night, held by someone whose terminal is Catppuccin Mocha. The page takes the terminal's own theme, light or dark.

## Direction contract

- **THESIS:** The terminal dashboard, held in one hand. It refuses the generic chat-app shell of cards and bubbles: it keeps naviClaude's grouped list, ruled sections and status marks, and moves the controls to the thumb.
- **OWN-WORLD:** The user's naviClaude palette. Orange group names, hairline section rules with the label set into them, a breathing green dot, an amber bullseye, blue for selection and the one primary action. Monospace is the list's and tools' native face because it is the terminal's; conversation prose is the system sans.
- **STORY:** I see at a glance who is waiting, working or done; I open the one that needs me, read what it did in one line per burst of work, answer or reply, and move to the next.
- **FIRST VIEWPORT:** Header with name and four status counts that filter. Then groups exactly as in the terminal: two-line rows, a third line for what it is doing or asking. A bottom bar in thumb reach: "Next" (the session that needs me) and "New session".
- **FORM:** seed: none (pinned) "we want an entirly similar web for naviclaude through the tunnel"; "sessions needs to be organized the same, just as we have today"
- **FINISH:** "unreviewed and undocumented is unfinished; this build ends with the finish review, the verdict, DESIGN.md, and every shipping raster carrying its provenance"

Signature interaction: the work line. Consecutive tool calls between two messages fold into one sentence ("Read 6 files, ran 3 commands, edited 2 files") that counts up live and opens to every call, its input and its output.
