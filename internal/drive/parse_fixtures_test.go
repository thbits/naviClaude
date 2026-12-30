package drive

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

type wantOption struct {
	Key, Label, Description string
	Cursor                  bool
	Checked                 *bool
	TextInput               bool `json:"text_input"`
}

type wantDialog struct {
	Kind, Title, Detail, Question string
	Options                       []wantOption
	Multi, Truncated              bool
	Tabs                          []string
	ActiveTab                     string `json:"active_tab"`
	FromAgent                     string `json:"from_agent"`
	CanAmend                      bool   `json:"can_amend"`
}

func fixture(t testing.TB, name string) string {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name + ".txt")
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// expected.json is the reference parser; we drop rule boilerplate and also read the plan text off screen.
func TestFixturesMatchReference(t *testing.T) {
	raw, err := os.ReadFile("testdata/expected.json")
	if err != nil {
		t.Fatal(err)
	}
	var want map[string]*wantDialog
	if err := json.Unmarshal(raw, &want); err != nil {
		t.Fatal(err)
	}
	squeeze := func(s string) string { return strings.Join(strings.Fields(s), " ") }
	for name, w := range want {
		name = strings.TrimSuffix(name, ".txt")
		plain := fixture(t, name)
		if b, err := os.ReadFile("testdata/" + name + ".ansi.txt"); err == nil {
			plain = string(b)
		}
		d := parseDialog(newScreen(plain))
		if (d == nil) != (w == nil) {
			t.Errorf("%s: parsed %v, want %v", name, d != nil, w != nil)
			continue
		}
		if d == nil {
			continue
		}
		if d.kind != w.Kind {
			t.Errorf("%s: kind %q want %q", name, d.kind, w.Kind)
		}
		if squeeze(d.question) != squeeze(w.Question) {
			t.Errorf("%s: question %q want %q", name, d.question, w.Question)
		}
		if d.kind == "plan" {
			if !strings.Contains(d.detail, "planned") {
				t.Errorf("%s: plan text %q", name, d.detail)
			}
		} else if squeeze(d.detail) != squeeze(strings.ReplaceAll(w.Detail, "/permissions to update rules", "")) {
			t.Errorf("%s: detail %q want %q", name, squeeze(d.detail), squeeze(w.Detail))
		}
		if d.title != w.Title && w.Kind != "question" {
			t.Errorf("%s: title %q want %q", name, d.title, w.Title)
		}
		if len(d.options) != len(w.Options) {
			t.Errorf("%s: %d options want %d", name, len(d.options), len(w.Options))
			continue
		}
		for i, o := range d.options {
			x := w.Options[i]
			if o.key != x.Key || o.label != x.Label || o.desc != x.Description || o.cursor != x.Cursor ||
				(x.Checked != nil && o.checked != *x.Checked) || (x.TextInput && !o.text) {
				t.Errorf("%s: option %d = %+v want %+v", name, i, o, x)
			}
		}
		if d.truncated != w.Truncated || d.canAmend != w.CanAmend || d.fromAgent != w.FromAgent ||
			strings.Join(d.tabs, "|") != strings.Join(w.Tabs, "|") || (w.ActiveTab != "" && d.active != w.ActiveTab) {
			t.Errorf("%s: trunc %v/%v amend %v/%v agent %q/%q tabs %q/%q active %q/%q", name, d.truncated, w.Truncated,
				d.canAmend, w.CanAmend, d.fromAgent, w.FromAgent, d.tabs, w.Tabs, d.active, w.ActiveTab)
		}
	}
}
