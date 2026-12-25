package claude

import (
	"encoding/json"
	"github.com/thbits/naviClaude/internal/session"
	"os"
)

// editToolNames are the tools that mutate a file; their tool_use input carries
// the touched path.
var editToolNames = map[string]bool{
	"Edit":         true,
	"Write":        true,
	"MultiEdit":    true,
	"NotebookEdit": true,
}

// changedFilesBlock keeps Input raw so it is decoded only for edit tools.
type changedFilesBlock struct {
	Type  string          `json:"type"`
	ID    string          `json:"id"`
	Name  string          `json:"name"`
	Input json.RawMessage `json:"input"`

	// tool_result blocks
	ToolUseID string `json:"tool_use_id"`
	IsError   bool   `json:"is_error"`
}

// pendingEdit is an edit whose result is not in the transcript yet.
type pendingEdit struct {
	path           string
	added, removed int
}

// changedFilesInput covers all four edit tools: Edit/MultiEdit use old/new_string
// (MultiEdit nested in edits), Write uses content, NotebookEdit new_source.
type changedFilesInput struct {
	FilePath     string `json:"file_path"`
	NotebookPath string `json:"notebook_path"`
	OldString    string `json:"old_string"`
	NewString    string `json:"new_string"`
	Content      string `json:"content"`
	NewSource    string `json:"new_source"`
	Edits        []struct {
		OldString string `json:"old_string"`
		NewString string `json:"new_string"`
	} `json:"edits"`
}

// LoadChangedFiles returns the files a transcript's edit tools touched, in
// first-seen order with summed line deltas; a scan error keeps those found so far.
func LoadChangedFiles(filePath string) ([]session.ChangedFile, error) {
	f, err := os.Open(filePath)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	var files []session.ChangedFile
	index := make(map[string]int) // path -> position in files

	accumulate := func(path string, added, removed int) {
		if path == "" {
			return
		}
		if i, ok := index[path]; ok {
			files[i].Added += added
			files[i].Removed += removed
			return
		}
		index[path] = len(files)
		// Transcript-derived counts are estimates until a live git diff confirms
		// them (done by the caller).
		files = append(files, session.ChangedFile{Path: path, Added: added, Removed: removed, Estimated: true})
	}

	// By tool_use id: only a result tells an edit that was made from a rejected or failed one.
	pending := make(map[string]pendingEdit)
	_, err = scanLines(f, func(line []byte, _ bool) bool {
		var rec metricsRecord
		if err := json.Unmarshal(line, &rec); err != nil {
			return true
		}
		// Skip meta/sidechain records so subagent edits don't pollute the selected
		// session's list.
		if (rec.Type != "assistant" && rec.Type != "user") || rec.IsMeta || rec.IsSidechain {
			return true
		}

		var wrapper struct {
			Content json.RawMessage `json:"content"`
		}
		if err := json.Unmarshal(rec.Message, &wrapper); err != nil {
			return true
		}

		var blocks []changedFilesBlock
		if err := json.Unmarshal(wrapper.Content, &blocks); err != nil {
			return true
		}

		for _, b := range blocks {
			if b.Type == "tool_result" {
				if e, ok := pending[b.ToolUseID]; ok && !b.IsError {
					accumulate(e.path, e.added, e.removed)
				}
				delete(pending, b.ToolUseID)
				continue
			}
			if b.Type != "tool_use" || !editToolNames[b.Name] {
				continue
			}
			var in changedFilesInput
			if err := json.Unmarshal(b.Input, &in); err != nil {
				continue
			}

			var e pendingEdit
			switch b.Name {
			case "Edit":
				e.path = in.FilePath
				e.added, e.removed = lineDiff(in.OldString, in.NewString)
			case "MultiEdit":
				e.path = in.FilePath
				for _, part := range in.Edits {
					a, r := lineDiff(part.OldString, part.NewString)
					e.added += a
					e.removed += r
				}
			case "Write":
				// A Write creates or overwrites the file; the prior contents
				// are not in the transcript, so only additions are known.
				e.path, e.added = in.FilePath, countLines(in.Content)
			case "NotebookEdit":
				e.path, e.added = in.NotebookPath, countLines(in.NewSource)
			}
			if b.ID == "" {
				accumulate(e.path, e.added, e.removed) // no result can name it
				continue
			}
			pending[b.ID] = e
		}
		return true
	})
	if err != nil {
		return files, err
	}
	return files, nil
}

// lineDiff counts added and removed lines via their LCS, matching the "+N -M"
// git and Claude Code show for a hunk.
func lineDiff(old, new string) (added, removed int) {
	o := session.SplitLines(old)
	n := session.SplitLines(new)
	common := lcsLen(o, n)
	return len(n) - common, len(o) - common
}

// countLines counts the lines in s; a trailing newline adds no empty line.
func countLines(s string) int {
	return len(session.SplitLines(s))
}

// lcsLen returns the LCS length of two line slices; the quadratic DP is fine
// because edit hunks are small.
func lcsLen(a, b []string) int {
	if len(a) == 0 || len(b) == 0 {
		return 0
	}
	prev := make([]int, len(b)+1)
	curr := make([]int, len(b)+1)
	for i := 1; i <= len(a); i++ {
		for j := 1; j <= len(b); j++ {
			if a[i-1] == b[j-1] {
				curr[j] = prev[j-1] + 1
			} else if prev[j] >= curr[j-1] {
				curr[j] = prev[j]
			} else {
				curr[j] = curr[j-1]
			}
		}
		prev, curr = curr, prev
	}
	return prev[len(b)]
}
