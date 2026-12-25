package codex

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"os"
	"sort"
	"strings"
	"sync"
	"time"
)

// maxRolloutLine caps a record kept in memory; longer ones (compaction, tool output) are skipped.
const maxRolloutLine = 8 << 20

// threadMeta is the first record of a rollout: who the thread is and where it came from.
type threadMeta struct {
	ID           string // this thread
	RootID       string // the session it belongs to; a subagent's differs from ID
	CWD          string
	Branch       string
	Version      string
	Originator   string // "codex-tui" or "codex_exec"
	Source       string // "cli", "vscode" (daemon), "exec" or "subagent"
	Subagent     bool
	AgentPath    string // "/root/first" for a subagent
	ForkedFrom   string
	HistoryStart int64  // a subagent's rollout copies parent records with lower ordinals
	BaseThread   string // a fork's history lives in this thread's rollout ...
	BaseBytes    int64  // ... up to this byte offset
	Started      time.Time
}

// Headless reports whether the thread came from a scripted run.
func (m *threadMeta) Headless() bool { return m.Originator == "codex_exec" || m.Source == "exec" }

type rawMeta struct {
	ID           string          `json:"id"`
	SessionID    string          `json:"session_id"`
	Timestamp    string          `json:"timestamp"`
	CWD          string          `json:"cwd"`
	Originator   string          `json:"originator"`
	CLIVersion   string          `json:"cli_version"`
	Source       json.RawMessage `json:"source"`
	ThreadSource string          `json:"thread_source"`
	AgentPath    string          `json:"agent_path"`
	ForkedFrom   string          `json:"forked_from_id"`
	HistoryStart int64           `json:"subagent_history_start_ordinal"`
	HistoryBase  struct {
		ThreadID string `json:"thread_id"`
		EndBytes int64  `json:"end_byte_offset"`
	} `json:"history_base"`
	Git struct {
		Branch string `json:"branch"`
	} `json:"git"`
}

func (r rawMeta) meta() threadMeta {
	m := threadMeta{
		ID: r.ID, RootID: r.SessionID, CWD: r.CWD, Branch: r.Git.Branch, Version: r.CLIVersion,
		Originator: r.Originator, AgentPath: r.AgentPath, ForkedFrom: r.ForkedFrom,
		HistoryStart: r.HistoryStart, BaseThread: r.HistoryBase.ThreadID, BaseBytes: r.HistoryBase.EndBytes,
		Started: parseTime(r.Timestamp),
	}
	// source is a string for user threads and an object for subagents.
	if json.Unmarshal(r.Source, &m.Source) != nil && strings.Contains(string(r.Source), "subagent") {
		m.Source = "subagent"
	}
	m.Subagent = r.ThreadSource == "subagent" || m.Source == "subagent"
	if m.RootID == "" {
		m.RootID = m.ID
	}
	return m
}

// pendingCall is a tool call the model made that has no output yet.
type pendingCall struct {
	id     string
	tool   string
	target string
	cmd    string // the whole shell command, "" for other tools

	terminal string // background terminal a write_stdin call talks to
	poll     bool   // that call only waits for output; it types nothing
}

// subagentRun is a subagent the thread started, as its own rollout records it.
type subagentRun struct {
	threadID string
	path     string    // agent path, e.g. "/root/first", or a nickname
	running  bool      // started or messaged, with no completed or interrupted record after
	at       time.Time // when that was recorded
}

// orphan is a shell command an interrupt left running.
type orphan struct {
	cmd string
	at  time.Time // when it was interrupted
}

// fileChange sums the lines one file gained and lost across the thread's patches.
type fileChange struct {
	path           string
	added, removed int
}

// rollout guards one thread's state for the concurrent per-tick readers.
type rollout struct {
	mu sync.Mutex
	rolloutState
	basePrompt *string // first prompt a fork inherited; nil until looked up
}

// rolloutState is the state of one thread, built by reading its rollout file as it grows.
type rolloutState struct {
	size   int64
	mtime  time.Time
	offset int64 // bytes consumed; always at a line start
	first  bool  // the first record has been read

	meta          threadMeta
	firstTS       time.Time
	lastTS        time.Time
	model         string
	window        int    // model context window
	mode          string // collaboration mode of the latest turn, e.g. "plan"
	cwd           string // latest turn's working directory
	turnOpen      bool
	turnStart     time.Time
	turnEnd       string // how the latest turn ended: "complete", "aborted" or ""
	turnEndAt     time.Time
	turnError     string // the error the latest turn ended in
	pending       []pendingCall
	lastAssistant time.Time
	tokens        int // context fill after the latest model response
	messages      int
	firstPrompt   string
	subagents     []subagentRun
	terminals     map[string]time.Time // running command session id -> when last recorded so
	orphans       []orphan             // commands an interrupt left running, not yet in terminals
	commands      map[string]string    // command session id -> the command it runs
	changes       []fileChange
	changeStamp   time.Time
	usage         usageSummary
	usageOnly     bool // read only what usage needs

	events    map[usageEvent]bool // when set, collects the usage records seen
	inherited map[usageEvent]bool // the parent's, for a fork that may repeat them
}

// snapshot is the part of a rollout the per-tick readers need, copied out under the lock.
type snapshot struct {
	meta          threadMeta
	firstTS       time.Time
	lastTS        time.Time
	mtime         time.Time
	model         string
	window        int
	mode          string
	cwd           string
	turnOpen      bool
	turnStart     time.Time
	turnEnd       string
	turnEndAt     time.Time
	turnError     string
	tool, target  string
	lastAssistant time.Time
	tokens        int
	messages      int
	firstPrompt   string
	subagents     []subagentRun
	terminals     []time.Time // running background terminals, by when last recorded so
	changes       []fileChange
	changeStamp   time.Time
}

// snapshot reads whatever was appended to path since the last call and returns the
// thread's state; ok is false when the file cannot be read.
func (h *Harness) snapshot(path string) (snapshot, bool) {
	if path == "" {
		return snapshot{}, false
	}
	h.mu.Lock()
	r := h.rollouts[path]
	if r == nil {
		r = &rollout{}
		h.rollouts[path] = r
	}
	h.mu.Unlock()

	r.mu.Lock()
	defer r.mu.Unlock()
	// Under the lock: a size taken before another caller read on would look like a truncation.
	fi, err := os.Stat(path)
	if err != nil {
		h.mu.Lock()
		delete(h.rollouts, path)
		h.mu.Unlock()
		return snapshot{}, false
	}
	if fi.Size() != r.size || !fi.ModTime().Equal(r.mtime) {
		if fi.Size() < r.offset {
			r.rolloutState = rolloutState{} // truncated or replaced: start over
		}
		if err := r.read(path, 0, h.inherit); err != nil && !r.first {
			return snapshot{}, false
		}
		r.size, r.mtime = fi.Size(), fi.ModTime()
		if r.model != "" && r.window > 0 {
			h.mu.Lock()
			h.windows[r.model] = r.window
			h.mu.Unlock()
		}
	}
	return r.snap(), true
}

func (r *rolloutState) snap() snapshot {
	s := snapshot{
		meta: r.meta, firstTS: r.firstTS, lastTS: r.lastTS, mtime: r.mtime, model: r.model, window: r.window,
		mode: r.mode, cwd: r.cwd, turnOpen: r.turnOpen, turnStart: r.turnStart, turnEnd: r.turnEnd, turnEndAt: r.turnEndAt, turnError: r.turnError,
		lastAssistant: r.lastAssistant, tokens: r.tokens, messages: r.messages, firstPrompt: r.firstPrompt,
		subagents: append([]subagentRun(nil), r.subagents...), changes: append([]fileChange(nil), r.changes...),
		changeStamp: r.changeStamp,
	}
	if n := len(r.pending); n > 0 && r.turnOpen {
		s.tool, s.target = r.pending[n-1].tool, r.pending[n-1].target
	}
	for _, o := range r.orphans {
		s.terminals = append(s.terminals, o.at)
	}
	for _, at := range r.terminals {
		s.terminals = append(s.terminals, at)
	}
	return s
}

// inherit seeds a reverted thread's state: editing an earlier prompt moves the thread to a
// new rollout, and the turns before that prompt stay in the old one.
func (h *Harness) inherit(r *rolloutState) { h.inheritFrom(r, maxForkDepth) }

// revertedFrom returns the rollout a reverted thread's own one continues; ok is false when
// the history m starts from is another thread's (a fork) or there is none.
func (h *Harness) revertedFrom(m *threadMeta) (path string, ok bool) {
	if m.BaseThread == "" {
		return "", false
	}
	path = h.rolloutByID(m.BaseThread)
	base, ok := h.readMeta(path)
	return path, ok && base.ID == m.ID
}

func (h *Harness) inheritFrom(r *rolloutState, depth int) {
	path, ok := h.revertedFrom(&r.meta)
	if !ok || depth == 0 {
		return
	}
	var old rolloutState
	if old.read(path, r.meta.BaseBytes, func(o *rolloutState) { h.inheritFrom(o, depth-1) }) != nil {
		return
	}
	r.meta.Started = old.meta.Started
	r.firstTS, r.lastTS, r.lastAssistant = old.firstTS, old.lastTS, old.lastAssistant
	r.model, r.window, r.cwd, r.tokens = old.model, old.window, old.cwd, old.tokens
	r.messages, r.firstPrompt, r.subagents = old.messages, old.firstPrompt, old.subagents
	r.changes, r.changeStamp = old.changes, old.changeStamp
}

// read applies the complete lines appended since r.offset, up to byte limit when it is
// positive. seed, when set, prepares the state once the first record is known.
func (r *rolloutState) read(path string, limit int64, seed func(*rolloutState)) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err := f.Seek(r.offset, io.SeekStart); err != nil {
		return err
	}
	var rd io.Reader = f
	if limit > 0 {
		rd = io.LimitReader(f, limit-r.offset)
	}
	return scanLines(rd, func(line []byte, n int64) bool {
		r.offset += n
		if line == nil || (r.usageOnly && r.first && !usageRecord(line)) {
			return true
		}
		opening := !r.first
		r.apply(line)
		if opening && r.first && seed != nil {
			seed(r)
		}
		return true
	})
}

// scanLines calls fn (false stops) for each complete line of rd with the bytes it spanned.
// A line over maxRolloutLine is reported as nil; a trailing partial line is left unread.
func scanLines(rd io.Reader, fn func(line []byte, n int64) bool) error {
	br := bufio.NewReaderSize(rd, 256<<10)
	var buf []byte
	var n int64
	oversized := false
	for {
		chunk, err := br.ReadSlice('\n')
		n += int64(len(chunk))
		if !oversized {
			if len(buf)+len(chunk) > maxRolloutLine {
				oversized, buf = true, buf[:0]
			} else if err != nil || len(buf) > 0 {
				buf = append(buf, chunk...)
			}
		}
		switch {
		case err == nil:
			line := chunk
			if len(buf) > 0 {
				line = buf
			}
			if oversized {
				line = nil
			} else {
				line = line[:len(line)-1]
			}
			if !fn(line, n) {
				return nil
			}
			buf, n, oversized = buf[:0], 0, false
		case errors.Is(err, bufio.ErrBufferFull):
			continue
		case errors.Is(err, io.EOF):
			return nil // a partial last line is still being written
		default:
			return err
		}
	}
}

type rawRecord struct {
	Timestamp string          `json:"timestamp"`
	Ordinal   *int64          `json:"ordinal"`
	Type      string          `json:"type"`
	Payload   json.RawMessage `json:"payload"`
}

type rawUsage struct {
	Input      int64 `json:"input_tokens"`
	Cached     int64 `json:"cached_input_tokens"`
	CacheWrite int64 `json:"cache_write_input_tokens"`
	Output     int64 `json:"output_tokens"`
	Total      int64 `json:"total_tokens"`
}

// rawPayload covers the fields read from every payload type; absent ones stay zero.
type rawPayload struct {
	Type string `json:"type"`

	// event_msg
	StartedAt     int64  `json:"started_at"`
	ContextWindow int    `json:"model_context_window"`
	Mode          string `json:"collaboration_mode_kind"`
	Info          *struct {
		Total         rawUsage `json:"total_token_usage"`
		Last          rawUsage `json:"last_token_usage"`
		ContextWindow int      `json:"model_context_window"`
	} `json:"info"`
	ThreadSettings *struct {
		Model string `json:"model"`
	} `json:"thread_settings"`
	Item  *rawItem `json:"item"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error"`

	// response_item
	CallID    string          `json:"call_id"`
	Name      string          `json:"name"`
	Role      string          `json:"role"`
	Input     json.RawMessage `json:"input"`
	Output    json.RawMessage `json:"output"`
	Arguments string          `json:"arguments"`

	// turn_context and token_usage_record
	CWD   string    `json:"cwd"`
	Model string    `json:"model"`
	Usage *rawUsage `json:"usage"`

	// world_state
	Full  bool `json:"full"`
	State *struct {
		CommandSessions *struct {
			Sessions map[string]*struct {
				Status string `json:"status"`
			} `json:"sessions"`
		} `json:"command_sessions"`
	} `json:"state"`
}

type rawItem struct {
	Type    string `json:"type"`
	Phase   string `json:"phase"`
	Status  string `json:"status"`
	Content []struct {
		Text string `json:"text"`
	} `json:"content"`
	Text          string   `json:"text"` // a Plan's body
	Kind          string   `json:"kind"`
	AgentThreadID string   `json:"agent_thread_id"`
	AgentPath     string   `json:"agent_path"`
	ProcessID     string   `json:"process_id"`
	Command       []string `json:"command"`

	Changes map[string]rawChange `json:"changes"`

	// CollabAgentToolCall
	Tool           string   `json:"tool"`
	ReceiverIDs    []string `json:"receiver_thread_ids"`
	ReceiverAgents []struct {
		ThreadID string `json:"thread_id"`
		Nickname string `json:"agent_nickname"`
	} `json:"receiver_agents"`
}

type rawChange struct {
	Type     string `json:"type"`
	Diff     string `json:"unified_diff"`
	Content  string `json:"content"`
	MovePath string `json:"move_path"`
}

var legacyItemTypes = map[string]string{
	"user_message": "UserMessage", "agent_message": "AgentMessage",
	"patch_apply_end": "FileChange", "sub_agent_activity": "SubAgentActivity",
}

// legacyItem is the completed item an event of an older ("legacy") rollout stands for, nil
// for other events. Codex keeps writing such threads this way until they are migrated.
func legacyItem(event string, payload json.RawMessage) *rawItem {
	itemType := legacyItemTypes[event]
	if itemType == "" {
		return nil
	}
	var p struct {
		Message       string               `json:"message"`
		Phase         string               `json:"phase"`
		Kind          string               `json:"kind"`
		Success       bool                 `json:"success"`
		Changes       map[string]rawChange `json:"changes"`
		AgentThreadID string               `json:"agent_thread_id"`
		AgentPath     string               `json:"agent_path"`
	}
	if json.Unmarshal(payload, &p) != nil {
		return nil
	}
	switch event {
	case "user_message":
		// Early versions also logged the context they inject, marked by its kind.
		if p.Kind != "" && p.Kind != "plain" {
			return nil
		}
	case "patch_apply_end":
		if !p.Success {
			return nil
		}
	}
	return &rawItem{
		Type: itemType, Text: p.Message, Phase: p.Phase, Kind: p.Kind,
		Changes: p.Changes, AgentThreadID: p.AgentThreadID, AgentPath: p.AgentPath,
	}
}

func (it *rawItem) text() string {
	if it.Text != "" {
		return strings.TrimSpace(it.Text)
	}
	var parts []string
	for _, c := range it.Content {
		if c.Text != "" {
			parts = append(parts, c.Text)
		}
	}
	return strings.Join(parts, "\n")
}

// errorText is the readable part of a turn's error: providers wrap it in a JSON body.
func errorText(msg string) string {
	var body struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if i := strings.IndexByte(msg, '{'); i >= 0 && json.Unmarshal([]byte(msg[i:]), &body) == nil && body.Error.Message != "" {
		msg = body.Error.Message
	}
	if msg = oneLine(msg); msg == "" {
		return "unknown error"
	}
	return msg
}

func parseTime(s string) time.Time {
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return time.Time{}
	}
	return t
}

// apply folds one rollout record into the state.
func (r *rolloutState) apply(line []byte) {
	var rec rawRecord
	if json.Unmarshal(line, &rec) != nil {
		return
	}
	if !r.first {
		r.first = true
		if rec.Type == "session_meta" {
			var m rawMeta
			if json.Unmarshal(rec.Payload, &m) == nil {
				r.meta = m.meta()
			}
		}
		return
	}
	// A subagent's rollout opens with a copy of its parent's records.
	if rec.Type == "session_meta" || (rec.Ordinal != nil && *rec.Ordinal < r.meta.HistoryStart) {
		return
	}
	ts := parseTime(rec.Timestamp)
	if !ts.IsZero() {
		if r.firstTS.IsZero() {
			r.firstTS = ts
		}
		if ts.After(r.lastTS) {
			r.lastTS = ts
		}
	}
	var p rawPayload
	if json.Unmarshal(rec.Payload, &p) != nil {
		return
	}
	switch rec.Type {
	case "event_msg":
		if p.Item == nil {
			p.Item = legacyItem(p.Type, rec.Payload)
		}
		r.applyEvent(&p, ts)
	case "response_item":
		r.applyResponse(&p, ts)
	case "turn_context":
		if p.Model != "" {
			r.model = p.Model
		}
		if p.CWD != "" {
			r.cwd = p.CWD
		}
	case "token_usage_record":
		if p.Usage != nil {
			r.usage.recorded = true
			if !r.copied(usageEvent{last: *p.Usage}, ts) {
				r.usage.addTokens(ts, p.Model, *p.Usage)
			}
		}
	case "world_state":
		r.applyWorldState(&p, ts)
	}
}

func (r *rolloutState) applyEvent(p *rawPayload, ts time.Time) {
	switch p.Type {
	case "task_started":
		r.turnOpen, r.turnEnd, r.turnError, r.pending = true, "", "", nil
		r.turnStart = ts
		if p.StartedAt > 0 {
			r.turnStart = time.Unix(p.StartedAt, 0)
		}
		if p.ContextWindow > 0 {
			r.window = p.ContextWindow
		}
		r.mode = p.Mode
	case "task_complete":
		r.turnOpen, r.turnEnd, r.turnEndAt, r.pending = false, "complete", ts, nil
		if p.Error != nil {
			r.turnError = errorText(p.Error.Message)
		}
	case "turn_aborted":
		r.turnOpen, r.turnEnd, r.turnEndAt, r.pending = false, "aborted", ts, nil
	case "token_count":
		if p.Info != nil {
			if p.Info.Last.Total > 0 {
				r.tokens = int(p.Info.Last.Total)
			}
			if p.Info.ContextWindow > 0 {
				r.window = p.Info.ContextWindow
			}
			if r.copied(usageEvent{total: p.Info.Total, last: p.Info.Last}, ts) {
				r.usage.counted = p.Info.Total.Total
			} else {
				r.usage.addCount(ts, r.model, p.Info.Total.Total, p.Info.Last)
			}
		}
	case "thread_settings_applied":
		if p.ThreadSettings != nil && p.ThreadSettings.Model != "" {
			r.model = p.ThreadSettings.Model
		}
	case "item_completed", "user_message", "agent_message", "patch_apply_end", "sub_agent_activity":
		if p.Item != nil {
			r.applyItem(p.Item, ts)
		}
	}
}

func (r *rolloutState) applyItem(it *rawItem, ts time.Time) {
	switch it.Type {
	case "UserMessage":
		r.messages++
		if !r.copied(usageEvent{prompt: it.text()}, ts) {
			r.usage.addPrompt(ts)
		}
		if r.firstPrompt == "" {
			r.firstPrompt = it.text()
		}
	case "AgentMessage", "Plan": // a plan-mode turn answers with its plan alone
		r.messages++
		r.lastAssistant = ts
	case "FileChange":
		if it.Status != "" && it.Status != "completed" {
			return
		}
		paths := make([]string, 0, len(it.Changes))
		for path := range it.Changes {
			paths = append(paths, path)
		}
		sort.Strings(paths)
		for _, path := range paths {
			c := it.Changes[path]
			added, removed := 0, 0
			switch c.Type {
			case "add":
				added = countLines(c.Content)
			case "delete":
				removed = countLines(c.Content)
			default:
				added, removed = diffCounts(c.Diff)
			}
			if c.MovePath != "" {
				path = c.MovePath
			}
			r.addChange(path, added, removed)
		}
		r.changeStamp = ts
	case "SubAgentActivity":
		r.setSubagent(it.AgentThreadID, it.AgentPath, it.Kind == "started" || it.Kind == "interacted", ts)
	case "CollabAgentToolCall":
		r.applyCollab(it, ts)
	case "CommandExecution":
		// A background terminal that exits while the thread is idle leaves only this record.
		delete(r.terminals, it.ProcessID)
		delete(r.commands, it.ProcessID)
		r.commandEnded(it.Command)
	}
}

// commandEnded forgets a shell command that finished or was declined, so an
// interrupt that comes after it does not count it as still running.
func (r *rolloutState) commandEnded(argv []string) {
	if len(argv) == 0 {
		return
	}
	cmd := argv[len(argv)-1]
	for i, o := range r.orphans {
		if o.cmd == cmd {
			r.orphans = append(r.orphans[:i], r.orphans[i+1:]...)
			return
		}
	}
	for i := range r.pending {
		if r.pending[i].cmd == cmd {
			r.pending[i].cmd = ""
			return
		}
	}
}

func (r *rolloutState) addChange(path string, added, removed int) {
	for i := range r.changes {
		if r.changes[i].path == path {
			r.changes[i].added += added
			r.changes[i].removed += removed
			return
		}
	}
	r.changes = append(r.changes, fileChange{path: path, added: added, removed: removed})
}

// applyCollab follows the first multi-agent tools, which some models still use: they leave no
// SubAgentActivity, and no record when a subagent finishes (its own rollout tells).
func (r *rolloutState) applyCollab(it *rawItem, ts time.Time) {
	running := it.Tool != "close_agent"
	switch it.Tool {
	case "spawn_agent", "send_input", "resume_agent", "close_agent":
	default:
		return
	}
	for _, id := range it.ReceiverIDs {
		name := ""
		for _, agent := range it.ReceiverAgents {
			if agent.ThreadID == id {
				name = agent.Nickname
			}
		}
		r.setSubagent(id, name, running, ts)
	}
}

func (r *rolloutState) setSubagent(id, name string, running bool, ts time.Time) {
	if id == "" {
		return
	}
	for i := range r.subagents {
		if r.subagents[i].threadID == id {
			r.subagents[i].running, r.subagents[i].at = running, ts
			return
		}
	}
	r.subagents = append(r.subagents, subagentRun{threadID: id, path: name, running: running, at: ts})
}

func (r *rolloutState) applyResponse(p *rawPayload, ts time.Time) {
	switch p.Type {
	case "custom_tool_call":
		call := describeScript(rawString(p.Input))
		call.id = p.CallID
		r.nameTerminal(&call)
		r.pending = append(r.pending, call)
	case "function_call":
		call := describeFunction(p.Name, p.Arguments)
		call.id = p.CallID
		r.nameTerminal(&call)
		r.pending = append(r.pending, call)
	case "custom_tool_call_output", "function_call_output":
		for i, call := range r.pending {
			if call.id != p.CallID {
				continue
			}
			// Esc ends the call, not the command: it runs on as a background terminal.
			if call.cmd != "" && strings.HasPrefix(rawString(p.Output), "aborted by user") {
				r.orphans = append(r.orphans, orphan{call.cmd, ts})
			}
			if id := terminalID(p.Output); id != "" && call.cmd != "" {
				if r.commands == nil {
					r.commands = make(map[string]string)
				}
				r.commands[id] = call.cmd
			}
			r.pending = append(r.pending[:i], r.pending[i+1:]...)
			break
		}
	case "message":
		if p.Role == "assistant" {
			r.lastAssistant = ts
		}
	}
}

// nameTerminal shows a write_stdin call as the command its terminal runs: waiting for
// that command's output is still running it.
func (r *rolloutState) nameTerminal(call *pendingCall) {
	cmd := r.commands[call.terminal]
	if cmd == "" {
		return
	}
	if call.poll {
		call.tool, call.target = describeCommand(cmd)
		return
	}
	call.target = oneLine(cmd)
}

// terminalID is the session id a shell call reports when its command is still running, "" otherwise.
func terminalID(output json.RawMessage) string {
	var parts []struct {
		Text string `json:"text"`
	}
	if json.Unmarshal(output, &parts) != nil {
		return ""
	}
	for _, part := range parts {
		var res struct {
			SessionID json.Number `json:"session_id"`
		}
		if json.Unmarshal([]byte(part.Text), &res) == nil && res.SessionID != "" {
			return res.SessionID.String()
		}
	}
	return ""
}

// applyWorldState merges a command_sessions patch: null removes a terminal, and a
// full state replaces the set.
func (r *rolloutState) applyWorldState(p *rawPayload, ts time.Time) {
	if p.State == nil {
		return
	}
	if p.Full {
		r.terminals = nil
	}
	cs := p.State.CommandSessions
	if cs == nil {
		return
	}
	r.orphans = nil // the state lists every terminal from here on
	if r.terminals == nil {
		r.terminals = make(map[string]time.Time)
	}
	for id, s := range cs.Sessions {
		switch {
		case s == nil, s.Status != "" && s.Status != "Running":
			delete(r.terminals, id)
		case s.Status == "Running":
			r.terminals[id] = ts
		}
	}
}

// rawString decodes a JSON string, or returns the raw text when it is not one.
func rawString(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) != nil {
		return string(raw)
	}
	return s
}

func countLines(s string) int {
	if s == "" {
		return 0
	}
	n := strings.Count(s, "\n")
	if !strings.HasSuffix(s, "\n") {
		n++
	}
	return n
}

// diffCounts counts the added and removed lines of a unified diff body.
func diffCounts(diff string) (added, removed int) {
	for _, line := range strings.Split(diff, "\n") {
		switch {
		case strings.HasPrefix(line, "+++"), strings.HasPrefix(line, "---"):
		case strings.HasPrefix(line, "+"):
			added++
		case strings.HasPrefix(line, "-"):
			removed++
		}
	}
	return added, removed
}

// readMeta returns the first record of a rollout, cached since it never changes.
func (h *Harness) readMeta(path string) (*threadMeta, bool) {
	h.mu.Lock()
	m, ok := h.metas[path]
	h.mu.Unlock()
	if ok {
		return m, m != nil
	}
	m, complete := loadMeta(path)
	if !complete {
		return nil, false // missing or still being written: ask again later
	}
	h.mu.Lock()
	h.metas[path] = m
	h.mu.Unlock()
	return m, m != nil
}

// loadMeta reads a rollout's first record; complete is false while that line is unfinished.
func loadMeta(path string) (meta *threadMeta, complete bool) {
	f, err := os.Open(path)
	if err != nil {
		return nil, false
	}
	defer f.Close()
	_ = scanLines(f, func(line []byte, _ int64) bool {
		complete = true
		var rec rawRecord
		var m rawMeta
		if line == nil || json.Unmarshal(line, &rec) != nil || rec.Type != "session_meta" || json.Unmarshal(rec.Payload, &m) != nil {
			return false
		}
		if mm := m.meta(); mm.ID != "" {
			meta = &mm
		}
		return false
	})
	return meta, complete
}
