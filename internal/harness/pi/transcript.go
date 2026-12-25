package pi

import (
	"bufio"
	"encoding/json"
	"hash/fnv"
	"io"
	"os"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/thbits/naviClaude/internal/session"
)

// maxLineBytes bounds one session record; pasted files and images make big ones,
// and anything larger is skipped rather than read into memory.
const maxLineBytes = 16 << 20

// summaryMax bounds the first prompt kept as a session's summary.
const summaryMax = 300

// scanLines calls fn for every complete line of r and returns the bytes consumed
// through the last newline; an over-long line is skipped, a partial last line left unread.
func scanLines(r io.Reader, fn func(line []byte)) (int64, error) {
	br := bufio.NewReaderSize(r, 64<<10)
	var (
		consumed, pending int64
		buf               []byte
		skip              bool
	)
	for {
		chunk, err := br.ReadSlice('\n')
		pending += int64(len(chunk))
		complete := len(chunk) > 0 && chunk[len(chunk)-1] == '\n'
		switch {
		case skip:
		case len(buf)+len(chunk) > maxLineBytes:
			skip, buf = true, buf[:0]
		case complete && len(buf) == 0:
			fn(chunk[:len(chunk)-1])
		default:
			buf = append(buf, chunk...)
			if complete {
				fn(buf[:len(buf)-1])
				buf = buf[:0]
			}
		}
		if complete {
			consumed += pending
			pending, skip = 0, false
		}
		if err != nil && err != bufio.ErrBufferFull {
			if err == io.EOF {
				err = nil
			}
			return consumed, err
		}
	}
}

// rawEntry is one line of a Pi session file (format v3); the header has type "session".
type rawEntry struct {
	Type      string          `json:"type"`
	ID        string          `json:"id"`
	ParentID  string          `json:"parentId"`
	Timestamp string          `json:"timestamp"`
	CWD       string          `json:"cwd"`     // header
	Name      *string         `json:"name"`    // session_info
	ModelID   string          `json:"modelId"` // model_change
	Model     string          `json:"model"`   // usage
	Usage     *rawUsage       `json:"usage"`   // usage, compaction, branch_summary
	Message   json.RawMessage `json:"message"`
}

type rawUsage struct {
	Input       int64 `json:"input"`
	Output      int64 `json:"output"`
	CacheRead   int64 `json:"cacheRead"`
	CacheWrite  int64 `json:"cacheWrite"`
	TotalTokens int64 `json:"totalTokens"`
}

func (u *rawUsage) any() bool {
	return u != nil && (u.Input != 0 || u.Output != 0 || u.CacheRead != 0 || u.CacheWrite != 0)
}

type rawMessage struct {
	Role       string          `json:"role"` // system | user | assistant | toolResult | bashExecution
	Content    json.RawMessage `json:"content"`
	Model      string          `json:"model"`
	Usage      *rawUsage       `json:"usage"`
	StopReason string          `json:"stopReason"` // stop | length | toolUse | error | aborted
	Error      string          `json:"errorMessage"`
	ToolCallID string          `json:"toolCallId"`
	IsError    bool            `json:"isError"`
	Details    json.RawMessage `json:"details"`
}

type rawBlock struct {
	Type      string          `json:"type"` // text | thinking | toolCall
	Text      string          `json:"text"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
}

// entry is a parsed session record, reduced to what naviClaude shows.
type entry struct {
	typ, id, parent string
	ts              time.Time
	cwd             string // header
	name            *string
	model           string
	usage           *rawUsage

	role      string
	text      string // visible text of a user or assistant message
	calls     []toolCall
	stop      string
	err       string // why the reply stopped with "error"
	resultFor string // toolResult: the call it answers
	resultErr bool
	details   json.RawMessage
}

type toolCall struct {
	id, name string
	args     json.RawMessage
}

func parseEntry(line []byte) (entry, bool) {
	var raw rawEntry
	if len(line) == 0 || json.Unmarshal(line, &raw) != nil || raw.Type == "" {
		return entry{}, false
	}
	e := entry{typ: raw.Type, id: raw.ID, parent: raw.ParentID, cwd: raw.CWD, name: raw.Name, usage: raw.Usage}
	e.ts, _ = time.Parse(time.RFC3339Nano, raw.Timestamp)
	e.model = raw.ModelID
	if e.model == "" {
		e.model = raw.Model
	}
	e.model = session.PlainLine(e.model)
	if raw.Type != "message" || len(raw.Message) == 0 {
		return e, true
	}
	var msg rawMessage
	if json.Unmarshal(raw.Message, &msg) != nil {
		return e, true
	}
	e.role, e.stop, e.resultFor, e.resultErr = msg.Role, msg.StopReason, msg.ToolCallID, msg.IsError
	switch msg.Role {
	case "user":
		e.text, _ = messageContent(msg.Content)
	case "assistant":
		e.text, e.calls = messageContent(msg.Content)
		e.model, e.usage = session.PlainLine(msg.Model), msg.Usage
		if msg.StopReason == "error" {
			e.err = oneLine(msg.Error)
		}
	case "toolResult":
		e.details, e.usage = msg.Details, msg.Usage // the model calls the tool itself made
	}
	return e, true
}

// messageContent returns a message's text and tool calls; content is a string or blocks.
func messageContent(raw json.RawMessage) (string, []toolCall) {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return strings.TrimSpace(s), nil
	}
	var blocks []rawBlock
	if json.Unmarshal(raw, &blocks) != nil {
		return "", nil
	}
	var texts []string
	var calls []toolCall
	for _, b := range blocks {
		switch b.Type {
		case "text":
			if t := strings.TrimSpace(b.Text); t != "" {
				texts = append(texts, t)
			}
		case "toolCall":
			calls = append(calls, toolCall{id: b.ID, name: session.PlainLine(b.Name), args: b.Arguments})
		}
	}
	return strings.Join(texts, "\n\n"), calls
}

// meta is what polling needs from a session file, kept current by reading only appended bytes.
type meta struct {
	id, cwd       string
	name          string // latest session_info anywhere in the file, as Pi resolves it
	firstPrompt   string
	model         string
	start, lastTS time.Time
	turnStart     time.Time // latest user message
	lastAssistant time.Time
	turnEnded     bool          // the last assistant message closed its turn
	failure       string        // the error the last assistant message ended in
	tokens        int           // context fill after the last reply; 0 when unknown
	messages      int           // user and assistant messages with visible text
	pending       []pendingCall // tool calls of the last assistant message still unanswered
	prompts       []promptRec
	usage         []usageRec
}

// pendingCall is a tool call whose result is not on disk yet.
type pendingCall struct {
	id, name, target string
	agents           []session.AgentRun // set for subagent-shaped tools
}

// promptRec and usageRec feed the stats; key identifies a record copied into a fork.
type promptRec struct {
	key uint64
	ts  int64
}

type usageRec struct {
	key                                  uint64
	ts                                   int64
	input, output, cacheRead, cacheWrite int64
	model                                string
}

func recKey(id string, ts time.Time) uint64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte(id))
	_, _ = h.Write([]byte(ts.Format(time.RFC3339Nano)))
	return h.Sum64()
}

// apply folds one record into m. Slices are only ever appended or replaced, never
// written in place, so a copy of m handed to another goroutine stays valid.
func (m *meta) apply(e entry) {
	if e.ts.After(m.lastTS) && e.typ != "session" {
		m.lastTS = e.ts
	}
	switch e.typ {
	case "session":
		m.id, m.cwd, m.start = e.id, e.cwd, e.ts
	case "session_info":
		if e.name != nil {
			m.name = session.PlainLine(*e.name)
		}
	case "model_change":
		m.model = e.model
	case "compaction":
		m.tokens = 0 // unknown until the next reply
		m.addUsage(e)
	case "usage", "branch_summary":
		m.addUsage(e)
	case "message":
		m.applyMessage(e)
	}
}

func (m *meta) applyMessage(e entry) {
	switch e.role {
	case "user":
		if e.text != "" {
			m.messages++
			if m.firstPrompt == "" {
				m.firstPrompt = clip(session.PlainLine(e.text), summaryMax)
			}
		}
		m.prompts = append(m.prompts, promptRec{key: recKey(e.id, e.ts), ts: e.ts.Unix()})
		m.turnStart, m.turnEnded, m.pending, m.failure = e.ts, false, nil, ""
	case "assistant":
		if e.text != "" {
			m.messages++
		}
		if e.model != "" {
			m.model = e.model
		}
		m.lastAssistant, m.failure = e.ts, e.err
		m.turnEnded = e.stop != "toolUse" && (e.stop != "" || len(e.calls) == 0)
		// Aborted and failed replies carry zero usage; the earlier fill still holds.
		if e.usage != nil && e.usage.TotalTokens > 0 {
			m.tokens = int(e.usage.TotalTokens)
		}
		m.addUsage(e)
		m.pending = nil
		for _, c := range e.calls {
			m.pending = append(m.pending, pendingCall{id: c.id, name: c.name, target: toolTarget(c.name, c.args), agents: subagentRuns(c.name, c.args)})
		}
	case "toolResult":
		var left []pendingCall
		for _, p := range m.pending {
			if p.id != e.resultFor {
				left = append(left, p)
			}
		}
		m.pending, m.turnEnded = left, false
		m.addUsage(e)
	}
}

func (m *meta) addUsage(e entry) {
	if !e.usage.any() {
		return
	}
	model := e.model
	if model == "" {
		model = m.model
	}
	m.usage = append(m.usage, usageRec{key: recKey(e.id, e.ts), ts: e.ts.Unix(), model: model,
		input: e.usage.Input, output: e.usage.Output, cacheRead: e.usage.CacheRead, cacheWrite: e.usage.CacheWrite})
}

// clip cuts s to max runes, marking the cut.
func clip(s string, max int) string {
	if r := []rune(s); len(r) > max {
		return strings.TrimSpace(string(r[:max-1])) + "…"
	}
	return s
}

// transcripts caches per-file meta by size and mtime; each file has its own lock so
// one long first read never blocks polling of the others.
type transcripts struct {
	mu    sync.Mutex
	files map[string]*fileState
}

type fileState struct {
	mu     sync.Mutex
	size   int64
	mod    time.Time
	offset int64 // bytes folded into m, always at a line boundary
	m      meta
}

func newTranscripts() *transcripts { return &transcripts{files: map[string]*fileState{}} }

// meta returns the current meta of the session file at path; false when unreadable or headerless.
func (t *transcripts) meta(path string) (meta, bool) {
	t.mu.Lock()
	fs := t.files[path]
	if fs == nil {
		fs = &fileState{}
		t.files[path] = fs
	}
	t.mu.Unlock()

	fs.mu.Lock()
	defer fs.mu.Unlock()
	// Under the lock: an older stat than the last read would look like a replaced file.
	fi, err := os.Stat(path)
	if err != nil {
		return meta{}, false
	}
	if fs.size != fi.Size() || !fs.mod.Equal(fi.ModTime()) {
		// Session files only grow; anything else means the file was replaced.
		if fi.Size() < fs.offset || fi.Size() == fs.size {
			fs.offset, fs.m = 0, meta{}
		}
		if err := fs.read(path); err != nil {
			return meta{}, false
		}
		fs.size, fs.mod = fi.Size(), fi.ModTime()
	}
	return fs.m, fs.m.id != ""
}

func (fs *fileState) read(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err := f.Seek(fs.offset, io.SeekStart); err != nil {
		return err
	}
	n, err := scanLines(f, func(line []byte) {
		if e, ok := parseEntry(line); ok {
			fs.m.apply(e)
		}
	})
	fs.offset += n
	return err
}

// firstPrompts maps the session ids of the files read so far to their first prompt. A file
// being read right now is left out rather than waited for.
func (t *transcripts) firstPrompts() map[string]string {
	t.mu.Lock()
	files := make([]*fileState, 0, len(t.files))
	for _, fs := range t.files {
		files = append(files, fs)
	}
	t.mu.Unlock()
	out := map[string]string{}
	for _, fs := range files {
		if !fs.mu.TryLock() {
			continue
		}
		if fs.m.id != "" && fs.m.firstPrompt != "" {
			out[fs.m.id] = fs.m.firstPrompt
		}
		fs.mu.Unlock()
	}
	return out
}

// forget drops cached files that no longer exist.
func (t *transcripts) forget(keep map[string]bool) {
	t.mu.Lock()
	var gone []string
	for path := range t.files {
		if !keep[path] {
			gone = append(gone, path)
		}
	}
	t.mu.Unlock()
	for _, path := range gone {
		if _, err := os.Stat(path); os.IsNotExist(err) {
			t.mu.Lock()
			delete(t.files, path)
			t.mu.Unlock()
		}
	}
}

// doc is a whole session file in memory, for the views opened on demand.
type doc struct {
	cwd     string
	entries []entry
	index   map[string]int // entry id -> position in entries
}

func loadDoc(path string) (*doc, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	d := &doc{index: map[string]int{}}
	_, err = scanLines(f, func(line []byte) {
		e, ok := parseEntry(line)
		if !ok {
			return
		}
		if e.typ == "session" {
			d.cwd = e.cwd
			return
		}
		if e.id != "" {
			d.index[e.id] = len(d.entries)
		}
		d.entries = append(d.entries, e)
	})
	return d, err
}

// branch returns the active path, root first. Pi's leaf on load is the last entry
// in the file, and each entry names its parent.
func (d *doc) branch() []*entry {
	var out []*entry
	i := len(d.entries) - 1
	for steps := 0; i >= 0 && steps <= len(d.entries); steps++ {
		e := &d.entries[i]
		out = append(out, e)
		next, ok := d.index[e.parent]
		if e.parent == "" || !ok {
			break
		}
		i = next
	}
	for l, r := 0, len(out)-1; l < r; l, r = l+1, r-1 {
		out[l], out[r] = out[r], out[l]
	}
	return out
}

// toolTarget is the short, readable subject of a tool call: a command, path or pattern.
func toolTarget(name string, args json.RawMessage) string {
	var m map[string]json.RawMessage
	if json.Unmarshal(args, &m) != nil {
		return ""
	}
	flat := make(map[string]string, len(m))
	for k, v := range m {
		var s string
		if json.Unmarshal(v, &s) == nil {
			flat[k] = s
		}
	}
	if runs := subagentRuns(name, args); len(runs) > 0 {
		return agentNames(runs)
	}
	return targetFromArgs(name, flat)
}

// targetKeys lists, per built-in tool, the argument that says what it acts on.
var targetKeys = map[string][]string{
	"bash": {"command"}, "powershell": {"command"}, "read": {"path"}, "write": {"path"}, "edit": {"path"},
	"ls": {"path"}, "grep": {"pattern"}, "find": {"pattern"}, "codemode": {"code"},
}

func targetFromArgs(name string, args map[string]string) string {
	for _, k := range targetKeys[name] {
		if v := args[k]; v != "" {
			return oneLine(v)
		}
	}
	// An unknown tool: its first non-empty string argument, in a stable order.
	keys := make([]string, 0, len(args))
	for k := range args {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if v := strings.TrimSpace(args[k]); v != "" {
			return oneLine(v)
		}
	}
	return ""
}

// plainText drops control characters but keeps s's lines and indentation.
func plainText(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return -1
		}
		return r
	}, s)
}

func oneLine(s string) string { return clip(session.PlainLine(s), 120) }

// subagentRuns reads the agents a tool call starts when it follows the shape of Pi's
// subagent example: agent+task, or tasks[] / chain[] of them. Nil for any other tool.
func subagentRuns(name string, args json.RawMessage) []session.AgentRun {
	if !strings.Contains(strings.ToLower(name), "agent") {
		return nil
	}
	type task struct {
		Agent string `json:"agent"`
		Task  string `json:"task"`
	}
	var in struct {
		task
		Tasks []task `json:"tasks"`
		Chain []task `json:"chain"`
	}
	if json.Unmarshal(args, &in) != nil {
		return nil
	}
	list := in.Tasks
	if len(list) == 0 {
		list = in.Chain
	}
	if len(list) == 0 {
		list = []task{in.task}
	}
	var runs []session.AgentRun
	for _, t := range list {
		if t.Agent != "" {
			runs = append(runs, session.AgentRun{Name: session.PlainLine(t.Agent), Detail: oneLine(t.Task)})
		}
	}
	return runs
}

func agentNames(runs []session.AgentRun) string {
	names := make([]string, len(runs))
	for i, r := range runs {
		names[i] = r.Name
	}
	return strings.Join(names, ", ")
}
