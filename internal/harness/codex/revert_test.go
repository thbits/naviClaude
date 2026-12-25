package codex

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/thbits/naviClaude/internal/harness"
	"github.com/thbits/naviClaude/internal/session"
)

const idRevert = "01a2aa3c-c55d-74b0-ada5-af8ed4d40335" // rollout id of the file a revert wrote

// failFresh ends another turn of idFresh in an API error, and returns where the thread stood before.
func failFresh(t *testing.T, home string) (path string, keep int64) {
	t.Helper()
	path = rolloutOf(t, home, idFresh)
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	appendLine(t, path, `{"timestamp":"2026-12-24T21:35:25.900Z","ordinal":18,"type":"event_msg","payload":{"type":"task_started","turn_id":"01a2a9fa-f4c7-7413-8b83-2f86e3fa62b6","started_at":1798148125,"model_context_window":258400,"collaboration_mode_kind":"default"}}`)
	appendLine(t, path, `{"timestamp":"2026-12-24T21:35:25.901Z","ordinal":19,"type":"event_msg","payload":{"type":"item_completed","item":{"type":"UserMessage","content":[{"type":"text","text":"the prompt before the edit"}]}}}`)
	appendLine(t, path, `{"timestamp":"2026-12-24T21:35:25.926Z","ordinal":20,"type":"event_msg","payload":{"type":"task_complete","error":{"message":"bad request for test"}}}`)
	return path, fi.Size()
}

// revertTo writes the rollout "thread/revert" starts (header as captured from Codex 0.180.0)
// and the edited prompt's turn; base is the rollout id it continues.
func revertTo(t *testing.T, home, dir, rolloutID, base string, keep int64) string {
	t.Helper()
	dir = filepath.Join(home, "sessions", filepath.FromSlash(dir))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "rollout-2026-12-25T00-47-19-"+idFresh+"_"+rolloutID+".jsonl")
	lines := []string{
		fmt.Sprintf(`{"timestamp":"2026-12-24T22:47:19.147Z","ordinal":18,"type":"session_meta","payload":{"session_id":%[1]q,"id":%[1]q,"timestamp":"2026-12-24T22:47:19.133Z","cwd":%[2]q,"originator":"codex-tui","cli_version":"0.180.0","source":"vscode","thread_source":"user","history_mode":"paginated","history_base":{"thread_id":%[3]q,"end_ordinal_exclusive":18,"end_byte_offset":%[4]d}}}`, idFresh, projectDir, base, keep),
		`{"timestamp":"2026-12-24T22:47:19.159Z","ordinal":19,"type":"event_msg","payload":{"type":"thread_settings_applied","thread_settings":{"model":"gpt-6.2-astra"}}}`,
		`{"timestamp":"2026-12-24T22:47:20.000Z","ordinal":20,"type":"event_msg","payload":{"type":"task_started","started_at":1798152440,"model_context_window":258400,"collaboration_mode_kind":"default"}}`,
		`{"timestamp":"2026-12-24T22:47:20.100Z","ordinal":21,"type":"event_msg","payload":{"type":"item_completed","item":{"type":"UserMessage","content":[{"type":"text","text":"the edited prompt"}]}}}`,
		`{"timestamp":"2026-12-24T22:47:21.000Z","ordinal":22,"type":"event_msg","payload":{"type":"item_completed","item":{"type":"FileChange","status":"completed","changes":{"/Users/me/work/app/new.txt":{"type":"add","content":"one\n"}}}}}`,
		`{"timestamp":"2026-12-24T22:47:22.000Z","ordinal":23,"type":"event_msg","payload":{"type":"item_completed","item":{"type":"AgentMessage","content":[{"type":"Text","text":"edited answer"}],"phase":"final_answer"}}}`,
		`{"timestamp":"2026-12-24T22:47:22.100Z","ordinal":24,"type":"event_msg","payload":{"type":"token_count","info":{"last_token_usage":{"total_tokens":99999},"model_context_window":258400}}}`,
		`{"timestamp":"2026-12-24T22:47:22.200Z","ordinal":25,"type":"event_msg","payload":{"type":"task_complete"}}`,
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestRolloutIDs(t *testing.T) {
	for name, want := range map[string][2]string{
		"rollout-2026-12-24T22-56-28-" + idFresh + ".jsonl":                  {idFresh, idFresh},
		"rollout-2026-12-24T22-56-28-" + idFresh + ".jsonl.zst":              {}, // nothing here can read it
		"rollout-2026-12-25T00-47-19-" + idFresh + "_" + idRevert + ".jsonl": {idFresh, idRevert},
		"rollout-2026-12-25T00-47-19-x_" + idRevert + ".jsonl":               {},
		"rollout-2026-12-25T00-47-19.jsonl":                                  {},
		"notes-" + idFresh + ".jsonl":                                        {},
	} {
		if thread, rollout := rolloutIDs(name); thread != want[0] || rollout != want[1] {
			t.Errorf("rolloutIDs(%q) = %q %q, want %q", name, thread, rollout, want)
		}
	}
}

// Editing an earlier prompt keeps the thread id and moves the thread to a new file, in the
// directory of the day of the edit.
func TestRevertedThreadReadsItsNewRollout(t *testing.T) {
	h, home, env := hookSetup(t)
	_, keep := failFresh(t, home)
	path := revertTo(t, home, "2027/02/03", idRevert, idFresh, keep)

	s := &session.Session{PaneTitle: env.list[1].Title, Args: "codex"}
	h.Enrich(s)
	if s.ID != idFresh || s.SessionFile != path {
		t.Fatalf("session %q reads %q, want the new rollout", s.ID, s.SessionFile)
	}
	act, _ := h.LoadActivity(s)
	if act.Failure != "" || act.TokensUsed != 99999 || !act.TurnEnded {
		t.Errorf("activity = %+v", act)
	}
	st, _ := h.LiveState(harness.LiveQuery{PaneID: "%1", SessionID: idFresh, PID: os.Getpid()})
	if st.Status != harness.StatusIdle || st.Failed != nil {
		t.Errorf("live state = %+v failed %+v", st, st.Failed)
	}
	// The turns before the edited prompt still belong to the thread; the dropped one does not.
	m, _ := h.LoadMetrics(s)
	if m.MessageCount != 4 || m.StartTime.UTC().Format(time.DateTime) != "2026-12-24 20:56:28" {
		t.Errorf("metrics = %+v", m)
	}
	files, _ := h.LoadChangedFiles(s)
	if want := []session.ChangedFile{{Path: projectDir + "/new.txt", Added: 1, Estimated: true}}; !reflect.DeepEqual(files, want) {
		t.Errorf("files = %+v", files)
	}
	sum, _ := h.Summaries()
	if sum[idFresh] != "Reply with just: fresh" {
		t.Errorf("live summary = %q", sum[idFresh])
	}
	conv, err := h.LoadConversation(s, 0)
	want := []session.ConversationEntry{
		{Role: "user", Text: "Reply with just: fresh"}, {Role: "assistant", Text: "fresh"},
		{Role: "user", Text: "the edited prompt"}, {Role: "assistant", Text: "edited answer"},
	}
	if err != nil || !reflect.DeepEqual(conv, want) {
		t.Errorf("conversation = %+v, %v", conv, err)
	}
}

// The new rollout is noticed although the thread's old one is known and still there.
func TestRevertIsNoticedWhileRunning(t *testing.T) {
	h, home := newHome(t)
	old, keep := failFresh(t, home)
	s := &session.Session{PaneTitle: titleOf("Ready", idFresh, "")}
	if h.Enrich(s); s.SessionFile != old {
		t.Fatalf("before the edit: %q", s.SessionFile)
	}
	path := revertTo(t, home, time.Now().Format("2006/01/02"), idRevert, idFresh, keep)
	h.threads.checked = time.Now().Add(-2 * missRetry)
	if h.Enrich(s); s.SessionFile != path {
		t.Errorf("after the edit it still reads %q", s.SessionFile)
	}
	// "codex archive" moves both files.
	archive := filepath.Join(home, "archived_sessions")
	if err := os.MkdirAll(archive, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{old, path} {
		if err := os.Rename(p, filepath.Join(archive, filepath.Base(p))); err != nil {
			t.Fatal(err)
		}
	}
	h.Enrich(s)
	if h.Enrich(s); s.SessionFile != filepath.Join(archive, filepath.Base(path)) {
		t.Errorf("after archiving: %q", s.SessionFile)
	}
}

func TestRevertedThreadIsOneSession(t *testing.T) {
	h, home := newHome(t)
	_, keep := failFresh(t, home)
	path := revertTo(t, home, "2027/02/03", idRevert, idFresh, keep)
	_, all, _ := h.ScanClosedAndAll(0, nil)
	rows := 0
	for _, s := range all {
		if s.ID != idFresh {
			continue
		}
		rows++
		if s.SessionFile != path || s.Summary != "Reply with just: fresh" || s.LastActivity.UTC().Format(time.TimeOnly) != "22:47:22" {
			t.Errorf("row = %+v", s)
		}
	}
	if rows != 1 {
		t.Errorf("%d rows for one thread", rows)
	}
	// A live thread is not a closed session, whichever of its files is looked at.
	_, all, _ = h.ScanClosedAndAll(0, map[string]bool{idFresh: true})
	for _, s := range all {
		if s.ID == idFresh {
			t.Errorf("the live thread is listed as closed: %+v", s)
		}
	}
	st, err := h.ComputeStats(0, "all")
	if err != nil || st.Sessions != 7 || st.Prompts != 17 {
		t.Errorf("stats: %d sessions %d prompts, want 7 and 17 (%v)", st.Sessions, st.Prompts, err)
	}
}

// A second edit continues the rollout of the first one, and a fork can start from either.
func TestRevertChainAndForkOfRevert(t *testing.T) {
	h, home := newHome(t)
	_, keep := failFresh(t, home)
	first := revertTo(t, home, "2027/02/03", idRevert, idFresh, keep)
	fi, err := os.Stat(first)
	if err != nil {
		t.Fatal(err)
	}
	const idAgain = "01a2aa4d-0000-7000-8000-000000000001"
	second := revertTo(t, home, "2027/02/04", idAgain, idRevert, fi.Size())
	s := &session.Session{PaneTitle: titleOf("Ready", idFresh, "")}
	h.Enrich(s)
	if s.SessionFile != second {
		t.Fatalf("reads %q, want the newest rollout", s.SessionFile)
	}
	if m, _ := h.LoadMetrics(s); m.MessageCount != 6 {
		t.Errorf("messages = %d, want 6", m.MessageCount)
	}
	if conv, _ := h.LoadConversation(s, 0); len(conv) != 6 {
		t.Errorf("conversation = %+v", conv)
	}

	const idForked = "01a2aa4e-0000-7000-8000-000000000001"
	data, err := os.ReadFile(second)
	if err != nil {
		t.Fatal(err)
	}
	head := strings.Replace(strings.SplitAfter(string(data), "\n")[0], fmt.Sprintf(`"session_id":%[1]q,"id":%[1]q`, idFresh), fmt.Sprintf(`"session_id":%[1]q,"id":%[1]q`, idForked), 1)
	fork := filepath.Join(filepath.Dir(second), "rollout-2027-02-04T10-00-00-"+idForked+".jsonl")
	if err := os.WriteFile(fork, []byte(head), 0o644); err != nil {
		t.Fatal(err)
	}
	if conv, _ := h.LoadConversation(&session.Session{ID: idForked, SessionFile: fork}, 0); len(conv) != 4 || conv[3].Text != "edited answer" {
		t.Errorf("fork conversation = %+v, want the history up to the first edit", conv)
	}
}

// An embedded TUI keeps the thread's earlier rollout open next to the new one.
func TestRevertedEmbeddedThreadIsStillOneThread(t *testing.T) {
	h, home := newHome(t)
	old, keep := failFresh(t, home)
	path := revertTo(t, home, "2027/02/03", idRevert, idFresh, keep)
	h.env = &fakeEnv{open: map[int][]string{7: {old, path}}}
	id, got := h.identify(&session.Session{PID: 7, PaneTitle: "app", Args: "codex --no-daemon", CWD: projectDir})
	if id != idFresh || got != path {
		t.Errorf("identified as %q %q", id, got)
	}
}
