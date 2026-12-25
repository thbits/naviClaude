package codex

import (
	"reflect"
	"testing"
)

func TestParseTitle(t *testing.T) {
	// Titles as tmux reported them for Codex 0.180.0.
	cases := []struct {
		title  string
		state  titleState
		prefix string
		parts  []string
	}{
		{"Ready | 01a2a9d1-4cb3-7cb3-b073-4afe4... | Run sleep 20 | app", titleReady, "01a2a9d1-4cb3-7cb3-b073-4afe4", []string{"Run sleep 20", "app"}},
		{"⠼ Working | 01a2a9d1-4cb3-7cb3-b073-4afe4... | Run sleep 20 | app", titleWorking, "01a2a9d1-4cb3-7cb3-b073-4afe4", []string{"Run sleep 20", "app"}},
		{"[ ! ] Action Required | 01a2a9d1-4cb3-7cb3-b073-4afe4... | Run sleep 20 | app", titleAction, "01a2a9d1-4cb3-7cb3-b073-4afe4", []string{"Run sleep 20", "app"}},
		{"[ . ] Action Required | 01a2a9a0-ebe0-7700-80f0-35ea1... | Create b.txt and edit a.txt", titleAction, "01a2a9a0-ebe0-7700-80f0-35ea1", []string{"Create b.txt and edit a.txt"}},
		// A fresh thread has no name yet.
		{"Ready | 01a2a9d4-0664-7d91-a47a-ded03... | app", titleReady, "01a2a9d4-0664-7d91-a47a-ded03", []string{"app"}},
		// An unnamed thread shows its whole id as the thread-title item.
		{"Ready | 01a2a99c-73e8-7083-ab22-d2721... | 01a2a99c-73e8-7083-ab22-d2721ba8bb75", titleReady, "01a2a99c-73e8-7083-ab22-d2721", nil},
		// Items in another order.
		{"Ready | Reply with just ok | app | 01a2a99c-de3a-7791-b790-d5bb7...", titleReady, "01a2a99c-de3a-7791-b790-d5bb7", []string{"Reply with just ok", "app"}},
		// Codex's default items: no run state and no id.
		{"Run sleep 10 | app", titleUnknown, "", []string{"Run sleep 10", "app"}},
		{"⠹ Run sleep 10 | app", titleWorking, "", []string{"Run sleep 10", "app"}},
		{"app", titleUnknown, "", []string{"app"}},
		{"", titleUnknown, "", nil},
	}
	for _, c := range cases {
		got := parseTitle(c.title)
		if got.state != c.state || got.idPrefix != c.prefix || !reflect.DeepEqual(got.parts, c.parts) {
			t.Errorf("parseTitle(%q) = %+v, want state %d prefix %q parts %q", c.title, got, c.state, c.prefix, c.parts)
		}
	}
}
