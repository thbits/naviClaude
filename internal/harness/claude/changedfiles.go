package claude

import (
	"encoding/json"
	"fmt"
	"github.com/thbits/naviClaude/internal/session"
	"io"
	"os"
	"strings"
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

	err = walkEdits(f, func(tool string, in changedFilesInput) {
		switch tool {
		case "Edit":
			added, removed := lineDiff(in.OldString, in.NewString)
			accumulate(in.FilePath, added, removed)
		case "MultiEdit":
			var added, removed int
			for _, part := range in.Edits {
				a, r := lineDiff(part.OldString, part.NewString)
				added += a
				removed += r
			}
			accumulate(in.FilePath, added, removed)
		case "Write":
			// A Write creates or overwrites the file; the prior contents
			// are not in the transcript, so only additions are known.
			accumulate(in.FilePath, countLines(in.Content), 0)
		case "NotebookEdit":
			accumulate(in.NotebookPath, countLines(in.NewSource), 0)
		}
	})
	return files, err
}

// walkEdits calls fn for each edit the session itself made, in the order their results came
// in: only a result tells an edit that was made from a rejected or failed one.
func walkEdits(r io.Reader, fn func(tool string, in changedFilesInput)) error {
	type call struct {
		tool string
		in   changedFilesInput
	}
	pending := make(map[string]call) // by tool_use id
	_, err := scanLines(r, func(line []byte, _ bool) bool {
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
				if c, ok := pending[b.ToolUseID]; ok && !b.IsError {
					fn(c.tool, c.in)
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
			if b.ID == "" {
				fn(b.Name, in) // no result can name it
				continue
			}
			pending[b.ID] = call{b.Name, in}
		}
		return true
	})
	return err
}

// EditDiff writes the edits the transcript of s records for path as diff hunks, oldest first,
// until they pass limit bytes: all there is to show of a change no repository holds.
func EditDiff(s *session.Session, path string, limit int) (string, error) {
	f, err := os.Open(transcriptPath(s))
	if err != nil {
		return "", err
	}
	defer f.Close()

	var b strings.Builder
	n := 0
	hunk := func(before, after string) {
		if b.Len() > limit {
			return
		}
		n++
		fmt.Fprintf(&b, "@@ edit %d @@\n", n)
		old, new := changedLines(before, after)
		for _, part := range []struct {
			sign  string
			lines []string
		}{{"-", old}, {"+", new}} {
			for _, l := range part.lines {
				if b.Len() > limit {
					return
				}
				b.WriteString(part.sign + l + "\n")
			}
		}
	}
	err = walkEdits(f, func(tool string, in changedFilesInput) {
		switch {
		case tool == "NotebookEdit" && in.NotebookPath == path:
			hunk("", in.NewSource)
		case in.FilePath != path:
		case tool == "Edit":
			hunk(in.OldString, in.NewString)
		case tool == "MultiEdit":
			for _, part := range in.Edits {
				hunk(part.OldString, part.NewString)
			}
		case tool == "Write":
			hunk("", in.Content)
		}
	})
	return b.String(), err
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
