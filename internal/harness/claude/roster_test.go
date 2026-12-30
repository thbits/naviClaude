package claude

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/thbits/naviClaude/internal/session"
)

// agentFiles writes a subagent's transcript and meta file and returns the transcript's path.
func agentFiles(sub func(name, content string) string, id, meta string) string {
	sub("agent-"+id+".meta.json", meta)
	return sub("agent-"+id+".jsonl", `{"type":"user","isSidechain":true,"timestamp":"2026-01-02T03:04:05Z","message":{"content":"go"}}`+"\n")
}

func setAge(t *testing.T, file string, age time.Duration) {
	t.Helper()
	at := time.Now().Add(-age)
	if err := os.Chtimes(file, at, at); err != nil {
		t.Fatal(err)
	}
}

func noneOver(*rosterAgent) bool { return false }

func runs(act *session.SessionActivity) string {
	var names []string
	for _, r := range act.AgentRuns {
		names = append(names, r.Name+":"+r.Detail)
	}
	return strings.Join(names, " ")
}

// Agents a Code Mode script started leave no trace in the transcript's tail once the turn that
// started them is over; their own files still say they run.
func TestAgentsAreCountedFromTheirFiles(t *testing.T) {
	s, sub := writeSession(t, "s1", `{"type":"user","timestamp":"2026-01-02T03:04:05Z","message":{"content":"carry on"}}`,
		`{"type":"system","subtype":"turn_duration","timestamp":"2026-01-02T03:05:05Z","pendingBackgroundAgentCount":2}`)
	since := time.Now().Add(-3 * time.Hour)
	agentFiles(sub, "run1", `{"agentType":"Explore","description":"look around","toolUseId":"repl_1"}`)
	agentFiles(sub, "done1", `{"agentType":"general-purpose","description":"finished","toolUseId":"repl_2","finished":true}`)
	// Killed with its process still up: left unfinished, and silent since.
	setAge(t, agentFiles(sub, "hung1", `{"agentType":"Explore","description":"hung","toolUseId":"repl_3"}`), agentQuiet+time.Minute)
	// Left unfinished by an earlier run of the session.
	setAge(t, agentFiles(sub, "old1", `{"agentType":"Explore","description":"earlier run","toolUseId":"repl_4"}`), 4*time.Hour)
	// A workflow's agents are counted with their workflow.
	if err := os.MkdirAll(filepath.Join(subagentsDir(s.SessionFile), "workflows", "r1"), 0o700); err != nil {
		t.Fatal(err)
	}
	agentFiles(func(name, content string) string { return sub(filepath.Join("workflows", "r1", name), content) }, "wf1", `{"agentType":"Explore","description":"in a workflow"}`)

	act, err := loadActivity(s.SessionFile, since)
	if err != nil {
		t.Fatal(err)
	}
	// The turn's end said two agents were left running; the files name the one that is.
	if act.Agents != 1 || runs(act) != "Explore:look around" || !act.Background().Busy() {
		t.Fatalf("agents = %d, runs = %q", act.Agents, runs(act))
	}
	if st := session.EffectiveStatus(&session.Session{Status: session.StatusIdle}, act.Background()); st != session.StatusActive {
		t.Errorf("an idle session with a running agent is %v, want working", st)
	}
}

// An agent the transcript's tail also shows is counted once; one with no files yet is added.
func TestAgentsInTranscriptAndFilesAreCountedOnce(t *testing.T) {
	s, sub := writeSession(t, "s1", `{"type":"user","timestamp":"2026-01-02T03:04:05Z","message":{"content":"go"}}`,
		`{"type":"assistant","timestamp":"2026-01-02T03:04:06Z","message":{"content":[`+
			`{"type":"tool_use","id":"t1","name":"Agent","input":{"description":"look around"}},`+
			`{"type":"tool_use","id":"t2","name":"Agent","input":{"description":"already back"}},`+
			`{"type":"tool_use","id":"t3","name":"Agent","input":{"description":"just started"}}]}}`)
	agentFiles(sub, "run1", `{"agentType":"Explore","description":"look around","toolUseId":"t1"}`)
	// Its result is not in the transcript yet, but the agent itself is done.
	agentFiles(sub, "done1", `{"agentType":"Explore","description":"already back","toolUseId":"t2","finished":true}`)
	act, err := loadActivity(s.SessionFile, time.Time{})
	if err != nil || act.Agents != 2 || runs(act) != "Explore:look around" {
		t.Fatalf("agents = %d, runs = %q, err %v; want run1 and the call with no files yet", act.Agents, runs(act), err)
	}
}

// A finished agent a message resumed works again though its meta file still says finished,
// and an agent waiting on one of its own counts for as long as that one works.
func TestResumedAndWaitingAgentsRun(t *testing.T) {
	s, sub := writeSession(t, "s1", `{"type":"user","message":{"content":"go"}}`)
	resumed := agentFiles(sub, "back1", `{"agentType":"general-purpose","description":"round two","toolUseId":"t1","finished":true}`)
	setAge(t, strings.TrimSuffix(resumed, ".jsonl")+".meta.json", time.Minute)
	setAge(t, agentFiles(sub, "parent1", `{"agentType":"lead","description":"waits on its helper","toolUseId":"t2"}`), agentQuiet+time.Hour)
	agentFiles(sub, "child1", `{"agentType":"helper","description":"still at it","toolUseId":"t3","parentAgentId":"parent1"}`)
	// Finished a while ago and not touched since.
	done := agentFiles(sub, "done1", `{"agentType":"Explore","description":"over","toolUseId":"t4","finished":true}`)
	setAge(t, done, time.Minute)
	setAge(t, strings.TrimSuffix(done, ".jsonl")+".meta.json", time.Minute)

	act, err := loadActivity(s.SessionFile, time.Time{})
	if err != nil || act.Agents != 3 {
		t.Fatalf("agents = %d (%s), err %v; want the resumed one, the parent and its child", act.Agents, runs(act), err)
	}
	list := Subagents(s, 10)
	if len(list) != 4 || !list[0].Running || !list[1].Running || !list[2].Running || list[3].Running || list[3].ID != "done1" {
		t.Errorf("subagents = %+v", list)
	}
}

// An agent that is over is not looked at on every poll: hundreds of them must cost nothing.
func TestFinishedAgentsAreOnlyLookedAtNowAndThen(t *testing.T) {
	s, sub := writeSession(t, "s1", `{"type":"user","message":{"content":"go"}}`)
	file := agentFiles(sub, "done1", `{"agentType":"Explore","description":"over","toolUseId":"t1","finished":true}`)
	meta := strings.TrimSuffix(file, ".jsonl") + ".meta.json"
	setAge(t, file, time.Hour)
	setAge(t, meta, time.Hour)
	setAge(t, subagentsDir(s.SessionFile), time.Hour)
	if v := viewRoster(s.SessionFile, time.Time{}); len(v.running(noneOver)) != 0 || len(v.files) != 1 || v.byTool["t1"] != "done1" {
		t.Fatalf("first view = %+v", v)
	}
	// A message resumes it; its meta file is left as it was.
	if err := os.WriteFile(file, []byte(`{"type":"user","isSidechain":true,"message":{"content":"again"}}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if v := viewRoster(s.SessionFile, time.Time{}); len(v.running(noneOver)) != 0 {
		t.Fatal("a finished agent's files were stat'ed again right away")
	}
	rosterMu.Lock()
	rosters[subagentsDir(s.SessionFile)].checked = time.Now().Add(-rosterRecheck)
	rosterMu.Unlock()
	if v := viewRoster(s.SessionFile, time.Time{}); len(v.running(noneOver)) != 1 || v.running(noneOver)[0].id != "done1" {
		t.Fatalf("after the recheck: open = %+v", v.open)
	}
	// From here on it is watched, so its end shows on the next poll.
	if err := os.WriteFile(meta, []byte(`{"agentType":"Explore","description":"over","toolUseId":"t1","finished":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if v := viewRoster(s.SessionFile, time.Time{}); len(v.running(noneOver)) != 0 {
		t.Error("the resumed agent's second finish went unnoticed")
	}
}

// A running time counts from the message that last resumed the agent, not from its first start.
func TestSubagentStartIsItsLatestResume(t *testing.T) {
	s, sub := writeSession(t, "s1", `{"type":"user","message":{"content":"go"}}`)
	s.PID = os.Getpid()
	sub("agent-back1.meta.json", `{"agentType":"general-purpose","description":"round two","toolUseId":"t1"}`)
	sub("agent-back1.jsonl", strings.Join([]string{
		// Copied from the parent when the agent was started, with the time it was queued there.
		`{"type":"attachment","isSidechain":true,"timestamp":"2026-01-02T02:00:00Z","attachment":{"type":"queued_command","prompt":"an older note","origin":{"kind":"unclassified"},"isMeta":true}}`,
		`{"type":"user","isSidechain":true,"timestamp":"2026-01-02T03:04:05Z","message":{"content":"first task"}}`,
		`{"type":"assistant","isSidechain":true,"timestamp":"2026-01-02T03:10:00Z","message":{"content":[{"type":"text","text":"done"}]}}`,
		`{"type":"user","isSidechain":true,"isMeta":true,"origin":{"kind":"coordinator"},"timestamp":"2026-01-02T04:00:00Z","message":{"content":"The coordinator sent a message while you were working:\nround two\n\nAddress this before completing your current task."}}`,
		// Its own words on the way do not start it again.
		`{"type":"assistant","isSidechain":true,"timestamp":"2026-01-02T04:01:00Z","message":{"content":[{"type":"text","text":"while you were working: noted"}]}}`,
	}, "\n")+"\n")
	if got := Subagents(s, 10); len(got) != 1 || got[0].Started.Format(time.RFC3339) != "2026-01-02T03:04:05Z" {
		t.Fatalf("before the transcripts were read: %+v", got)
	}
	if _, err := loadActivity(s.SessionFile, lookupProc(s.PID).start); err != nil {
		t.Fatal(err)
	}
	if got := Subagents(s, 10); len(got) != 1 || got[0].Started.UTC().Format(time.RFC3339) != "2026-01-02T04:00:00Z" {
		t.Errorf("started = %v, want the resume", got[0].Started)
	}
}

// What a subagent was sent shows in its chat as the sender's own words.
func TestSubagentChatShowsMessagesItReceived(t *testing.T) {
	s, sub := writeSession(t, "s1",
		`{"type":"user","isMeta":true,"message":{"content":"The user sent a new message while you were working:\nnot for the main chat\n\nThis is how Claude Code surfaces it."}}`)
	sub("agent-a1.jsonl", strings.Join([]string{
		`{"type":"user","isSidechain":true,"message":{"content":"first task"}}`,
		`{"type":"attachment","isSidechain":true,"attachment":{"type":"queued_command","prompt":"from the phone","origin":{"kind":"human"},"isMeta":false,"humanTurn":true}}`,
		`{"type":"attachment","isSidechain":true,"attachment":{"type":"queued_command","prompt":"from the lead","origin":{"kind":"coordinator"},"isMeta":true}}`,
		`{"type":"attachment","isSidechain":true,"attachment":{"type":"queued_command","prompt":"background noted","origin":{"kind":"unclassified"},"isMeta":true,"forwardedIntent":"x"}}`,
		`{"type":"attachment","isSidechain":true,"attachment":{"type":"queued_command","commandMode":"task-notification","prompt":"<task-notification>x</task-notification>","origin":{"kind":"task-notification"}}}`,
		`{"type":"user","isSidechain":true,"isMeta":true,"origin":{"kind":"human"},"timestamp":"2026-01-02T04:00:00Z","message":{"content":"The user sent a new message while you were working:\nwake up\n\nand do this\n\nThis is how Claude Code surfaces messages the user sends mid-turn."}}`,
		`{"type":"user","isSidechain":true,"isMeta":true,"origin":{"kind":"coordinator"},"message":{"content":"The coordinator sent a message while you were working:\nround two\n\nAddress this before completing your current task."}}`,
		`{"type":"user","isSidechain":true,"isMeta":true,"message":{"content":"some other meta record"}}`,
	}, "\n")+"\n")
	c, err := ReadChat(s, "a1", -1)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, it := range c.Items {
		if it.Role != "user" {
			t.Errorf("item %+v is not a user item", it)
		}
		got = append(got, it.Text)
	}
	want := []string{"first task", "from the phone", "from the lead", "wake up\n\nand do this", "round two"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("items = %q\nwant    %q", got, want)
	}
	if c.Items[3].Time != "2026-01-02T04:00:00Z" {
		t.Errorf("time = %q", c.Items[3].Time)
	}
	if main, _ := ReadChat(s, "", -1); len(main.Items) != 0 {
		t.Errorf("main chat = %+v, want the meta record left out", main.Items)
	}
}

// agentNotice is the notification the main session gets when a background agent ends.
func agentNotice(at, id, toolUse, status string) string {
	return `{"type":"user","timestamp":"` + at + `","message":{"content":"<task-notification><task-id>` + id + `</task-id><tool-use-id>` + toolUse +
		`</tool-use-id><status>` + status + `</status><summary>Agent ` + status + `</summary></task-notification>"}}`
}

// A stopped agent's meta file is never marked finished, and none written before 2.1.301 is.
// What the transcripts say of its end decides then, or an idle session would show as working.
func TestAgentsTheTranscriptSaysEndedDoNotRun(t *testing.T) {
	s, sub := writeSession(t, "s1",
		`{"type":"assistant","timestamp":"2026-01-02T03:00:00Z","message":{"content":[`+
			`{"type":"tool_use","id":"t1","name":"Agent","input":{"description":"in the foreground"}},`+
			`{"type":"tool_use","id":"t2","name":"Agent","input":{"description":"in the background"}},`+
			`{"type":"tool_use","id":"t3","name":"Task","input":{"description":"killed"}},`+
			`{"type":"tool_use","id":"t4","name":"Agent","input":{"description":"stopped by the model"}}]}}`,
		// A foreground agent is over when its call returns.
		`{"type":"user","timestamp":"2026-01-02T03:05:00Z","message":{"content":[{"type":"tool_result","tool_use_id":"t1","content":"done"}]},"toolUseResult":{"status":"completed","agentId":"fore1"}}`,
		// A background one only reports that it started; it is over when a notification says so.
		`{"type":"user","timestamp":"2026-01-02T03:05:01Z","message":{"content":[{"type":"tool_result","tool_use_id":"t2","content":"launched"}]},"toolUseResult":{"isAsync":true,"status":"async_launched","agentId":"back1"}}`,
		`{"type":"user","timestamp":"2026-01-02T03:05:02Z","message":{"content":[{"type":"tool_result","tool_use_id":"t3","content":"launched"}]},"toolUseResult":{"isAsync":true,"status":"async_launched","agentId":"kill1"}}`,
		`{"type":"user","timestamp":"2026-01-02T03:05:03Z","message":{"content":[{"type":"tool_result","tool_use_id":"t4","content":"launched"}]},"toolUseResult":{"isAsync":true,"status":"async_launched","agentId":"stop1"}}`,
		agentNotice("2026-01-02T03:06:00Z", "kill1", "t3", "killed"),
		`{"type":"assistant","timestamp":"2026-01-02T03:07:00Z","message":{"content":[{"type":"tool_use","id":"t9","name":"TaskStop","input":{"task_id":"stop1"}}]}}`,
		`{"type":"system","subtype":"turn_duration","timestamp":"2026-01-02T03:08:00Z"}`,
	)
	// None of these meta files carries a finished mark.
	agentFiles(sub, "fore1", `{"agentType":"Explore","description":"in the foreground","toolUseId":"t1"}`)
	agentFiles(sub, "back1", `{"agentType":"Explore","description":"in the background","toolUseId":"t2"}`)
	agentFiles(sub, "kill1", `{"agentType":"Explore","description":"killed","toolUseId":"t3"}`)
	agentFiles(sub, "stop1", `{"agentType":"Explore","description":"stopped by the model","toolUseId":"t4"}`)
	// Nothing ties this one to a call, so nothing could ever say it ended.
	agentFiles(sub, "loose1", `{"agentType":"Explore","description":"no call id"}`)

	act, err := loadActivity(s.SessionFile, time.Time{})
	if err != nil || act.Agents != 1 || runs(act) != "Explore:in the background" {
		t.Fatalf("agents = %d, runs = %q, err %v; want only the background agent nobody reported over", act.Agents, runs(act), err)
	}
	list := Subagents(s, 10)
	if len(list) != 5 || list[0].ID != "back1" || !list[0].Running || list[1].Running {
		t.Errorf("subagents = %+v", list)
	}

	// Its notification arrives: the session has nothing running and is idle again.
	f, err := os.OpenFile(s.SessionFile, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(agentNotice("2026-01-02T03:09:00Z", "back1", "t2", "completed") + "\n"); err != nil {
		t.Fatal(err)
	}
	f.Close()
	act, err = loadActivity(s.SessionFile, time.Time{})
	if err != nil || act.Agents != 0 || act.Background().Busy() {
		t.Fatalf("after the last agent ended: agents = %d (%s), err %v", act.Agents, runs(act), err)
	}
	if st := session.EffectiveStatus(&session.Session{Status: session.StatusIdle}, act.Background()); st != session.StatusIdle {
		t.Errorf("an idle session whose agents all ended is %v", st)
	}
}

// An agent reported over works again once a message resumes it, until it is reported over again.
func TestAnEndedAgentRunsAgainOnlyWhileResumed(t *testing.T) {
	resume := func(at string) string {
		return `{"type":"user","isSidechain":true,"isMeta":true,"timestamp":"` + at + `","message":{"content":"The coordinator sent a message while you were working:\nmore\n\nAddress this before completing your current task."}}` + "\n"
	}
	s, sub := writeSession(t, "s1", agentNotice("2026-01-02T03:06:00Z", "again1", "t1", "completed"))
	file := agentFiles(sub, "again1", `{"agentType":"Explore","description":"round two","toolUseId":"t1"}`)
	count := func() int {
		t.Helper()
		act, err := loadActivity(s.SessionFile, time.Time{})
		if err != nil {
			t.Fatal(err)
		}
		return act.Agents
	}
	if n := count(); n != 0 {
		t.Fatalf("an agent reported over counts as %d", n)
	}
	add := func(path, line string) {
		t.Helper()
		f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if _, err := f.WriteString(line); err != nil {
			t.Fatal(err)
		}
	}
	add(file, resume("2026-01-02T04:00:00Z"))
	if n := count(); n != 1 {
		t.Fatalf("resumed after its end: agents = %d, want 1", n)
	}
	add(s.SessionFile, agentNotice("2026-01-02T04:30:00Z", "again1", "t1", "killed")+"\n")
	if n := count(); n != 0 {
		t.Errorf("killed after the resume: agents = %d, want 0", n)
	}
}
