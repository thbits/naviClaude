package app

// Mode represents the current input mode of the application.
type Mode int

const (
	// ModeList is the default mode where the sidebar has focus and the user
	// navigates sessions with j/k, opens passthrough with Enter, etc.
	ModeList Mode = iota

	// ModePassthrough forwards all key presses (except the exit combo) to the
	// selected session's tmux pane via send-keys.
	ModePassthrough

	// ModeSearch activates the fuzzy search overlay. Typing filters sessions
	// and Enter selects the highlighted result.
	ModeSearch

	// ModeContextMenu shows a floating menu of actions for a session.
	ModeContextMenu

	// ModeHelp displays a full-screen keybinding reference overlay.
	ModeHelp

	// ModeDetail shows a centered popup with session metadata.
	ModeDetail

	// ModeStats shows a centered popup with usage statistics.
	ModeStats

	// ModeThemePicker shows a centered popup for selecting a color theme.
	ModeThemePicker

	// ModeNameInput shows an inline text input for naming a new tmux session.
	ModeNameInput

	// ModeRenameSession shows an inline text input for renaming a session.
	ModeRenameSession

	// ModeDirPicker shows the directory picker overlay used when creating a new
	// agent (n) or tmux (N) session.
	ModeDirPicker

	// ModeResumePicker shows the session picker overlay used when resuming a
	// closed session: it chooses which tmux session the resume opens in.
	ModeResumePicker

	// ModeChangedFiles gives focus to the right-hand changed-files panel: j/k
	// navigate the edited files and Enter opens the selected file in $EDITOR.
	ModeChangedFiles

	// ModePreviewSearch has the preview's one-line query input open: typing
	// searches the preview text, Enter keeps the matches and Esc drops them.
	ModePreviewSearch

	// ModeUsage shows a centered popup with each agent's account usage.
	ModeUsage

	// ModeRemote shows a centered popup with the QR code that opens naviClaude on a phone.
	ModeRemote

	// ModeNotice shows the box that asks once whether analytics may stay on.
	ModeNotice
)

// dirAction records which session-creation flow opened the directory picker, so
// the app knows what to do once a directory is selected.
type dirAction int

const (
	dirActionNone dirAction = iota
	dirActionNewAgent
	dirActionNewTmux
)

// String returns a short label suitable for the status bar.
func (m Mode) String() string {
	switch m {
	case ModeList:
		return "list"
	case ModePassthrough:
		return "passthrough"
	case ModeSearch:
		return "search"
	case ModeContextMenu:
		return "contextmenu"
	case ModeHelp:
		return "help"
	case ModeDetail:
		return "detail"
	case ModeStats:
		return "stats"
	case ModeThemePicker:
		return "themepicker"
	case ModeNameInput:
		return "name input"
	case ModeRenameSession:
		return "rename"
	case ModeDirPicker:
		return "dir picker"
	case ModeResumePicker:
		return "resume picker"
	case ModeChangedFiles:
		return "changed files"
	case ModePreviewSearch:
		return "preview search"
	case ModeUsage:
		return "usage"
	case ModeRemote:
		return "remote"
	case ModeNotice:
		return "analytics"
	default:
		return "unknown"
	}
}
