package ui

import (
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/muesli/termenv"
	"github.com/thbits/naviClaude/internal/session"
	"github.com/thbits/naviClaude/internal/styles"
)

// resultIDs extracts the session IDs from the search results in order.
func resultIDs(results []*session.Session) []string {
	out := make([]string, len(results))
	for i, s := range results {
		out[i] = s.ID
	}
	return out
}

// TestRunSearchStableTieOrder asserts that results with equal scores come back
// in a deterministic order (by ID, then DisplayName) on every run, despite the
// underlying scores being collected from a Go map with random iteration order.
func TestRunSearchStableTieOrder(t *testing.T) {
	// All three sessions share the same project name, so a fuzzy match on the
	// name produces identical scores -- a pure tie broken only by the tiebreaker.
	sessions := []*session.Session{
		{ID: "ccc", ProjectName: "alpha"},
		{ID: "aaa", ProjectName: "alpha"},
		{ID: "bbb", ProjectName: "alpha"},
	}

	m := NewSearch()
	m.SetSessions(sessions)
	m.Activate()
	m.input.SetValue("alpha")

	var want []string
	for run := 0; run < 50; run++ {
		m.runSearch()
		got := resultIDs(m.Results())
		if len(got) != len(sessions) {
			t.Fatalf("run %d: got %d results, want %d (%v)", run, len(got), len(sessions), got)
		}
		if run == 0 {
			want = got
			// The tiebreaker is ID ascending, so the very first run must already
			// be sorted by ID.
			expect := []string{"aaa", "bbb", "ccc"}
			if !equalStrings(want, expect) {
				t.Fatalf("tie order = %v, want %v", want, expect)
			}
			continue
		}
		if !equalStrings(got, want) {
			t.Fatalf("run %d: order = %v, want stable %v", run, got, want)
		}
	}
}

// TestRunSearchScorePriorityWithTie verifies that the stable sort still honors
// score (higher first) and only falls back to the ID tiebreaker within a score
// band.
func TestRunSearchScorePriorityWithTie(t *testing.T) {
	// "zzz" matches on summary (score 2000); the two "alpha" sessions match on
	// project name (score 3000+). The name matches must rank above the summary
	// match, and the two tied name matches must be ID-ordered.
	sessions := []*session.Session{
		{ID: "sum", ProjectName: "other", Summary: "alpha notes"},
		{ID: "n2", ProjectName: "alpha"},
		{ID: "n1", ProjectName: "alpha"},
	}

	m := NewSearch()
	m.SetSessions(sessions)
	m.Activate()
	m.input.SetValue("alpha")
	m.runSearch()

	got := resultIDs(m.Results())
	want := []string{"n1", "n2", "sum"}
	if !equalStrings(got, want) {
		t.Errorf("order = %v, want %v", got, want)
	}
}

// TestResultsEmptyQueryIsCopy verifies the empty-query path hands out a copy of
// the session list, so a caller mutating Results() cannot corrupt m.sessions.
func TestResultsEmptyQueryIsCopy(t *testing.T) {
	sessions := []*session.Session{
		{ID: "a", ProjectName: "alpha"},
		{ID: "b", ProjectName: "beta"},
	}

	m := NewSearch()
	m.SetSessions(sessions)
	m.Activate() // empty query -> results should be all sessions, as a copy

	results := m.Results()
	if len(results) != len(sessions) {
		t.Fatalf("got %d results, want %d", len(results), len(sessions))
	}

	// Mutate the returned slice in place (the documented corruption scenario).
	results[0], results[1] = results[1], results[0]

	// The source slice must be untouched.
	if sessions[0].ID != "a" || sessions[1].ID != "b" {
		t.Errorf("m.sessions corrupted by reslicing Results(): order = %s,%s", sessions[0].ID, sessions[1].ID)
	}
}

// The list shows a session's title or slug, so a search must find it by either.
func TestSearchMatchesTheShownName(t *testing.T) {
	m := NewSearch()
	m.SetSessions([]*session.Session{
		{ID: "a", ProjectName: "infra", DisplayName: "billing exporter"},
		{ID: "b", ProjectName: "infra", Slug: "quiet-otter"},
		{ID: "c", ProjectName: "infra"},
	})
	m.Activate()
	for query, want := range map[string]string{"billing": "a", "otter": "b"} {
		m.input.SetValue(query)
		m.runSearch()
		if got := resultIDs(m.Results()); !equalStrings(got, []string{want}) {
			t.Errorf("search %q = %v, want [%s]", query, got, want)
		}
	}
}

// The theme can follow the OS while an input is open.
func TestInputsFollowTheTheme(t *testing.T) {
	forceColorProfile(t)
	t.Cleanup(func() { styles.ApplyTheme(styles.Named("")) })
	typed := tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("zz")}

	s, n, r, d, sp, p := NewSearch(), NewNameInput(), NewRenameInput(), NewDirPicker(), NewSessionPicker(), NewPreview(80, 10)
	s.SetSize(40, 10)
	n.SetSize(40)
	r.SetSize(40)
	s.Activate()
	n.Activate()
	r.ActivateWithValue("name")
	d.Show("/w", nil)
	sp.Show([]string{"a"}, "")
	p.OpenSearch()
	s, _ = s.Update(typed)
	n, _ = n.Update(typed)
	d, _ = d.Update(typed)
	sp, _ = sp.Update(typed)
	p.TypeSearch(typed)

	old := termenv.TrueColor.Color(string(styles.ColorFg)).Sequence(false)
	styles.ApplyTheme(styles.Named("catppuccin-latte"))
	for name, v := range map[string]string{"search": s.View(), "name": n.View(), "rename": r.View(),
		"dir picker": d.View(), "session picker": sp.View(), "preview search": p.View()} {
		if strings.Contains(v, old) {
			t.Errorf("%s input still uses the previous theme's text color", name)
		}
	}
}

// Renaming starts from the current name, which must survive a plain Enter.
func TestRenameInputKeepsLongNames(t *testing.T) {
	long := strings.Repeat("long-name-", 30)
	m := NewRenameInput()
	m.ActivateWithValue(long)
	if got := m.Value(); got != long {
		t.Errorf("a %d-character name was cut to %d", len(long), len(got))
	}
}

func TestDetailShowsLocalStartAndEffectiveStatus(t *testing.T) {
	old := time.Local
	time.Local = time.FixedZone("test", 3*60*60)
	t.Cleanup(func() { time.Local = old })

	m := NewDetail()
	m.Show(&session.Session{ID: "a", ProjectName: "p", Status: session.StatusIdle})
	m.SetData(1, time.Date(2026, 1, 2, 10, 0, 0, 0, time.UTC))
	if v := m.View(); !strings.Contains(v, "2026-01-02 13:00:00") {
		t.Errorf("start time is not local:\n%s", v)
	}
	m.SetBackground(session.Background{Agents: 1})
	if v := m.View(); !strings.Contains(v, session.StatusActive.String()) {
		t.Errorf("a session with background work is not shown as working:\n%s", v)
	}
}
