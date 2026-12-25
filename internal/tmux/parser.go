package tmux

import (
	"fmt"
	"strconv"
	"strings"
)

// FieldSep joins fields in tmux formats. It is printable because names and paths
// hold spaces and tmux 3.4-3.7 print control characters as octal text (\037).
const FieldSep = "|~nc~|"

// PaneInfo holds the data parsed from a single tmux list-panes output line.
type PaneInfo struct {
	SessionName    string
	WindowIndex    int
	PaneIndex      int
	Target         string // "session:window.pane"
	CurrentCommand string
	PID            int
	CurrentPath    string
	PaneID         string // stable "%N" id
	Attention      string // @naviclaude_attn pane option set by the Claude hooks
	Title          string // pane_title, which agents may set to their thread title
}

// ParsePanes parses Client.ListPanes output, skipping malformed lines so one bad
// line doesn't abort the listing.
func ParsePanes(raw string) ([]PaneInfo, error) {
	lines := strings.Split(raw, "\n")
	panes := make([]PaneInfo, 0, len(lines))

	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		p, err := parsePaneLine(line)
		if err != nil {
			// skip malformed lines
			continue
		}
		panes = append(panes, p)
	}
	return panes, nil
}

// parsePaneLine parses one list-panes line: target, command, pid, pane_id, attn,
// title and path joined by FieldSep. The shorter forms without the title or without
// pane_id and attn are still accepted.
func parsePaneLine(line string) (PaneInfo, error) {
	// Capping the split keeps a stray separator inside the path.
	fields := strings.SplitN(line, FieldSep, 7)
	if len(fields) < 4 {
		return PaneInfo{}, fmt.Errorf("too few fields: %q", line)
	}

	targetStr := fields[0] // "session:window.pane"
	command := fields[1]
	pidStr := fields[2]
	var paneID, attn, title, path string
	switch {
	case len(fields) == 7 && strings.HasPrefix(fields[3], "%"):
		paneID, attn, title, path = fields[3], fields[4], fields[5], fields[6]
	case len(fields) == 6 && strings.HasPrefix(fields[3], "%"):
		paneID, attn, path = fields[3], fields[4], fields[5]
	default:
		path = strings.Join(fields[3:], FieldSep)
	}

	session, winIdx, paneIdx, err := parseTarget(targetStr)
	if err != nil {
		return PaneInfo{}, fmt.Errorf("parse target %q: %w", targetStr, err)
	}

	pid, err := strconv.Atoi(pidStr)
	if err != nil {
		return PaneInfo{}, fmt.Errorf("parse pid %q: %w", pidStr, err)
	}

	return PaneInfo{
		SessionName:    session,
		WindowIndex:    winIdx,
		PaneIndex:      paneIdx,
		Target:         targetStr,
		CurrentCommand: command,
		PID:            pid,
		CurrentPath:    path,
		PaneID:         paneID,
		Attention:      attn,
		Title:          title,
	}, nil
}

// CursorInfo holds a pane's cursor state parsed from a tmux display-message
// format string.
type CursorInfo struct {
	X          int  // cursor column (0-based)
	Y          int  // cursor row within the visible pane (0-based, top = 0)
	PaneHeight int  // number of visible rows in the pane
	Visible    bool // cursor_flag: whether the cursor is currently shown
}

// parseCursorInfo parses CaptureSnapshot's space-separated cursor_x, cursor_y,
// pane_height and cursor_flag (1 when visible).
func parseCursorInfo(raw string) (CursorInfo, error) {
	fields := strings.Fields(strings.TrimSpace(raw))
	if len(fields) < 4 {
		return CursorInfo{}, fmt.Errorf("expected 4 cursor fields, got %q", raw)
	}
	x, err := strconv.Atoi(fields[0])
	if err != nil {
		return CursorInfo{}, fmt.Errorf("parse cursor_x %q: %w", fields[0], err)
	}
	y, err := strconv.Atoi(fields[1])
	if err != nil {
		return CursorInfo{}, fmt.Errorf("parse cursor_y %q: %w", fields[1], err)
	}
	h, err := strconv.Atoi(fields[2])
	if err != nil {
		return CursorInfo{}, fmt.Errorf("parse pane_height %q: %w", fields[2], err)
	}
	flag, err := strconv.Atoi(fields[3])
	if err != nil {
		return CursorInfo{}, fmt.Errorf("parse cursor_flag %q: %w", fields[3], err)
	}
	return CursorInfo{X: x, Y: y, PaneHeight: h, Visible: flag != 0}, nil
}

// parseTarget splits a tmux target string of the form "session:window.pane"
// into its components.
func parseTarget(target string) (session string, windowIndex, paneIndex int, err error) {
	// Split on the first ':' to get session and "window.pane"
	colonIdx := strings.Index(target, ":")
	if colonIdx < 0 {
		return "", 0, 0, fmt.Errorf("missing ':' in target")
	}
	session = target[:colonIdx]
	rest := target[colonIdx+1:]

	// Split on '.' to get window and pane indices
	dotIdx := strings.Index(rest, ".")
	if dotIdx < 0 {
		return "", 0, 0, fmt.Errorf("missing '.' in window.pane part")
	}

	windowIndex, err = strconv.Atoi(rest[:dotIdx])
	if err != nil {
		return "", 0, 0, fmt.Errorf("invalid window index %q: %w", rest[:dotIdx], err)
	}

	paneIndex, err = strconv.Atoi(rest[dotIdx+1:])
	if err != nil {
		return "", 0, 0, fmt.Errorf("invalid pane index %q: %w", rest[dotIdx+1:], err)
	}

	return session, windowIndex, paneIndex, nil
}

// ServerIdentity identifies a running tmux server.
type ServerIdentity struct {
	StartTime  int64  // #{start_time}, epoch seconds
	SocketPath string // #{socket_path}
}

// ParseServerIdentity parses start_time and socket_path, joined by FieldSep,
// from Client.ServerIdentity.
func ParseServerIdentity(raw string) (ServerIdentity, error) {
	start, socket, ok := strings.Cut(strings.TrimSpace(raw), FieldSep)
	if !ok || socket == "" {
		return ServerIdentity{}, fmt.Errorf("tmux server info: unexpected output %q", raw)
	}
	n, err := strconv.ParseInt(start, 10, 64)
	if err != nil {
		return ServerIdentity{}, fmt.Errorf("tmux server info: bad start time %q", start)
	}
	return ServerIdentity{StartTime: n, SocketPath: socket}, nil
}
