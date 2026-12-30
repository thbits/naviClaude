package claude

import (
	"bytes"
	"encoding/json"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/thbits/naviClaude/internal/session"
)

// Background shells and monitors often outlive the transcript tail parseActivity
// reads, and a subagent's are logged in its own transcript, so they are tallied
// from every transcript of the session, each read once and then incrementally.
// The ultracode toggle is tracked here too, since it also scrolls out of the tail.

type shellLedger struct {
	file      string
	size      int64 // bytes consumed, ending at a line boundary
	since     time.Time
	launched  map[string]bgTask    // task id -> what it is
	ended     map[string]bool      // task and tool_use ids that completed or were stopped
	workflows map[string]wfLaunch  // task id -> Workflow tool run
	ultracode bool                 // the latest ultracode toggle of the current run turned it on
	calls     map[string]toolCall  // latest Bash and Monitor calls by tool_use id, for naming a launch
	callOrder []string             // their ids, oldest first
	reading   chan struct{}        // closed when the read under way ends; only its reader touches the ledger meanwhile
	resumed   time.Time            // a subagent's transcript: when a message last started it again
	endedAt   map[string]time.Time // when each id in ended was last reported ended
	agents    map[string]bool      // Agent calls whose result is still to come, by tool_use id
}

// toolCall is what a Bash or Monitor call was asked to run.
type toolCall struct{ command, description string }

// callsKept bounds the calls a ledger remembers; a launch is reported right after its call.
const callsKept = 256

// background is the session-wide state countBackground gathers.
type background struct {
	shells, monitors int
	ultracode        bool
	workflows        []session.WorkflowRun
	agents           rosterView    // the session's subagents, by their own files
	running          []rosterAgent // those of them at work now
}

// applyTo sets what the session has running in the background. The subagents' files say which
// of them run; calls only tells of agents that have no files yet, or never get any.
func (b background) applyTo(act *session.SessionActivity, calls agentCalls) {
	act.Shells, act.Monitors, act.Ultracode, act.Workflows = b.shells, b.monitors, b.ultracode, b.workflows
	act.AgentRuns = nil
	for _, a := range b.running {
		act.AgentRuns = append(act.AgentRuns, session.AgentRun{Name: a.kind(), Detail: a.meta.Description})
	}
	act.Agents = len(act.AgentRuns)
	for _, id := range calls.tools {
		if _, filed := b.agents.byTool[id]; !filed {
			act.Agents++
		}
	}
	if len(b.agents.byTool) == 0 {
		act.Agents += calls.unnamed
	}
}

// bgTask is a background shell or Monitor launched by a tool call.
type bgTask struct {
	toolUseID string
	monitor   bool
	expires   time.Time // when a non-persistent monitor times out; zero otherwise
	at        time.Time // when it was launched
	output    string    // the file its output streams to, "" when the result names none
	call      toolCall
}

// running reports whether the task is still going, given the ids reported ended.
func (bt bgTask) running(task string, ended map[string]bool, now time.Time) bool {
	return !ended[task] && !ended[bt.toolUseID] && (!bt.monitor || bt.expires.IsZero() || now.Before(bt.expires))
}

var (
	shellMu      sync.Mutex
	shellLedgers = map[string]*shellLedger{}
)

var notificationTaskID = regexp.MustCompile(`<task-id>([^<]+)</task-id>`)

// countBackground returns the background shells, monitors and workflows still
// running in the session whose main transcript is path, launched at or after
// since, and whether that run has ultracode on.
func countBackground(path string, since time.Time) (out background) {
	out.agents = viewRoster(path, since)

	shellMu.Lock()
	defer shellMu.Unlock()
	launched := map[string]bgTask{}
	ended := map[string]bool{}
	workflows := map[string]wfLaunch{}
	ends := agentEnds{at: map[string]time.Time{}, resumed: map[string]time.Time{}}
	for i := -1; i < len(out.agents.files); i++ {
		// The roster has stat'ed each subagent's transcript when that was due; only the main one is stat'ed here.
		var l *shellLedger
		if i < 0 {
			l = updateShellLedger(path, since, nil)
		} else {
			l = updateShellLedger(out.agents.files[i].path, since, &out.agents.files[i].at)
		}
		if l == nil {
			continue
		}
		if i < 0 {
			out.ultracode = l.ultracode
		}
		for task, bt := range l.launched {
			launched[task] = bt
		}
		for task, w := range l.workflows {
			workflows[task] = w
		}
		for id := range l.ended {
			ended[id] = true
		}
		ends.add(l, i < 0)
	}
	out.running = out.agents.running(ends.over)
	now := time.Now()
	for task, bt := range launched {
		switch {
		case !bt.running(task, ended, now):
		case bt.monitor:
			out.monitors++
		default:
			out.shells++
		}
	}
	out.workflows = activeWorkflows(path, workflows, ended)
	return out
}

// activeWorkflows returns the runs not yet reported ended, oldest first.
// Callers hold shellMu.
func activeWorkflows(path string, launched map[string]wfLaunch, ended map[string]bool) []session.WorkflowRun {
	dir := strings.TrimSuffix(path, ".jsonl")
	var live []wfLaunch
	for task, w := range launched {
		if ended[task] || ended[w.toolUseID] {
			delete(wfJournals, journalPath(dir, w.runID))
		} else {
			live = append(live, w)
		}
	}
	slices.SortFunc(live, func(a, b wfLaunch) int {
		if c := a.at.Compare(b.at); c != 0 {
			return c
		}
		return strings.Compare(a.runID, b.runID)
	})
	var runs []session.WorkflowRun
	for _, w := range live {
		if run, done := workflowRun(dir, w); !done {
			runs = append(runs, run)
		}
	}
	return runs
}

// updateShellLedger reads what was appended to path since the last call; nil means path holds no
// shell of the current run. Callers hold shellMu; it is let go during the read, which can take seconds.
func updateShellLedger(path string, since time.Time, at *fileState) *shellLedger {
	for ; ; at = nil { // at is a stat just taken; after a wait the file is stat'ed again
		if at == nil {
			fi, err := os.Stat(path)
			if err != nil {
				delete(shellLedgers, path)
				return nil
			}
			at = &fileState{fi.ModTime(), fi.Size()}
		}
		if !since.IsZero() && at.mod.Before(since) {
			delete(shellLedgers, path)
			return nil
		}
		l := shellLedgers[path]
		if l != nil && l.reading != nil {
			done := l.reading
			shellMu.Unlock()
			<-done
			shellMu.Lock()
			continue
		}
		if l == nil || !l.since.Equal(since) || at.size < l.size {
			l = &shellLedger{file: path, since: since, launched: map[string]bgTask{}, ended: map[string]bool{}, workflows: map[string]wfLaunch{},
				calls: map[string]toolCall{}, endedAt: map[string]time.Time{}, agents: map[string]bool{}}
			shellLedgers[path] = l
		}
		if at.size == l.size {
			return l
		}
		done := make(chan struct{})
		l.reading = done
		shellMu.Unlock()
		n := scanAppended(path, l.size, at.size, l.addLine)
		shellMu.Lock()
		l.size += n
		l.reading = nil
		close(done)
		return l
	}
}

// readLedger returns the ledger of path as last read for the run started at since; nil while
// it was never read, belongs to another run or is being read. Callers hold shellMu.
func readLedger(path string, since time.Time) *shellLedger {
	l := shellLedgers[path]
	if l == nil || l.reading != nil || !l.since.Equal(since) {
		return nil
	}
	return l
}

func (l *shellLedger) addLine(line []byte) {
	if bytes.Contains(line, []byte(`"type":"assistant"`)) &&
		(bytes.Contains(line, []byte(`"name":"Bash"`)) || bytes.Contains(line, []byte(`"name":"Monitor"`)) ||
			bytes.Contains(line, []byte(`"name":"Agent"`)) || bytes.Contains(line, []byte(`"name":"Task"`))) {
		l.noteCalls(line)
	}
	if len(l.agents) > 0 && bytes.Contains(line, []byte(`"tool_result"`)) {
		for id := range l.agents {
			if bytes.Contains(line, []byte(id)) {
				l.agentReturned(line)
				break
			}
		}
	}
	if !bytes.Contains(line, []byte("backgroundTaskId")) && !bytes.Contains(line, []byte(`"timeoutMs"`)) &&
		!bytes.Contains(line, []byte("task-notification")) &&
		!bytes.Contains(line, []byte(`"TaskStop"`)) && !bytes.Contains(line, []byte(`"KillShell"`)) &&
		!bytes.Contains(line, []byte("ultra_effort_")) && !bytes.Contains(line, []byte("Ultracode o")) &&
		!bytes.Contains(line, []byte("local_workflow")) && !bytes.Contains(line, []byte(resumeMark)) {
		return
	}
	var rec activityRecord
	if json.Unmarshal(line, &rec) != nil {
		return
	}
	ts := parseTimestamp(rec.Timestamp)
	// An earlier run's toggle died with its process; a still-on mode is re-announced.
	currentRun := l.since.IsZero() || ts.IsZero() || !ts.Before(l.since)
	switch rec.Type {
	case "queue-operation":
		// A task stopped by hand is only queued here until the next prompt delivers it.
		var text string
		if json.Unmarshal(rec.Content, &text) == nil {
			l.notified(text, ts)
		}

	case "attachment":
		var text string
		a := rec.Attachment
		switch {
		case a == nil:
		case a.Type == "queued_command" && json.Unmarshal(a.Prompt, &text) == nil:
			l.notified(text, ts)
		case a.Type == "ultra_effort_enter" && currentRun:
			l.ultracode = true
		case a.Type == "ultra_effort_exit" && currentRun:
			l.ultracode = false
		}

	case "assistant":
		var msg activityMessage
		var blocks []activityBlock
		if json.Unmarshal(rec.Message, &msg) != nil || json.Unmarshal(msg.Content, &blocks) != nil {
			return
		}
		for _, b := range blocks {
			if b.Type == "tool_use" && (b.Name == "TaskStop" || b.Name == "KillShell") {
				var in struct {
					TaskID  string `json:"task_id"`
					ShellID string `json:"shell_id"`
				}
				_ = json.Unmarshal(b.Input, &in)
				l.end(in.TaskID, ts)
				l.end(in.ShellID, ts)
			}
		}

	case "user":
		var msg activityMessage
		if json.Unmarshal(rec.Message, &msg) != nil {
			return
		}
		text, results := userContent(msg.Content)
		if on, ok := ultracodeToggle(text); ok && currentRun {
			l.ultracode = on
		}
		if _, resumed := resumeMessage(text); resumed && rec.IsMeta && !ts.IsZero() {
			l.resumed = ts
		}
		// Tasks launched by an earlier run died with its process (e.g. a resumed session).
		if len(results) > 0 && currentRun {
			if _, task := asyncLaunch(rec.ToolUseResult); task != "" {
				l.launched[task] = bgTask{toolUseID: results[0], at: ts, output: backgroundOutput(rec.ToolUseResult), call: l.calls[results[0]]}
			} else if task, expires, ok := monitorLaunch(rec.ToolUseResult, ts); ok {
				l.launched[task] = bgTask{toolUseID: results[0], monitor: true, expires: expires, at: ts, call: l.calls[results[0]]}
			} else if task, w, ok := workflowLaunch(rec.ToolUseResult); ok {
				w.toolUseID, w.at = results[0], ts
				l.workflows[task] = w
			}
		}
		l.notified(text, ts)
	}
}

// end records that the task, shell or agent call id was reported over at at.
func (l *shellLedger) end(id string, at time.Time) {
	l.ended[id] = true
	if at.After(l.endedAt[id]) || l.endedAt[id].IsZero() {
		l.endedAt[id] = at
	}
}

// agentsKept bounds the Agent calls a ledger waits on; an abandoned turn's never get a result.
const agentsKept = 256

// agentReturned takes a tool result for the end of the agent whose call it answers, unless it
// only says the agent was started in the background: that one ends with a notification.
func (l *shellLedger) agentReturned(line []byte) {
	var rec activityRecord
	var msg activityMessage
	if json.Unmarshal(line, &rec) != nil || rec.Type != "user" || json.Unmarshal(rec.Message, &msg) != nil {
		return
	}
	_, results := userContent(msg.Content)
	background, _ := asyncLaunch(rec.ToolUseResult)
	for _, id := range results {
		if l.agents[id] {
			delete(l.agents, id)
			if !background {
				l.end(id, parseTimestamp(rec.Timestamp))
			}
		}
	}
}

// noteCalls remembers the Bash and Monitor calls of an assistant record, so the result that
// reports one backgrounded can say what it runs.
func (l *shellLedger) noteCalls(line []byte) {
	var rec activityRecord
	var msg activityMessage
	var blocks []activityBlock
	if json.Unmarshal(line, &rec) != nil || rec.Type != "assistant" ||
		json.Unmarshal(rec.Message, &msg) != nil || json.Unmarshal(msg.Content, &blocks) != nil {
		return
	}
	for _, b := range blocks {
		if b.Type == "tool_use" && b.ID != "" && isAgentTool(b.Name) {
			if len(l.agents) >= agentsKept {
				clear(l.agents)
			}
			l.agents[b.ID] = true
		}
		if b.Type != "tool_use" || b.ID == "" || (b.Name != "Bash" && b.Name != "Monitor") {
			continue
		}
		var in struct {
			Command     string `json:"command"`
			Description string `json:"description"`
		}
		_ = json.Unmarshal(b.Input, &in)
		if _, seen := l.calls[b.ID]; !seen {
			l.callOrder = append(l.callOrder, b.ID)
		}
		l.calls[b.ID] = toolCall{in.Command, in.Description}
		if len(l.callOrder) > callsKept {
			delete(l.calls, l.callOrder[0])
			l.callOrder = l.callOrder[1:]
		}
	}
}

// backgroundOutput is the file a backgrounded shell's result says its output goes to.
func backgroundOutput(raw json.RawMessage) string {
	var r struct {
		Path string `json:"backgroundOutputPath"`
	}
	_ = json.Unmarshal(raw, &r)
	return r.Path
}

// ultracodeToggle reads the /effort command's output, which lands a prompt
// before the ultra_effort attachment does.
func ultracodeToggle(text string) (on, ok bool) {
	out, found := strings.CutPrefix(strings.TrimSpace(text), "<local-command-stdout>")
	if !found {
		return false, false
	}
	out = strings.TrimSuffix(out, "</local-command-stdout>")
	switch {
	case strings.HasPrefix(out, "Ultracode on") || strings.HasSuffix(out, "· Ultracode on"):
		return true, true
	case strings.HasPrefix(out, "Ultracode off") || strings.HasSuffix(out, "· Ultracode off"):
		return false, true
	}
	return false, false
}

// notified records the tasks the <task-notification> blocks in text report
// finished; the tag may follow a system preamble. A monitor's events carry no
// status, only its final notice does.
func (l *shellLedger) notified(text string, at time.Time) {
	for _, b := range notificationBlocks(text) {
		if !strings.Contains(b, "<status>") {
			continue
		}
		if m := notificationToolUseID.FindStringSubmatch(b); m != nil {
			l.end(m[1], at)
		}
		if m := notificationTaskID.FindStringSubmatch(b); m != nil {
			l.end(m[1], at)
		}
	}
}

// agentEnds is what a session's transcripts say of subagents ending and being started again.
type agentEnds struct {
	at      map[string]time.Time // agent id or the tool_use id of its call -> when it was last reported over
	resumed map[string]time.Time // agent transcript -> when a message last resumed it
}

// add takes in one transcript's ledger; main is the session's own.
func (e agentEnds) add(l *shellLedger, main bool) {
	for id, at := range l.endedAt {
		if was, seen := e.at[id]; !seen || at.After(was) {
			e.at[id] = at
		}
	}
	if !main && !l.resumed.IsZero() {
		e.resumed[l.file] = l.resumed
	}
}

// over reports an agent a transcript says ended: by a notification, a stop, or its call's
// result. A message that resumed it after that puts it back to work.
func (e agentEnds) over(a *rosterAgent) bool {
	for _, id := range []string{a.id, a.meta.ToolUseID} {
		if at, ended := e.at[id]; ended && !e.resumed[a.file].After(at) {
			return true
		}
	}
	return false
}

// readEnds gathers agentEnds from the ledgers as last read; read is false while the session's
// own transcript was never read. It reads no file.
func readEnds(path string, files []rosterFile, since time.Time) (ends agentEnds, read bool) {
	ends = agentEnds{at: map[string]time.Time{}, resumed: map[string]time.Time{}}
	shellMu.Lock()
	defer shellMu.Unlock()
	l := readLedger(path, since)
	if l == nil {
		return ends, false
	}
	ends.add(l, true)
	for _, f := range files {
		if l := readLedger(f.path, since); l != nil {
			ends.add(l, false)
		}
	}
	return ends, true
}

// monitorLaunch reports a Monitor tool result's task id and, unless it is
// persistent, when it times out.
func monitorLaunch(raw json.RawMessage, launched time.Time) (task string, expires time.Time, ok bool) {
	if len(raw) == 0 || raw[0] != '{' {
		return "", time.Time{}, false
	}
	var r struct {
		TaskID     string `json:"taskId"`
		TimeoutMs  int64  `json:"timeoutMs"`
		Persistent *bool  `json:"persistent"`
	}
	if json.Unmarshal(raw, &r) != nil || r.TaskID == "" || r.Persistent == nil {
		return "", time.Time{}, false
	}
	if !*r.Persistent && r.TimeoutMs > 0 && !launched.IsZero() {
		expires = launched.Add(time.Duration(r.TimeoutMs) * time.Millisecond)
	}
	return r.TaskID, expires, true
}
