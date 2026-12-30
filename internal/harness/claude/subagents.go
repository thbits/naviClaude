package claude

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/thbits/naviClaude/internal/session"
)

// A session's subagents each write a transcript, agent-<id>.jsonl, and a small meta file next to
// it under <transcript without .jsonl>/subagents. A workflow's agents live in a directory of their own.

// subagentID allows letters, digits and dashes only, so an id can never name another directory.
var subagentID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{0,79}$`)

func subagentsDir(transcript string) string {
	return filepath.Join(strings.TrimSuffix(transcript, ".jsonl"), "subagents")
}

// subagentFile returns the transcript of subagent id, "" when the id is malformed.
func subagentFile(transcript, id string) string {
	if transcript == "" || !subagentID.MatchString(id) {
		return ""
	}
	return filepath.Join(subagentsDir(transcript), "agent-"+id+".jsonl")
}

// Subagent is one subagent of a session, running or finished.
type Subagent struct {
	ID           string
	Type         string // the agent type it was started as, e.g. "Explore"
	Description  string
	Running      bool
	Started      time.Time // when it started, or was last resumed with a message
	LastActivity time.Time
	Tool, Target string // what a running one is doing now
}

type subagentMeta struct {
	AgentType     string `json:"agentType"`
	Description   string `json:"description"`
	ToolUseID     string `json:"toolUseId"`
	ParentAgentID string `json:"parentAgentId"`
	Finished      bool   `json:"finished"`
}

const (
	rosterRecheck = 5 * time.Second  // how often agents that are over are looked at again
	agentQuiet    = 30 * time.Minute // an agent silent this long is taken for dead, however it was left
	finishSlack   = 5 * time.Second  // a transcript this much newer than its finished mark was resumed
	dirSettle     = 3 * time.Second  // a directory changed this recently is listed afresh every time
)

// fileState is the part of a stat that tells one version of a file from the next.
type fileState struct {
	mod  time.Time
	size int64
}

// rosterAgent is one subagent's files as last looked at.
type rosterAgent struct {
	id, file string
	at       fileState // of the transcript
	metaAt   fileState
	meta     subagentMeta
	hasMeta  bool
	first    time.Time // of the transcript's first record; zero until asked for
}

// roster is what is known of one session's subagents, kept from poll to poll so that an
// agent that is over costs nothing until its transcript is written to again.
type roster struct {
	dirMod  time.Time
	checked time.Time // when every agent was last looked at
	agents  map[string]*rosterAgent
	byTool  map[string]string // Agent tool_use id -> subagent id; replaced, never changed
	stale   bool              // a meta file was read since byTool was built
}

var (
	rosterMu sync.Mutex
	rosters  = map[string]*roster{} // by subagents directory
)

// unfinished reports that the agent's files do not say it is over: it was never marked
// finished, or its transcript went on after the mark, as when a message resumes it.
func (a *rosterAgent) unfinished() bool {
	return a.hasMeta && (!a.meta.Finished || a.at.mod.After(a.metaAt.mod.Add(finishSlack)))
}

// watched reports whether the agent is looked at on every poll rather than now and then.
func (a *rosterAgent) watched(now time.Time) bool {
	if !a.hasMeta {
		return now.Sub(a.at.mod) < time.Minute // its meta file may still be on its way
	}
	return a.unfinished() && now.Sub(a.at.mod) < agentQuiet
}

// look stats the agent's transcript, and its meta file when that may have changed with it.
func (a *rosterAgent) look(metaToo bool) (metaRead bool) {
	if fi, err := os.Stat(a.file); err == nil {
		at := fileState{fi.ModTime(), fi.Size()}
		metaToo = metaToo || at != a.at
		a.at = at
	}
	if !metaToo {
		return false
	}
	path := strings.TrimSuffix(a.file, ".jsonl") + ".meta.json"
	fi, err := os.Stat(path)
	if err != nil {
		return false
	}
	if at := (fileState{fi.ModTime(), fi.Size()}); at != a.metaAt {
		a.metaAt = at
		var m subagentMeta
		data, err := os.ReadFile(path)
		a.hasMeta = err == nil && json.Unmarshal(data, &m) == nil
		a.meta = m
		return true
	}
	return false
}

// rosterView is a session's subagents after one pass over their files.
type rosterView struct {
	dir    string
	at     time.Time
	files  []rosterFile      // every agent's transcript as last stat'ed
	byTool map[string]string // Agent tool_use id -> subagent id, for every agent with a meta file
	open   []rosterAgent     // the agents of this run whose files do not say they are over
}

type rosterFile struct {
	path string
	at   fileState
}

// viewRoster brings the roster of the session at path up to date and reports it. since is
// when the session's process started (zero if unknown): agents of an earlier run are over.
func viewRoster(path string, since time.Time) rosterView {
	dir := subagentsDir(path)
	now := time.Now()
	rosterMu.Lock()
	defer rosterMu.Unlock()
	di, err := os.Stat(dir)
	if err != nil {
		delete(rosters, dir)
		return rosterView{}
	}
	r := rosters[dir]
	if r == nil {
		r = &roster{agents: map[string]*rosterAgent{}}
		rosters[dir] = r
	}
	v := rosterView{dir: dir, at: now}
	looked := map[string]bool{}
	seen := func(a *rosterAgent, metaToo bool) {
		r.stale = a.look(metaToo) || r.stale
		looked[a.id] = true
	}
	// A new agent changes the directory; a meta file may follow its transcript by a moment.
	if !di.ModTime().Equal(r.dirMod) || now.Sub(di.ModTime()) < dirSettle {
		r.dirMod = di.ModTime()
		r.list(dir, seen)
	}
	all := now.Sub(r.checked) >= rosterRecheck
	if all {
		r.checked = now
	}
	v.files = make([]rosterFile, 0, len(r.agents))
	for _, a := range r.agents {
		if w := a.watched(now); !looked[a.id] && (w || all) {
			seen(a, w)
		}
		v.files = append(v.files, rosterFile{a.file, a.at})
	}
	if r.stale {
		r.byTool, r.stale = map[string]string{}, false
		for id, a := range r.agents {
			if a.hasMeta && a.meta.ToolUseID != "" {
				r.byTool[a.meta.ToolUseID] = id
			}
		}
	}
	v.byTool = r.byTool
	for _, a := range r.agents {
		// Without the id of the call that started it, nothing in a transcript can tell that it ended.
		if a.unfinished() && a.meta.ToolUseID != "" && (since.IsZero() || !a.at.mod.Before(since)) {
			v.open = append(v.open, *a)
		}
	}
	return v
}

// running returns the agents at work now, oldest first: those not over that were neither
// reported ended (over says so) nor silent for long, unless one they started is still at work.
func (v rosterView) running(over func(a *rosterAgent) bool) []rosterAgent {
	byID := make(map[string]*rosterAgent, len(v.open))
	for i := range v.open {
		byID[v.open[i].id] = &v.open[i]
	}
	var out []rosterAgent
	alive := map[string]bool{}
	for i := range v.open {
		if a := &v.open[i]; v.at.Sub(a.at.mod) < agentQuiet {
			// An agent waiting on one of its own stays quiet for as long as that one works.
			for ; a != nil && !alive[a.id] && !over(a); a = byID[a.meta.ParentAgentID] {
				alive[a.id] = true
				out = append(out, *a)
			}
		}
	}
	if len(out) == 0 {
		return nil
	}
	rosterMu.Lock()
	if r := rosters[v.dir]; r != nil {
		for i := range out {
			if a := r.agents[out[i].id]; a != nil {
				if a.first.IsZero() {
					a.first = firstTimestamp(a.file)
				}
				out[i].first = a.first
			}
		}
	}
	rosterMu.Unlock()
	slices.SortFunc(out, func(a, b rosterAgent) int {
		if c := a.first.Compare(b.first); c != 0 {
			return c
		}
		return strings.Compare(a.id, b.id)
	})
	return out
}

// list reads the directory: agents new to the roster are looked at, vanished ones dropped.
func (r *roster) list(dir string, seen func(a *rosterAgent, metaToo bool)) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	present := make(map[string]bool, len(entries)/2)
	for _, e := range entries {
		id, ok := strings.CutPrefix(e.Name(), "agent-")
		id, ok2 := strings.CutSuffix(id, ".jsonl")
		if !ok || !ok2 || !subagentID.MatchString(id) {
			continue
		}
		present[id] = true
		if r.agents[id] == nil {
			r.agents[id] = &rosterAgent{id: id, file: filepath.Join(dir, e.Name())}
			seen(r.agents[id], true)
		}
	}
	for id := range r.agents {
		if !present[id] {
			delete(r.agents, id)
			r.stale = true
		}
	}
}

// startScan bounds how far into a transcript an agent's own first record is looked for.
const startScan = 200

// firstTimestamp is when the agent with this transcript started: the time of its prompt. Records
// before it are copies of the parent's queued messages, which keep their old times.
func firstTimestamp(file string) time.Time {
	var first, prompt time.Time
	if f, err := os.Open(file); err == nil {
		lines := 0
		_, _ = scanLines(f, func(line []byte, complete bool) bool {
			var rec struct {
				Type      string `json:"type"`
				IsMeta    bool   `json:"isMeta"`
				Timestamp string `json:"timestamp"`
			}
			if !complete || json.Unmarshal(line, &rec) != nil {
				return complete
			}
			t := parseTimestamp(rec.Timestamp)
			if first.IsZero() {
				first = t
			}
			if rec.Type == "user" && !rec.IsMeta {
				prompt = t
			}
			lines++
			return prompt.IsZero() && lines < startScan
		})
		f.Close()
	}
	if prompt.IsZero() {
		return first
	}
	return prompt
}

// agentKind is the name an agent is shown under.
func (a *rosterAgent) kind() string {
	if a.meta.AgentType != "" {
		return a.meta.AgentType
	}
	return "agent"
}

// subagentsByTool maps the tool_use id of each Agent call of the session to the subagent it
// started, so a chat can link the call to that subagent's own chat.
func subagentsByTool(transcript string) map[string]string {
	if transcript == "" {
		return nil
	}
	return viewRoster(transcript, time.Time{}).byTool
}

// Subagents lists up to limit subagents of s, running ones first, then the most recently active.
func Subagents(s *session.Session, limit int) []Subagent {
	path := transcriptPath(s)
	if path == "" {
		return nil
	}
	var since time.Time
	if s.PID > 0 {
		since = lookupProc(s.PID).start
	}
	v := viewRoster(path, since)
	running := map[string]bool{}
	// Until the transcripts are read nothing says which agents ended, so none is taken to run.
	if ends, read := readEnds(path, v.files, since); read {
		for _, a := range v.running(ends.over) {
			running[a.id] = true
		}
	}

	rosterMu.Lock()
	r := rosters[subagentsDir(path)]
	var out []Subagent
	var files []fileState
	if r != nil {
		for id, a := range r.agents {
			out = append(out, Subagent{ID: id, Type: session.Printable(a.kind()), Description: session.Printable(a.meta.Description),
				Running: running[id], LastActivity: a.at.mod})
		}
		slices.SortFunc(out, func(a, b Subagent) int {
			if a.Running != b.Running {
				if a.Running {
					return -1
				}
				return 1
			}
			if c := b.LastActivity.Compare(a.LastActivity); c != 0 {
				return c
			}
			return strings.Compare(a.ID, b.ID)
		})
		if len(out) > limit {
			out = out[:limit]
		}
		for i := range out {
			a := r.agents[out[i].ID]
			if a.first.IsZero() {
				a.first = firstTimestamp(a.file)
			}
			out[i].Started = a.first
			files = append(files, a.at)
		}
	}
	rosterMu.Unlock()

	for i := range out {
		file := subagentFile(path, out[i].ID)
		if at := lastResume(file, since); at.After(out[i].Started) {
			out[i].Started = at
		}
		if out[i].Running {
			out[i].Tool, out[i].Target = subagentNow(file, files[i])
		}
	}
	return out
}

// toolsNow caches the tool each running subagent waits on, until its transcript changes.
var toolsNow = struct {
	sync.Mutex
	by map[string]toolNow
}{by: map[string]toolNow{}}

type toolNow struct {
	at           fileState
	tool, target string
}

// subagentNow is the tool a running subagent waits on, read from its transcript's tail.
func subagentNow(file string, at fileState) (tool, target string) {
	toolsNow.Lock()
	defer toolsNow.Unlock()
	if c, hit := toolsNow.by[file]; hit && c.at == at {
		return c.tool, c.target
	}
	data, truncated, err := readActivityTail(file, activityTailBytes)
	if err != nil {
		return "", ""
	}
	act, _, _ := parseThread(data, truncated, time.Time{}, true)
	tool, target = session.Printable(act.Tool), session.Printable(act.Target)
	toolsNow.by[file] = toolNow{at, tool, target}
	return tool, target
}
