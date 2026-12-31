# Tips in the bottom bar

**Why:** useful actions, such as `Cmd+Shift`+click on a link, are easy to miss.

**Goal:** now and then, a launch shows one dim tip for 8 seconds (longer if it scrolls). Often it shows none.

**Not goals:** tips on a timer, tips on the phone page, a tip browser (`?` lists the keys).

## Behaviour

- The first launch shows a tip. After that, at most one an hour over every naviClaude, and
  then on about half of the launches.
- Tips go round in order, so none repeats before the others were shown.
- The tip sits right after the key hints: an amber lightbulb, then dim italic text. Errors
  and notices win over it, and a tip longer than that space scrolls once to its end. With under 12 columns for its text there is no tip.
- Any key or click dismisses it and still does its work.
- Tips name the configured keys; one whose key is unbound is skipped. The link tip shows
  only in Ghostty on macOS, where the click is known to work.
- `tips: false` turns them off.

## Approaches

1. **After the hints, on launch** (picked): the keys stay in sight, and naviClaude is mostly
   opened as a short-lived popup. Narrow windows have no room for it.
2. A timer: fires never in a popup, and too often in a pane left open.
3. In place of the hints: always fits, but hides the keys while it shows.
4. A floating box: covers the sessions.

## Parts

`internal/app/tips.go` holds the list, the choice and `tips.json` in the cache directory (when
the last tip was shown, and which is next). `StatusBarModel` draws it with `StatusBarTip`.
