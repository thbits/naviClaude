---
name: naviClaude web remote
description: The terminal dashboard, held in one hand.
colors:
  bg: "#1e1e2e"
  bg-panel: "#181825"
  bg-hover: "#313244"
  fg: "#cdd6f4"
  selection: "#313244"
  selection-dim: "#2a2b3c"
  blue: "#89b4fa"
  green: "#a6e3a1"
  amber: "#fab387"
  red: "#f38ba8"
  gray: "#6c7086"
  purple: "#cba6f7"
  cyan: "#89dceb"
  border: "#45475a"
  dim: "#45475a"
  dim-text: "#9399b2"
typography:
  title:
    fontFamily: 'ui-monospace, "SF Mono", Menlo, "Cascadia Mono", Consolas, monospace'
    fontSize: "1.0625rem"
    fontWeight: 700
    lineHeight: 1.5
  row:
    fontFamily: 'ui-monospace, "SF Mono", Menlo, "Cascadia Mono", Consolas, monospace'
    fontSize: "0.9375rem"
    fontWeight: 500
    lineHeight: 1.4
  body:
    fontFamily: 'system-ui, -apple-system, "Segoe UI", Roboto, sans-serif'
    fontSize: "1rem"
    fontWeight: 400
    lineHeight: 1.5
  detail:
    fontFamily: 'ui-monospace, "SF Mono", Menlo, "Cascadia Mono", Consolas, monospace'
    fontSize: "0.8125rem"
    fontWeight: 400
    lineHeight: 1.45
  note:
    fontFamily: 'system-ui, -apple-system, "Segoe UI", Roboto, sans-serif'
    fontSize: "0.875rem"
    fontWeight: 400
    lineHeight: 1.5
  label:
    fontFamily: 'ui-monospace, "SF Mono", Menlo, "Cascadia Mono", Consolas, monospace'
    fontSize: "0.75rem"
    fontWeight: 400
    lineHeight: 1.3
rounded:
  xs: "4px"
  sm: "6px"
  md: "8px"
  lg: "10px"
  sheet: "14px"
spacing:
  xs: "4px"
  sm: "8px"
  md: "12px"
  edge: "16px"
components:
  button-primary:
    backgroundColor: "{colors.blue}"
    textColor: "{colors.bg}"
    rounded: "{rounded.md}"
    padding: "10px 16px"
    height: "48px"
  button-danger:
    backgroundColor: "{colors.red}"
    textColor: "{colors.bg}"
    rounded: "{rounded.md}"
    height: "48px"
  button-next-waiting:
    backgroundColor: "{colors.amber}"
    textColor: "{colors.bg}"
    rounded: "{rounded.md}"
    padding: "0 14px"
    height: "48px"
  input:
    backgroundColor: "{colors.bg}"
    textColor: "{colors.fg}"
    rounded: "{rounded.md}"
    padding: "10px 12px"
  user-message:
    backgroundColor: "{colors.bg-hover}"
    textColor: "{colors.fg}"
    rounded: "{rounded.sm}"
    padding: "9px 12px 10px"
---

# Design System: naviClaude web remote

## Overview
**Creative North Star: "The Pocket Terminal"**

The phone page is the terminal dashboard held in one hand: the same grouped list, ruled sections, status marks and theme, with the controls moved to the thumb. It is not a generic chat app of cards and bubbles.

Scope is the phone web page (cmd/naviclaude/web), which also goes two-pane on wide screens. The terminal app shares the palette and the status marks.

**Key Characteristics:**
- Flat surfaces separated by tone and 1px hairlines.
- Monospace for the list, tools and chrome; system sans for conversation.
- Status is a shape and a colour, never colour alone.
- Touch targets are at least 44px.

## Colors
Low-contrast grounds with a few loud status colours, all supplied by the user's theme.

### Primary
- **Blue** (`--blue`): Primary action, selection edge, focus ring, links, done, app name, monitors.
- **Amber** (`--amber`): Waiting, group names, anything that needs the user.

### Secondary (status and kind)
- **Green** (`--green`): Working, success, added lines.
- **Red** (`--red`): Failure, stop, kill, removed lines.
- **Mauve** (`--purple`): Subagents, workflows, ultra.
- **Sky** (`--cyan`): Shells, restoring.
- **Gray** (`--gray`): Idle and closed marks.

### Neutral
- **Base** (`--bg`): Page and conversation ground; text on filled buttons.
- **Mantle** (`--bg-panel`): Headers, footer, tray, prompt, sheets, code blocks.
- **Surface** (`--bg-hover`): Your own messages, options, inline code, secondary buttons, pressed rows.
- **Selection** (`--selection`): Selected row and choice.
- **Text** (`--fg`): Primary text.
- **Subtext** (`--dim-text`): Section labels in dark themes (through --label).
- **Hairline** (`--border`): 1px rules and outlines; the off beat of a breathing dot.
- **Selection dim** (`--selection-dim`): Served by the theme; unused by the page today.
- **Dim** (`--dim`): Served by the theme; unused by the page today.

### Derived tokens
Defined in style.css with `light-dark()`, following the `color-scheme` that /theme.css sets from the background's lightness. With `theme_auto` the phone's own preference picks the light or dark theme.

| Token | Light | Dark |
| --- | --- | --- |
| `--soft` | fg 88% into bg | fg 70% into bg |
| `--soft-raised` | fg 94% into bg | fg 80% into bg |
| `--label` | `--soft` | `--dim-text` |
| `--amber-ink` | 69% into black | base |
| `--green-ink` | 72% into black | base |
| `--purple-ink`, `--red-ink` | 86%, 88% into black | base |
| `--cyan-ink` | 66% into black | base |
| `--blue-ink` | 90% into black | base |

**The Role Rule.** Colours are roles filled by the active naviClaude theme through /theme.css. The hex values are Catppuccin Mocha defaults; never write a literal colour into a component.

**The Ink Rule.** Coloured text and filled buttons take --blue-ink, --green-ink, --amber-ink, --cyan-ink, --purple-ink or --red-ink, so light themes stay readable. In dark they equal the base colour.

**The Soft Rule.** Secondary text takes --soft, and --soft-raised on a raised or pressed surface. Section labels take --label.

## Typography
**Mono:** ui-monospace, SF Mono, Menlo, Cascadia Mono, Consolas. **Sans:** system-ui stack. No web fonts.

### Hierarchy
- **Title** (mono 700, 1.0625rem): app name. Sans at the same size heads sheets and reply headings (650 in replies). The sign-in title is 1.25rem.
- **Row** (mono 500, 0.9375rem/1.4): session names, group names (600), chat title (600).
- **Body** (sans 400, 1rem/1.5): conversation, inputs, prompt questions (600). Chat column caps at 46rem.
- **Detail** (mono 400, 0.8125rem/1.45): summaries, activity lines, work lines, tray, code.
- **Note** (sans 400, 0.875rem/1.5): notes above the composer, small links, table text, the offline bar.
- **Label** (mono 400, 0.75rem): section rules, meta, timestamps.

Times and counts use tabular figures. Titles truncate to one line; a waiting reason wraps to two.

**The Two Voices Rule.** What the terminal would print is monospace; what Claude and the user say in conversation is sans.

## Layout
One page at a time on a phone: the list, or a session. Each is a column of header, scrolling middle and bottom controls. The side inset is `--edge` (16px or the safe area), and top and bottom respect safe areas. Height follows the visual viewport so the keyboard does not cover the composer.

- From 860px: two panes, list at 320px to 26rem beside the chat.
- Below 360px: status counts share the width and drop their words.
- Rows are a grid of 16px mark, text and time, with 10px column gap.

## Elevation & Depth
Flat. Grounds step from `--bg` to `--bg-panel` (chrome) to `--bg-hover` (raised or pressed). Sheets sit over a backdrop of `--bg-panel` at 72%. There are no shadows.

**The Hairline Rule.** Depth is a change of ground plus a 1px border. No shadows.

## Shapes
Gently curved: 4px for inline code, keys and focus rings; 6px for your messages, code blocks, quotes and tables; 8px for buttons and inputs; 10px for Send and Stop inside the composer; 14px for the composer card and the top of a bottom sheet (all corners as a desktop dialog). Rows are square and full-bleed. Status marks are circles.

## Components
### Session row
Three lines at most: status mark, name and age; summary; then what it asks (amber), runs (with agent, workflow, shell and monitor counts) or failed at (red). Pressed and hover use `--bg-hover`; on desktop the selected row uses `--selection` with a blue bold name.

### Group header and section rule
A sticky button with chevron, amber name, pin and count; collapsed groups show their status tallies. Sections are a hairline with the label set into it.

### Status counts and marks
Four filter buttons, 44px high, with a blue underline when pressed. Working breathes on a 1.6s step and waiting on 2.4s, in unison.

### Buttons
Primary is filled blue-ink with bg text (disabled: `--bg-hover` with soft text). Danger is filled red. Plain buttons are soft text. The footer holds the next session that needs the user, under "Needs your answer" (amber-ink) or "Finished, not read yet" (blue-ink), beside New session, which shrinks to a 48px square.

### Inputs and composer
`--bg` fill, 1px border, blue border on focus. The composer is one card (14px corners): the text on top, growing to 30% of the visible height, and under it a row with attach, mode, model, Stop and Send. Stop (red mark on `--bg-hover`) and Send are 44px with 10px corners and sit side by side while Claude works. Mode and model are plain soft labels with a small chevron; below 390px the chevron goes, below 360px the model goes while Stop is shown. Attached files are `--bg-hover` chips above the text. Typing `/` opens the command list inside the card, in place of the tray.

### Conversation
Replies are plain text on the page. Your message is a `--bg-hover` block led by a blue chevron; files in it are a name with a file icon. A message Claude has not read is dimmed, says "queued" and offers "Take back". Code blocks carry a copy button.

### Work line (signature)
A burst of tool calls folds into one mono sentence that counts up live and opens to every call, its input and output behind a 1px indent rule.

### Prompt panel and tray
What Claude asks docks at the bottom under a 2px amber rule, first option primary. Added and removed lines in what is being approved are green and red. The tray lists agents and shells above the composer, with the session's "+57 -4" at its end, which opens the changed files and their diffs. With the keyboard up only the tray's heading stays.

### Notifications
The bell in the list header is an outline when off and filled when on. Its sheet has two checked options, "Claude needs an answer" and "Claude finished", and one primary button, "Turn on"; once on, that button says "Save" and "Send a test" and "Turn off" follow as plain buttons. On an iPhone outside the home screen the sheet shows the three steps to add the page there instead.

### Notes above the composer
One centred line in soft text: errors, what became of a message, or why nothing can be sent. When text left in the terminal is in the way it ends in a blue "Bring it here", which moves that text into the composer.

### Usage ring and sheet
A 22px ring in the list header fills with the 5-hour limit: soft while use is behind the pace, amber near it, red past it, gray when the numbers are over 20 minutes old. It is hidden when there are none. Its sheet lists every limit as a name, a percentage in the same colour and an 8px bar, with a 2px line where an even pace would be.

### Suggested message
What Claude Code offers in the terminal's empty box is the composer's placeholder, with a plain blue arrow at the end of its first line (44px to tap, no ground). A tap turns it into text in the box and never sends it. The arrow hides once there is text or a file.

### Search, offline
The magnifier in the list header opens a search field over open and closed sessions. When the Mac cannot be reached an amber bar takes the top of the page, above the header, and marks and timers stand still.

### Sheets
Choices are bordered 52px rows with a one-line explanation; the chosen one has a blue border and a check. The heading takes the focus, so no control is ringed before a key is used.
Bottom sheets rise in 0.24s; opening a session slides it in over 0.22s on `cubic-bezier(.2, .8, .2, 1)`.

## Do's and Don'ts
### Do:
- **Do** keep the terminal's grouping, section order, status marks and background counts.
- **Do** give every control at least 44px of height, and put the main actions at the bottom in thumb reach.
- **Do** pair every status colour with its mark: filled dot working, bullseye waiting, ringed dot done, ring idle, dashed ring closed.
- **Do** render transcript text as text, with dir="auto".
- **Do** honour prefers-reduced-motion.

### Don't:
- **Don't** turn rows into cards or replies into chat bubbles; only the user's own message gets a ground.
- **Don't** add shadows, gradients, web fonts or anything loaded from another origin.
- **Don't** use blue fill for more than the one primary action in view.
- **Don't** use glyph or emoji icons; icons are the inline 16px stroke sprite.
