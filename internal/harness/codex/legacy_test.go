package codex

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/thbits/naviClaude/internal/session"
	"github.com/thbits/naviClaude/internal/stats"
)

const idLegacy = "01a2a000-0000-7000-8000-000000000001"

// legacyLines is a rollout in the "legacy" history mode, which older Codex versions wrote and
// 0.180.0 keeps for their threads. The record shapes follow codex-rs/protocol/src/protocol.rs.
var legacyLines = []string{
	`{"timestamp":"2026-12-01T09:00:00.000Z","type":"session_meta","payload":{"id":"` + idLegacy + `","timestamp":"2026-12-01T09:00:00.000Z","cwd":"/Users/me/work/app","originator":"codex_cli_rs","cli_version":"0.47.0","source":"cli","git":{"branch":"main"}}}`,
	`{"timestamp":"2026-12-01T09:00:01.000Z","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"<environment_context>x</environment_context>"}]}}`,
	`{"timestamp":"2026-12-01T09:00:01.100Z","type":"event_msg","payload":{"type":"user_message","message":"<environment_context>x</environment_context>","kind":"environment_context"}}`,
	`{"timestamp":"2026-12-01T09:00:02.000Z","type":"event_msg","payload":{"type":"user_message","message":"fix the login bug","images":[],"kind":"plain"}}`,
	`{"timestamp":"2026-12-01T09:00:02.100Z","type":"turn_context","payload":{"cwd":"/Users/me/work/app","approval_policy":"on-request","model":"gpt-5-codex"}}`,
	`{"timestamp":"2026-12-01T09:00:03.000Z","type":"event_msg","payload":{"type":"agent_message","message":"Looking.","phase":"commentary"}}`,
	`{"timestamp":"2026-12-01T09:00:04.000Z","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":1000,"cached_input_tokens":200,"output_tokens":50,"total_tokens":1050},"last_token_usage":{"input_tokens":1000,"cached_input_tokens":200,"output_tokens":50,"total_tokens":1050},"model_context_window":272000}}}`,
	`{"timestamp":"2026-12-01T09:00:04.100Z","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":1000,"cached_input_tokens":200,"output_tokens":50,"total_tokens":1050},"last_token_usage":{"input_tokens":1000,"cached_input_tokens":200,"output_tokens":50,"total_tokens":1050},"model_context_window":272000}}}`,
	`{"timestamp":"2026-12-01T09:00:05.000Z","type":"event_msg","payload":{"type":"patch_apply_end","call_id":"call_1","turn_id":"1","stdout":"","stderr":"","success":true,"changes":{"/Users/me/work/app/login.go":{"type":"update","unified_diff":"@@ -1 +1,2 @@\n-a\n+b\n+c\n","move_path":null}}}}`,
	`{"timestamp":"2026-12-01T09:00:05.100Z","type":"event_msg","payload":{"type":"patch_apply_end","call_id":"call_2","turn_id":"1","stdout":"","stderr":"no","success":false,"changes":{"/Users/me/work/app/other.go":{"type":"add","content":"x\n"}},"status":"failed"}}`,
	`{"timestamp":"2026-12-01T09:00:06.000Z","type":"event_msg","payload":{"type":"sub_agent_activity","event_id":"call_3","occurred_at_ms":1796115606000,"agent_thread_id":"` + idBeta + `","agent_path":"/root/beta","kind":"started"}}`,
	`{"timestamp":"2026-12-01T09:00:07.000Z","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":3000,"cached_input_tokens":1200,"output_tokens":80,"total_tokens":3080},"last_token_usage":{"input_tokens":2000,"cached_input_tokens":1000,"output_tokens":30,"total_tokens":2030},"model_context_window":272000}}}`,
	`{"timestamp":"2026-12-01T09:00:08.000Z","type":"event_msg","payload":{"type":"agent_message","message":"Fixed."}}`,
}

func writeLegacy(t *testing.T, home string, extra ...string) string {
	t.Helper()
	dir := filepath.Join(home, "sessions", "2026", "12", "01")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "rollout-2026-12-01T11-00-00-"+idLegacy+".jsonl")
	lines := append(append([]string(nil), legacyLines...), extra...)
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestLegacyRollout(t *testing.T) {
	h, home := newHome(t)
	path := writeLegacy(t, home)
	keepLines(t, rolloutOf(t, home, idBeta), 44) // still running

	_, all, _ := h.ScanClosedAndAll(0, nil)
	var row *session.Session
	for _, s := range all {
		if s.ID == idLegacy {
			row = s
		}
	}
	if row == nil || row.Summary != "fix the login bug" || row.Model != "gpt-5-codex" {
		t.Fatalf("row = %+v", row)
	}
	conv, err := h.LoadConversation(row, 0)
	want := []session.ConversationEntry{{Role: "user", Text: "fix the login bug"}, {Role: "assistant", Text: "Fixed."}}
	if err != nil || !reflect.DeepEqual(conv, want) {
		t.Errorf("conversation = %+v, %v", conv, err)
	}
	s := &session.Session{ID: idLegacy, SessionFile: path, PaneTitle: titleOf("Ready", idLegacy, "")}
	if m, _ := h.LoadMetrics(s); m.MessageCount != 3 || m.TokensUsed != 2030 || m.ContextLimit != 272000 {
		t.Errorf("metrics = %+v", m)
	}
	files, _ := h.LoadChangedFiles(s)
	if len(files) != 1 || files[0] != (session.ChangedFile{Path: projectDir + "/login.go", Added: 2, Removed: 1, Estimated: true}) {
		t.Errorf("files = %+v", files)
	}
	act, _ := h.LoadActivity(s)
	if len(act.AgentRuns) != 1 || act.AgentRuns[0].Name != "/root/beta" {
		t.Errorf("subagents = %+v", act.AgentRuns)
	}
}

func TestLegacyStats(t *testing.T) {
	h, home := newHome(t)
	if err := os.RemoveAll(filepath.Join(home, "sessions")); err != nil {
		t.Fatal(err)
	}
	check := func(h *Harness, want stats.Tokens) {
		t.Helper()
		st, err := h.ComputeStats(0, "all")
		if err != nil || st.Sessions != 1 || st.Prompts != 1 || st.Tokens != want {
			t.Errorf("stats = %d sessions %d prompts %+v (%v), want %+v", st.Sessions, st.Prompts, st.Tokens, err, want)
		}
		if len(st.Models) != 1 || st.Models[0].Family != "gpt-5-codex" {
			t.Errorf("models = %+v", st.Models)
		}
	}
	writeLegacy(t, home)
	check(h, stats.Tokens{Input: 1800, Output: 80, CacheRead: 1200}) // the repeated token_count counts once

	// Resumed by a version that writes usage records: its token_count repeats them.
	writeLegacy(t, home,
		`{"timestamp":"2026-12-24T09:00:00.000Z","type":"token_usage_record","payload":{"model":"gpt-5-codex","usage":{"input_tokens":100,"cached_input_tokens":0,"output_tokens":10,"total_tokens":110}}}`,
		`{"timestamp":"2026-12-24T09:00:00.100Z","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":3100,"cached_input_tokens":1200,"output_tokens":90,"total_tokens":3190},"last_token_usage":{"input_tokens":100,"cached_input_tokens":0,"output_tokens":10,"total_tokens":110}}}}`)
	check(New(Options{Home: home}), stats.Tokens{Input: 1900, Output: 90, CacheRead: 1200})
}
