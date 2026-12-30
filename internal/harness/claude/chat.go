package claude

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/thbits/naviClaude/internal/session"
)

// ChatItem is one entry of a session's chat as the web page shows it.
type ChatItem struct {
	Role   string `json:"role"` // "user", "assistant", "tool" or "result"
	Text   string `json:"text"`
	Time   string `json:"time,omitempty"`  // RFC3339
	Tool   string `json:"tool,omitempty"`  // tool items: the tool's name
	Kind   string `json:"kind,omitempty"`  // tool items: read, search, edit, run, web, agent or other
	Input  string `json:"input,omitempty"` // tool items: what the tool was given, in full
	Agent  string `json:"agent,omitempty"` // agent tools: the subagent it started, when known
	ID     string `json:"id,omitempty"`    // ties a tool to its result
	Failed bool   `json:"failed,omitempty"`
}

const (
	chatTailBytes  = 1 << 20  // a step back through a chat; transcripts reach hundreds of MB
	chatTailMax    = 64 << 20 // how far back one read looks when it finds few messages
	chatTailWanted = 30       // items that make a useful first screen
	chatResultMax  = 4000     // bytes of a tool input or result to send
)

var (
	systemReminder = regexp.MustCompile(`(?s)<system-reminder.*?</system-reminder[^>]*>`)
	commandName    = regexp.MustCompile(`<command-name>([^<]*)</command-name>`)
	commandArgs    = regexp.MustCompile(`(?s)<command-args>(.*?)</command-args>`)
	pastedTags     = regexp.MustCompile(`</?pasted_content[^>]*>\n?`) // put around text that was pasted in
)

// ErrNoSubagent reports a subagent id that is malformed or names no transcript of the session.
var ErrNoSubagent = errors.New("no such subagent")

// Chat is a stretch of a session's chat and where it lies in the transcript.
type Chat struct {
	Items []ChatItem `json:"items"`
	Start int64      `json:"start"` // 0 when nothing older is left
	End   int64      `json:"end"`
	Reset bool       `json:"reset"` // the chat was read afresh, so Items replaces what was shown
}

// ReadChat returns the chat of s, or of its subagent agent, recorded after offset. A negative
// offset, or one past the end of a rewritten file, reads the latest messages instead.
func ReadChat(s *session.Session, agent string, offset int64) (Chat, error) {
	return withTranscript(s, agent, func(f *os.File, size int64, r chatReader) (Chat, error) {
		if offset < 0 || offset > size {
			c, err := r.tail(f, size)
			c.Reset = true
			return c, err
		}
		items, n, err := r.read(f, offset, size)
		return Chat{Items: items, Start: offset, End: offset + n}, err
	})
}

// ReadChatBefore returns the messages just before offset, a Start an earlier read returned.
func ReadChatBefore(s *session.Session, agent string, offset int64) (Chat, error) {
	return withTranscript(s, agent, func(f *os.File, size int64, r chatReader) (Chat, error) {
		return r.tail(f, max(0, min(offset, size)))
	})
}

// replyTailBytes is how far back the last reply is looked for: a turn's tool results lie between.
const replyTailBytes = 1 << 20

// LastReply returns the model and effort the session's last reply was made with, and when;
// all zero when the end of its transcript holds none.
func LastReply(s *session.Session) (model, effort string, at time.Time) {
	f, err := os.Open(transcriptPath(s))
	if err != nil {
		return "", "", time.Time{}
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return "", "", time.Time{}
	}
	from := max(0, fi.Size()-replyTailBytes)
	tail, _ := io.ReadAll(io.NewSectionReader(f, from, fi.Size()-from))
	lines := bytes.Split(tail, []byte("\n"))
	if from > 0 {
		lines = lines[1:] // the cut fell inside this one
	}
	for i := len(lines) - 1; i >= 0; i-- {
		if !bytes.Contains(lines[i], []byte(`"type":"assistant"`)) {
			continue
		}
		var rec struct {
			Type        string `json:"type"`
			Timestamp   string `json:"timestamp"`
			Effort      string `json:"effort"`
			IsSidechain bool   `json:"isSidechain"`
			Message     struct {
				Model string `json:"model"`
			} `json:"message"`
		}
		// An API error is recorded as a reply of a made-up model.
		if json.Unmarshal(lines[i], &rec) == nil && rec.Type == "assistant" && !rec.IsSidechain && !strings.HasPrefix(rec.Message.Model, "<") {
			return rec.Message.Model, rec.Effort, parseTimestamp(rec.Timestamp)
		}
	}
	return "", "", time.Time{}
}

// ChatFile is the transcript ReadChat reads for s or its subagent agent, "" when none can be named.
func ChatFile(s *session.Session, agent string) string {
	path := transcriptPath(s)
	if agent != "" {
		return subagentFile(path, agent)
	}
	return path
}

func withTranscript(s *session.Session, agent string, read func(f *os.File, size int64, r chatReader) (Chat, error)) (Chat, error) {
	path := transcriptPath(s)
	r := chatReader{agents: subagentsByTool(path)}
	if agent != "" {
		if path = subagentFile(path, agent); path == "" {
			return Chat{}, ErrNoSubagent
		}
		r.sidechain = true
	}
	f, err := os.Open(path)
	if os.IsNotExist(err) {
		if agent != "" {
			return Chat{}, ErrNoSubagent
		}
		return Chat{Reset: true}, nil // a new session has no transcript until its first prompt
	}
	if err != nil {
		return Chat{}, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return Chat{}, err
	}
	return read(f, fi.Size(), r)
}

// chatReader converts transcript lines to chat items.
type chatReader struct {
	sidechain bool              // a subagent's transcript, whose every record is a sidechain one
	agents    map[string]string // tool_use id of an Agent call -> the subagent it started
}

// tail reads the last messages before end, a step at a time further back while it has few, so
// that a stretch of large records costs no more than reading it once.
func (r chatReader) tail(f io.ReaderAt, end int64) (Chat, error) {
	c := Chat{Start: end, End: end}
	for lo := end; lo > 0 && len(c.Items) < chatTailWanted && end-lo < chatTailMax; {
		start := lo
		// A line longer than the step has its start further back.
		for size := int64(chatTailBytes); start >= lo; size *= 4 {
			from := max(0, lo-size)
			var err error
			if start, err = lineStart(f, from, lo); err != nil {
				return Chat{}, err
			}
			if start >= lo && size >= chatTailMax {
				start = from // no line starts this far back; step over what is there
			}
		}
		items, n, err := r.read(f, start, lo)
		if err != nil {
			return Chat{}, err
		}
		if lo == end {
			c.End = start + n // a last line still being written is left for the next read
		}
		c.Items = append(items, c.Items...)
		c.Start, lo = start, start
	}
	return c, nil
}

// lineStart returns where the first line starting at or after from begins, or end if none does.
func lineStart(f io.ReaderAt, from, end int64) (int64, error) {
	if from == 0 {
		return 0, nil
	}
	buf := make([]byte, 64<<10)
	for pos := from - 1; pos < end; {
		n, err := f.ReadAt(buf[:min(int64(len(buf)), end-pos)], pos)
		if i := bytes.IndexByte(buf[:n], '\n'); i >= 0 {
			return pos + int64(i) + 1, nil
		}
		if err != nil && err != io.EOF {
			return 0, err
		}
		if n == 0 {
			break
		}
		pos += int64(n)
	}
	return end, nil
}

func (r chatReader) read(f io.ReaderAt, from, to int64) ([]ChatItem, int64, error) {
	var items []ChatItem
	n, err := scanLines(io.NewSectionReader(f, from, to-from), func(line []byte, complete bool) bool {
		if complete { // a half-written line is read again once it is whole
			items = append(items, r.items(line)...)
		}
		return true
	})
	return items, n, err
}

// items converts one transcript line; meta, bookkeeping and another thread's records give none.
func (r chatReader) items(line []byte) []ChatItem {
	var rec struct {
		Type        string `json:"type"`
		Timestamp   string `json:"timestamp"`
		IsMeta      bool   `json:"isMeta"`
		IsSidechain bool   `json:"isSidechain"`
		Message     struct {
			Content json.RawMessage `json:"content"`
		} `json:"message"`
		Attachment struct {
			Type        string          `json:"type"`
			CommandMode string          `json:"commandMode"`
			IsMeta      bool            `json:"isMeta"`
			Prompt      json.RawMessage `json:"prompt"`
			Origin      struct {
				Kind string `json:"kind"`
			} `json:"origin"`
		} `json:"attachment"`
	}
	// Most of a transcript's bytes are bookkeeping records; skip those without parsing them.
	if !bytes.Contains(line, []byte(`"type":"user"`)) && !bytes.Contains(line, []byte(`"type":"assistant"`)) &&
		!bytes.Contains(line, []byte(`"queued_command"`)) {
		return nil
	}
	if json.Unmarshal(line, &rec) != nil || rec.IsSidechain != r.sidechain {
		return nil
	}
	content := rec.Message.Content
	var str string
	switch {
	case rec.IsMeta:
		// A message that resumes a finished subagent is a meta record with a sentence around it.
		if !r.sidechain || rec.Type != "user" || json.Unmarshal(content, &str) != nil {
			return nil
		}
		sent, ok := resumeMessage(str)
		if !ok {
			return nil
		}
		content, _ = json.Marshal(sent)
	case rec.Type == "user", rec.Type == "assistant":
	case rec.Type == "attachment":
		// A message sent while Claude works is recorded only as an attachment. One sent to a
		// subagent, by the user or by the session that started it, says who it is from.
		a := rec.Attachment
		from := a.Origin.Kind == "human" || a.Origin.Kind == "coordinator"
		if a.Type != "queued_command" || (r.sidechain && !from) || (!r.sidechain && (a.CommandMode != "prompt" || a.IsMeta)) {
			return nil
		}
		rec.Type, content = "user", a.Prompt
		if json.Unmarshal(content, &str) == nil {
			if sent, ok := resumeMessage(str); ok {
				content, _ = json.Marshal(sent)
			}
		}
	default:
		return nil
	}
	var out []ChatItem
	if json.Unmarshal(content, &str) == nil {
		out = textItem(rec.Type, str)
	} else {
		var blocks []struct {
			activityBlock
			Content json.RawMessage `json:"content"`
			IsError bool            `json:"is_error"`
		}
		if json.Unmarshal(content, &blocks) != nil {
			return nil
		}
		for _, b := range blocks {
			switch b.Type {
			case "text":
				out = append(out, textItem(rec.Type, b.Text)...)
			case "image":
				out = append(out, ChatItem{Role: rec.Type, Text: "[image]"})
			case "tool_use":
				name, target := toolSummary(b.Name, b.Input)
				out = append(out, ChatItem{Role: "tool", Tool: name, Text: target, ID: b.ID, Kind: toolKind(b.Name),
					Input: clip(toolInput(b.Name, b.Input), chatResultMax), Agent: r.agents[b.ID]})
			case "tool_result":
				text, _ := userContent(b.Content)
				out = append(out, ChatItem{Role: "result", Text: clip(text, chatResultMax), ID: b.ToolUseID, Failed: b.IsError})
			}
		}
	}
	if ts := parseTimestamp(rec.Timestamp); !ts.IsZero() {
		for i := range out {
			out[i].Time = ts.UTC().Format(time.RFC3339)
		}
	}
	return out
}

// resumeMark is in every message Claude Code wraps before handing it to a subagent.
const resumeMark = "while you were working:"

// resumeMessage unwraps a message sent to a subagent: Claude Code puts a sentence saying who it
// is from before the words, and one on what to do with them after.
func resumeMessage(text string) (sent string, ok bool) {
	text = strings.TrimSpace(text)
	for _, lead := range []string{"The user sent a new message " + resumeMark, "The coordinator sent a message " + resumeMark} {
		if sent, ok = strings.CutPrefix(text, lead); ok {
			break
		}
	}
	if !ok {
		return "", false
	}
	for _, tail := range []string{"\n\nThis is how Claude Code surfaces", "\n\nAddress this before completing your current task."} {
		if i := strings.LastIndex(sent, tail); i >= 0 {
			sent = sent[:i]
			break
		}
	}
	return strings.TrimSpace(sent), true
}

// textItem drops what Claude Code injects into messages; nothing is left of a purely injected one.
func textItem(role, text string) []ChatItem {
	if role == "user" {
		if m := commandName.FindStringSubmatch(text); m != nil {
			args := commandArgs.FindStringSubmatch(text)
			text = m[1]
			if args != nil {
				text += " " + args[1]
			}
		}
		text = pastedTags.ReplaceAllString(systemReminder.ReplaceAllString(text, ""), "")
		t := strings.TrimSpace(text)
		if isNotification(t) || strings.HasPrefix(t, "<local-command-") || strings.HasPrefix(t, "Caveat:") {
			return nil
		}
	}
	if text = strings.TrimSpace(text); text == "" {
		return nil
	}
	return []ChatItem{{Role: role, Text: text}}
}

// toolKind sorts a tool into the few kinds the page draws differently.
func toolKind(name string) string {
	switch name {
	case "Read", "NotebookRead":
		return "read"
	case "Grep", "Glob", "ToolSearch", "searchTools", "describeTool":
		return "search"
	case "Edit", "MultiEdit", "Write", "NotebookEdit":
		return "edit"
	case "Bash", "REPL", "BashOutput", "KillShell", "Monitor", "TaskStop":
		return "run"
	case "WebFetch", "WebSearch":
		return "web"
	case "Agent", "Task":
		return "agent"
	}
	return "other"
}

// toolInput is what a tool was given, written the way a person would read it: the command, the
// path, the pattern, or for an edit the lines taken out and put in.
func toolInput(name string, raw json.RawMessage) string {
	var in map[string]any
	if json.Unmarshal(raw, &in) != nil || len(in) == 0 {
		return ""
	}
	str := func(key string) string {
		v, _ := in[key].(string)
		return v
	}
	where := func(s string) string {
		if p := str("path"); p != "" {
			s += "\nin " + p
		}
		if g := str("glob"); g != "" {
			s += "\nfiles " + g
		}
		return s
	}
	path := str("file_path")
	switch name {
	case "Bash", "Monitor":
		return str("command")
	case "REPL":
		return str("code")
	case "Read":
		return path
	case "Grep", "Glob":
		return where(str("pattern"))
	case "Edit":
		return path + "\n" + diffLines(str("old_string"), str("new_string"))
	case "MultiEdit":
		out := path
		edits, _ := in["edits"].([]any)
		for _, e := range edits {
			if m, ok := e.(map[string]any); ok {
				before, _ := m["old_string"].(string)
				after, _ := m["new_string"].(string)
				out += "\n" + diffLines(before, after)
			}
		}
		return out
	case "Write":
		return path + "\n" + diffLines("", str("content"))
	case "NotebookEdit":
		return str("notebook_path") + "\n" + diffLines("", str("new_source"))
	case "Agent", "Task":
		return str("prompt")
	case "WebFetch":
		return strings.TrimSpace(str("url") + "\n" + str("prompt"))
	case "WebSearch":
		return str("query")
	case "Skill":
		return strings.TrimSpace(str("skill") + " " + str("args"))
	}
	var b bytes.Buffer
	if json.Indent(&b, raw, "", "  ") != nil {
		return ""
	}
	return b.String()
}

// diffLines lists the lines that differ between before and after, "- " for those taken out and
// "+ " for those put in; lines both start or end with are left out.
func diffLines(before, after string) string {
	a, b := changedLines(before, after)
	var sb strings.Builder
	for _, l := range a {
		sb.WriteString("- " + l + "\n")
	}
	for _, l := range b {
		sb.WriteString("+ " + l + "\n")
	}
	return strings.TrimSuffix(sb.String(), "\n")
}

// changedLines returns the lines of before and of after without those both start or end with.
func changedLines(before, after string) (a, b []string) {
	a, b = session.SplitLines(before), session.SplitLines(after)
	for len(a) > 0 && len(b) > 0 && a[0] == b[0] {
		a, b = a[1:], b[1:]
	}
	for len(a) > 0 && len(b) > 0 && a[len(a)-1] == b[len(b)-1] {
		a, b = a[:len(a)-1], b[:len(b)-1]
	}
	return a, b
}

// clip cuts s to at most n bytes without splitting a character.
func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n] + "\n… (cut)"
}
