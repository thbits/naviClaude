package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/thbits/naviClaude/internal/session"
)

// Claude-only output keeps its columns; the AGENT column appears with the first other agent.
func TestAgentColumnOnlyWithAnotherAgent(t *testing.T) {
	const claudeHeader = "PANE  TARGET  NAME  STATUS  PROJECT  BRANCH  MODEL  LAST  ID"
	header := func(agents []agentInfo) string {
		var buf bytes.Buffer
		if err := writeAgentsTable(&buf, agents, time.Now()); err != nil {
			t.Fatal(err)
		}
		return strings.Join(strings.Fields(strings.SplitN(buf.String(), "\n", 2)[0]), "  ")
	}
	a, b := ag("%1", stIdle), ag("%2", stWorking)
	if got := header([]agentInfo{a, b}); got != claudeHeader {
		t.Errorf("unstamped rows: header = %q, want %q", got, claudeHeader)
	}
	a.Harness, b.Harness = "claude", "claude"
	if got := header([]agentInfo{a, b}); got != claudeHeader {
		t.Errorf("Claude rows: header = %q, want %q", got, claudeHeader)
	}

	b.Harness = "codex"
	var buf bytes.Buffer
	if err := writeAgentsTable(&buf, []agentInfo{a, b}, time.Now()); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	if got := strings.Fields(lines[0]); len(got) < 3 || got[2] != "AGENT" {
		t.Errorf("mixed header = %q, want AGENT third", lines[0])
	}
	if got := strings.Fields(lines[1]); got[2] != "claude" {
		t.Errorf("claude row = %q", lines[1])
	}
	if got := strings.Fields(lines[2]); got[2] != "codex" {
		t.Errorf("codex row = %q", lines[2])
	}
}

// Codex and Pi ids start with the time, so sessions of the same minute share 8 characters.
func TestShortIDNamesOneSession(t *testing.T) {
	ids := []string{
		"01a2aa10-4845-7715-ba38-47b515e4e0bc", "01a2aa10-4832-74bc-a3c4-af456557a1cf",
		"01a2aa0d-2f48-76dd-a018-b7a2a438a6be", "7c9e6679-7425-40de-944b-e07fc1f90ae7",
	}
	var agents []agentInfo
	for i, id := range ids {
		a := ag(fmt.Sprintf("%%%d", i), stIdle)
		a.ID = id
		agents = append(agents, a)
	}
	// One session open in two panes cannot be told apart by id at any length.
	agents = append(agents, agents[3])
	for i, want := range []string{"01a2aa10-484", "01a2aa10-483", "01a2aa0d", "7c9e6679"} {
		got := shortID(ids[i], agents)
		if got != want {
			t.Errorf("shortID(%s) = %q, want %q", ids[i], got, want)
		}
		if a, err := resolveTarget(agents[:4], got); err != nil || a.ID != ids[i] {
			t.Errorf("target %q resolves to %q, %v", got, a.ID, err)
		}
	}
	if got := shortID("", agents); got != "-" {
		t.Errorf("no id = %q", got)
	}
}

func TestAgentsJSONCarriesHarness(t *testing.T) {
	a := ag("%1", stIdle)
	a.Harness = "pi"
	var buf bytes.Buffer
	if err := writeAgentsJSON(&buf, []agentInfo{a}); err != nil {
		t.Fatal(err)
	}
	var out []map[string]any
	if err := json.Unmarshal(buf.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out[0]["harness"] != "pi" {
		t.Errorf("harness = %v, want pi", out[0]["harness"])
	}
}

func TestDescribeBackgroundUsesHarnessTerms(t *testing.T) {
	if got := describeBackground(session.Background{Agents: 2, Shells: 1}); got != "2 agents, 1 shell" {
		t.Errorf("Claude words = %q", got)
	}
	bg := session.Background{Agents: 1, Shells: 2, Terms: session.Terms{Agent: "subagent", Shell: "background terminal"}}
	if got := describeBackground(bg); got != "1 subagent, 2 background terminals" {
		t.Errorf("Codex words = %q", got)
	}
}
