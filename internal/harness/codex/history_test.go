package codex

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/thbits/naviClaude/internal/session"
)

func ids(list []*session.Session) []string {
	out := make([]string, len(list))
	for i, s := range list {
		out[i] = s.ID
	}
	sort.Strings(out)
	return out
}

func TestScanClosedAndAll(t *testing.T) {
	h, home := newHome(t)
	// Archived threads leave the sessions tree.
	archived := filepath.Join(home, "archived_sessions")
	if err := os.MkdirAll(archived, 0o755); err != nil {
		t.Fatal(err)
	}
	patch := rolloutOf(t, home, idPatch)
	if err := os.Rename(patch, filepath.Join(archived, filepath.Base(patch))); err != nil {
		t.Fatal(err)
	}
	// One thread is old; one is running.
	old := time.Now().Add(-48 * time.Hour)
	if err := os.Chtimes(rolloutOf(t, home, idRenamed), old, old); err != nil {
		t.Fatal(err)
	}
	closed, all, err := h.ScanClosedAndAll(24, map[string]bool{idParent: true})
	if err != nil {
		t.Fatal(err)
	}
	// Subagents (alpha, beta, child) and the exec run are not sessions.
	if want := []string{idWaiter, idRenamed, idFresh, idFork}; !reflect.DeepEqual(ids(all), sorted(want)) {
		t.Errorf("all = %v", ids(all))
	}
	if want := []string{idWaiter, idFresh, idFork}; !reflect.DeepEqual(ids(closed), sorted(want)) {
		t.Errorf("closed = %v", ids(closed))
	}
	byID := map[string]*session.Session{}
	for _, s := range all {
		byID[s.ID] = s
	}
	s := byID[idRenamed]
	if s.Status != session.StatusClosed || s.Harness != Name || s.CWD != projectDir || s.ProjectName != "app" ||
		s.GitBranch != "feat/x" || s.Version != "0.180.0" || s.Model != "gpt-6.2-astra" || s.DisplayName != "My Renamed Thread" ||
		s.SessionFile != rolloutOf(t, home, idRenamed) {
		t.Errorf("session = %+v", s)
	}
	if want := time.Date(2026, 12, 24, 19, 59, 46, 0, time.UTC); s.LastActivity.Truncate(time.Second) != want {
		t.Errorf("LastActivity = %v", s.LastActivity)
	}
	if got := byID[idFresh].Summary; got != "Reply with just: fresh" {
		t.Errorf("summary = %q", got)
	}
	// A fork's rollout starts after its base thread's history.
	if got := byID[idFork].Summary; got != "Make a one-step plan to write the word red into c.txt. Do not ask questions." {
		t.Errorf("fork summary = %q", got)
	}

	// Callers rename what they get; the cache must hand out copies.
	byID[idFresh].DisplayName = "mine"
	_, again, _ := h.ScanClosedAndAll(0, nil)
	for _, s := range again {
		if s.ID == idFresh && s.DisplayName != "Reply with fresh" {
			t.Errorf("cached session was mutated: %q", s.DisplayName)
		}
	}
	if len(again) != 5 {
		t.Errorf("without active ids: %v", ids(again))
	}
}

// A closed row is read from both ends of the rollout; it must say what the whole file says.
func TestClosedRowMatchesTheWholeRollout(t *testing.T) {
	h, home := newHome(t)
	writeLegacy(t, home)
	// A last turn far longer than the first look at the end.
	long := rolloutOf(t, home, idRenamed)
	filler := `{"timestamp":"2026-12-24T20:10:00.000Z","ordinal":99,"type":"response_item","payload":{"type":"custom_tool_call_output","call_id":"x","output":"` + strings.Repeat("y", 3*tailBytes) + `"}}`
	for range 3 {
		appendLine(t, long, filler)
	}
	appendLine(t, long, strings.Repeat("z", 100)) // not a record
	for _, f := range listRollouts(home, false) {
		var whole rolloutState
		if err := whole.read(f.path, 0, h.inherit); err != nil {
			t.Fatal(err)
		}
		got := h.parseClosed(f.path)
		if whole.meta.Subagent || whole.meta.Headless() {
			if got != nil {
				t.Errorf("%s is no session of the user's: %+v", f.id, got)
			}
			continue
		}
		if got == nil || got.ID != whole.meta.ID || got.CWD != whole.meta.CWD || got.Model != whole.model ||
			!got.LastActivity.Equal(whole.lastTS) || (whole.firstPrompt != "" && got.Summary != oneLineSummary(whole.firstPrompt)) {
			t.Errorf("%s: row %+v, whole file: model %q last %v prompt %q", f.id, got, whole.model, whole.lastTS, whole.firstPrompt)
		}
	}
}

func sorted(s []string) []string {
	out := append([]string(nil), s...)
	sort.Strings(out)
	return out
}

func TestSummaries(t *testing.T) {
	h, home := newHome(t)
	if _, _, err := h.ScanClosedAndAll(0, map[string]bool{idParent: true}); err != nil {
		t.Fatal(err)
	}
	// The live session is read by the detector, not by the history scan.
	h.Enrich(&session.Session{PaneTitle: titleOf("Ready", idParent, "")})
	sum, err := h.Summaries()
	if err != nil {
		t.Fatal(err)
	}
	if sum[idParent] != "Run the shell command: sleep 20. Then reply with just: done" || sum[idFresh] != "Reply with just: fresh" {
		t.Errorf("summaries = %v", sum)
	}
	if _, ok := sum[idAlpha]; ok {
		t.Error("a subagent has no summary")
	}
	_ = home
}

func TestLoadConversation(t *testing.T) {
	h, home := newHome(t)
	conv, err := h.LoadConversation(&session.Session{ID: idWaiter, SessionFile: rolloutOf(t, home, idWaiter)}, 0)
	if err != nil {
		t.Fatal(err)
	}
	want := []session.ConversationEntry{
		{Role: "user", Text: "spawn two sub-agents in parallel that each run the shell command: sleep 45 . then wait for them and reply done"},
		{Role: "assistant", Text: "done"},
		{Role: "user", Text: "run " + "`sleep 150`" + " as a background terminal (short yield, do not wait for it), then reply with just: started"},
		{Role: "assistant", Text: "started"},
	}
	if !reflect.DeepEqual(conv, want) {
		t.Errorf("conversation = %+v", conv)
	}
	conv, _ = h.LoadConversation(&session.Session{ID: idWaiter}, 1)
	if len(conv) != 1 || conv[0].Text != "started" {
		t.Errorf("last turn by id = %+v", conv)
	}
	// A fork shows its base thread's turns first.
	conv, _ = h.LoadConversation(&session.Session{ID: idFork}, 0)
	if len(conv) < 3 || conv[0].Text != "Reply with just: fresh" || conv[1].Text != "fresh" || conv[2].Role != "user" {
		t.Errorf("fork conversation = %+v", conv)
	}
	// A plan-mode turn has no answer besides the plan itself.
	if last := conv[len(conv)-1]; last.Role != "assistant" || !strings.HasPrefix(last.Text, "1. Write `red` to `c.txt`") {
		t.Errorf("last turn of a plan-mode thread = %+v, want the plan", last)
	}
	if _, err := h.LoadConversation(&session.Session{ID: "01a2aaaa-0000-7000-8000-000000000000"}, 0); err == nil {
		t.Error("an unknown session must be an error")
	}
}

// A fork of a fork records only its direct base, so its history is found through the chain,
// also while it is live and nobody has prompted it yet.
func TestForkOfForkInheritsWholeHistory(t *testing.T) {
	h, home := newHome(t)
	const idSecond = "01a2a9da-0000-7000-8000-000000000001"
	base := rolloutOf(t, home, idFork)
	fi, err := os.Stat(base)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(filepath.Dir(base), "rollout-2026-12-24T23-59-59-"+idSecond+".jsonl")
	meta := fmt.Sprintf(`{"timestamp":"2026-12-24T21:00:00Z","ordinal":33,"type":"session_meta","payload":{"session_id":%[1]q,"id":%[1]q,"forked_from_id":%[2]q,"timestamp":"2026-12-24T21:00:00Z","cwd":%[3]q,"originator":"codex-tui","source":"vscode","thread_source":"user","history_base":{"thread_id":%[2]q,"end_byte_offset":%[4]d}}}`,
		idSecond, idFork, projectDir, fi.Size())
	if err := os.WriteFile(path, []byte(meta+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	h.Enrich(&session.Session{PaneTitle: titleOf("Ready", idSecond, "")})
	sum, _ := h.Summaries()
	if sum[idSecond] != "Reply with just: fresh" {
		t.Errorf("live summary = %q, want the first prompt of the chain", sum[idSecond])
	}
	conv, err := h.LoadConversation(&session.Session{ID: idSecond}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(conv) != 4 || conv[0].Text != "Reply with just: fresh" || !strings.HasPrefix(conv[2].Text, "Make a one-step plan") {
		t.Errorf("conversation = %+v, want both base threads' turns", conv)
	}
}

// Codex can leave a compressed copy next to a rollout, or in its place.
func TestCompressedRolloutsAreSkipped(t *testing.T) {
	h, home := newHome(t)
	path := rolloutOf(t, home, idFresh)
	if err := os.Rename(path, path+".zst"); err != nil {
		t.Fatal(err)
	}
	if _, got, _ := h.resolveThread(idFresh); got != "" {
		t.Errorf("resolved to %q, which cannot be read", got)
	}
	_, all, _ := h.ScanClosedAndAll(0, nil)
	for _, s := range all {
		if s.ID == idFresh {
			t.Errorf("listed %+v", s)
		}
	}
	if len(h.metas) == 0 || h.metas[path+".zst"] != nil {
		t.Errorf("metas = %v", h.metas)
	}
	if _, cached := h.metas[path+".zst"]; cached {
		t.Error("the compressed file was read as a rollout")
	}
	// codex resume unpacks it again.
	if err := os.Rename(path+".zst", path); err != nil {
		t.Fatal(err)
	}
	h.threads.missed, h.threads.walked = map[string]time.Time{}, time.Time{}
	if _, got, _ := h.resolveThread(idFresh); got != path {
		t.Errorf("after unpacking: %q, want %q", got, path)
	}
}
