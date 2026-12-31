package analytics

import (
	"encoding/json"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/thbits/naviClaude/internal/config"
)

func TestNamesAreInTheRelay(t *testing.T) {
	data, err := os.ReadFile("../../relay/names.json")
	if err != nil {
		t.Fatal(err)
	}
	var relay struct{ Agents, Features, Settings, Errors []string }
	if err := json.Unmarshal(data, &relay); err != nil {
		t.Fatal(err)
	}
	check := func(kind, name string, known []string) {
		if !slices.Contains(known, name) {
			t.Errorf("%s %q is not in relay/names.json", kind, name)
		}
	}
	// Both ways: a name missing from the Go lists is never sent, without a word.
	same := func(kind string, sent, known []string) {
		for _, name := range sent {
			check(kind, name, known)
		}
		for _, name := range known {
			if !slices.Contains(sent, name) {
				t.Errorf("%s %q of relay/names.json is not in names.go", kind, name)
			}
		}
	}
	same("feature", texts(features), relay.Features)
	same("error", texts(errorKinds), relay.Errors)
	same("agent", agentNames, relay.Agents)
	fields := reflect.TypeFor[config.Config]()
	for i := range fields.NumField() {
		name, _, _ := strings.Cut(fields.Field(i).Tag.Get("yaml"), ",")
		if name == "analytics" {
			continue // always at its default when a report is sent
		}
		check("setting", name, relay.Settings)
	}
}

func texts[T ~string](names []T) []string {
	out := make([]string, len(names))
	for i, name := range names {
		out[i] = string(name)
	}
	return out
}

func TestDocsNameEverything(t *testing.T) {
	data, err := os.ReadFile("../../relay/names.json")
	if err != nil {
		t.Fatal(err)
	}
	var relay struct{ Agents, Features, Settings, Errors []string }
	if err := json.Unmarshal(data, &relay); err != nil {
		t.Fatal(err)
	}
	page, err := os.ReadFile("../../docs/analytics.md")
	if err != nil {
		t.Fatal(err)
	}
	var fields []string
	report := reflect.TypeFor[Report]()
	for i := range report.NumField() {
		fields = append(fields, report.Field(i).Tag.Get("json"))
	}
	// Each in its own section: some names are in more than one list.
	for heading, names := range map[string][]string{
		"## The report": append(fields, relay.Agents...),
		"### Features":  relay.Features,
		"### Settings":  relay.Settings,
		"### Errors":    relay.Errors,
	} {
		_, section, found := strings.Cut(string(page), "\n"+heading+"\n")
		if !found || len(names) == 0 {
			t.Errorf("%q: section found: %v, names to look for: %d", heading, found, len(names))
			continue
		}
		section, _, _ = strings.Cut(section, "\n#")
		for _, name := range names {
			if !strings.Contains(section, "`"+name+"`") {
				t.Errorf("docs/analytics.md does not name %q under %q", name, heading)
			}
		}
	}
}
