package claude

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/thbits/naviClaude/internal/hookfile"
	"github.com/thbits/naviClaude/internal/session"
)

// nonAlphanumRe matches any character that is not a letter, digit, or dash.
var nonAlphanumRe = regexp.MustCompile(`[^a-zA-Z0-9-]`)

// cwdSlug mirrors Claude's ~/.claude/projects slug (non-alphanumerics but dash
// become dashes). It is lossy, but must match Claude's scheme byte for byte.
func cwdSlug(cwd string) string {
	return nonAlphanumRe.ReplaceAllString(cwd, "-")
}

// claudeHomeDir is shared so every reader and the hook installer agree on the base path.
func claudeHomeDir() (string, error) { return hookfile.ClaudeDir() }

// LoadConversation returns a transcript's text turns oldest first, keeping only
// the last maxTurns so long sessions still show recent activity.
func LoadConversation(sess *session.Session, maxTurns int) ([]session.ConversationEntry, error) {
	sessionFile := sess.SessionFile
	if sessionFile == "" {
		// Derive the file path from session ID and CWD. Active sessions
		// detected by the Detector don't populate SessionFile.
		if path := findTranscript(sess.ID, sess.CWD); fileExists(path) {
			sessionFile = path
		}
	}
	if sessionFile == "" {
		return nil, fmt.Errorf("no session file for session %s", sess.ID)
	}

	f, err := os.Open(sessionFile)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	var entries []session.ConversationEntry

	_, err = scanLines(f, func(line []byte, _ bool) bool {
		var rec struct {
			Type        string          `json:"type"`
			Message     json.RawMessage `json:"message"`
			IsMeta      bool            `json:"isMeta"`
			IsSidechain bool            `json:"isSidechain"`
		}
		if err := json.Unmarshal(line, &rec); err != nil {
			return true
		}

		// Exclude injected/meta records and subagent traffic so the pane matches
		// what MessageCount counts (see session.isConversationalTurn).
		if rec.IsMeta || rec.IsSidechain {
			return true
		}
		if rec.Type != "user" && rec.Type != "assistant" {
			return true
		}

		text := extractMessageText(rec.Message)
		if text == "" {
			return true
		}

		entries = append(entries, session.ConversationEntry{
			Role: rec.Type,
			Text: text,
		})
		return true
	})
	if err != nil {
		return nil, err
	}

	if maxTurns > 0 && len(entries) > maxTurns {
		entries = entries[len(entries)-maxTurns:]
	}

	return entries, nil
}

// extractMessageText pulls readable text from a message JSON payload.
// Handles both string content and structured content blocks.
func extractMessageText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}

	// Try as a message object with content field.
	var msg struct {
		Content json.RawMessage `json:"content"`
	}
	if err := json.Unmarshal(raw, &msg); err != nil || len(msg.Content) == 0 {
		return ""
	}

	// Content might be a plain string.
	var strContent string
	if err := json.Unmarshal(msg.Content, &strContent); err == nil {
		return strContent
	}

	// Content might be an array of content blocks.
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if err := json.Unmarshal(msg.Content, &blocks); err == nil {
		var parts []string
		for _, b := range blocks {
			if b.Type == "text" && b.Text != "" {
				parts = append(parts, b.Text)
			}
		}
		return strings.Join(parts, "\n")
	}

	return ""
}

// SessionFilePath returns a session's expected .jsonl path without checking it
// exists; "" when sessionID, cwd or the home dir is unknown.
func SessionFilePath(sessionID, cwd string) string {
	if sessionID == "" || cwd == "" {
		return ""
	}
	base, err := claudeHomeDir()
	if err != nil {
		return ""
	}
	slug := cwdSlug(cwd)
	return filepath.Join(base, "projects", slug, sessionID+".jsonl")
}

// movedRetry is how often a transcript missing from its expected place is searched for again.
const movedRetry = 5 * time.Second

type movedTranscript struct {
	path    string // "" when the search found none
	checked time.Time
}

// movedTranscripts remembers findTranscript's searches by expected path.
var movedTranscripts sync.Map

// findTranscript is SessionFilePath, or the session's file in another project folder when that one
// does not exist: Claude keeps writing where it started after its directory changed.
func findTranscript(sessionID, cwd string) string {
	want := SessionFilePath(sessionID, cwd)
	if want == "" || fileExists(want) || filepath.Base(sessionID) != sessionID {
		return want
	}
	if v, ok := movedTranscripts.Load(want); ok {
		m := v.(movedTranscript)
		if m.path != "" && fileExists(m.path) {
			return m.path
		}
		if m.path == "" && time.Since(m.checked) < movedRetry {
			return want
		}
	}
	found := movedTranscript{checked: time.Now()}
	projects := filepath.Dir(filepath.Dir(want))
	dirs, _ := os.ReadDir(projects)
	var newest time.Time
	for _, d := range dirs {
		path := filepath.Join(projects, d.Name(), sessionID+".jsonl")
		if fi, err := os.Stat(path); err == nil && (found.path == "" || fi.ModTime().After(newest)) {
			found.path, newest = path, fi.ModTime()
		}
	}
	movedTranscripts.Store(want, found)
	if found.path == "" {
		return want
	}
	return found.path
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}
