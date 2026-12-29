package codex

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/thbits/naviClaude/internal/usage"
)

func limitsLine(ts, limits string) string {
	return `{"timestamp":"` + ts + `","type":"event_msg","payload":{"type":"token_count","info":null,"rate_limits":` + limits + `}}`
}

const planLimits = `{"limit_id":"codex","primary":{"used_percent":41.4,"window_minutes":299,"resets_at":1900000000},"secondary":{"used_percent":78,"window_minutes":10080,"resets_at":1900400000},"plan_type":"plus"}`

func TestReadUsageFromRollouts(t *testing.T) {
	h, home := newHome(t)
	if r := h.ReadUsage(); r.HasNumbers() {
		t.Fatalf("captured rollouts carry no limits, got %+v", r)
	}
	path := rolloutOf(t, home, idFresh)
	appendLine(t, path, limitsLine("2027-01-01T10:00:00.000Z", planLimits))
	// Neither another model's allowance nor an empty record replaces the plan's limits.
	appendLine(t, path, limitsLine("2027-01-01T10:01:00.000Z", `{"limit_id":"other","primary":{"used_percent":99}}`))
	appendLine(t, path, limitsLine("2027-01-01T10:02:00.000Z", `{"limit_id":"codex","primary":null}`))
	r := h.ReadUsage()
	if r.Plan != "ChatGPT Plus" || len(r.Windows) != 2 || !r.ReadAt.Equal(time.Date(2027, 1, 1, 10, 0, 0, 0, time.UTC)) {
		t.Fatalf("report = %+v", r)
	}
	if a, b := r.Windows[0], r.Windows[1]; a.Label != "5h" || a.Percent != 41.4 || a.ResetsAt.Unix() != 1900000000 || a.Length != 299*time.Minute || b.Label != "week" {
		t.Errorf("windows = %+v", r.Windows)
	}
}

func TestReadUsageTakesTheNewerSource(t *testing.T) {
	h, home := newHome(t)
	h.usagePath = filepath.Join(t.TempDir(), "u.json")
	appendLine(t, rolloutOf(t, home, idFresh), limitsLine("2027-01-01T10:00:00.000Z", planLimits))
	saved := usage.Report{ReadAt: time.Date(2027, 1, 1, 11, 0, 0, 0, time.UTC), Windows: []usage.Window{{Label: "5h", Percent: 50}}}
	if err := usage.Save(h.usagePath, saved); err != nil {
		t.Fatal(err)
	}
	if r := h.ReadUsage(); len(r.Windows) != 1 || r.Windows[0].Percent != 50 {
		t.Errorf("report = %+v, want the later app server answer", r)
	}
}

func TestWindowLabel(t *testing.T) {
	for minutes, want := range map[int64]string{300: "5h", 299: "5h", 10080: "week", 10079: "week", 1440: "1d", 43200: "month", 0: "limit"} {
		if got := windowLabel(minutes); got != want {
			t.Errorf("windowLabel(%d) = %q, want %q", minutes, got, want)
		}
	}
}

// fakeServer is a codex whose app server answers account/read and account/rateLimits/read.
func fakeServer(t *testing.T, account, limits string) *Harness {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "codex")
	script := `#!/bin/sh
[ "$1" = app-server ] || exit 1
while read -r line; do
  case "$line" in
    *'"initialize"'*) echo '{"method":"account/updated","params":{}}'; echo '{"id":0,"result":{}}' ;;
    *'"account/read"'*) echo '{"id":1,` + account + `}' ;;
    *'"account/rateLimits/read"'*) echo '{"id":2,` + limits + `}' ;;
  esac
done
`
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	h := New(Options{Home: t.TempDir(), Command: bin})
	h.usagePath = filepath.Join(t.TempDir(), "u.json")
	return h
}

func TestRefreshUsageAsksTheAppServer(t *testing.T) {
	h := fakeServer(t, `"result":{"account":{"type":"chatgpt","planType":"team"},"requiresOpenaiAuth":true}`,
		`"result":{"rateLimits":{"limitId":"codex","primary":{"usedPercent":12,"windowDurationMins":300,"resetsAt":1900000000},"planType":"team","individualLimit":{"unit":"usd","used":"4.50","limit":"20","remainingPercent":77,"resetsAt":1900000000}}}`)
	r, err := h.RefreshUsage(context.Background())
	if err != nil || r.Login != usage.LoggedIn || r.Plan != "ChatGPT Team" || len(r.Windows) != 1 || r.Windows[0].Percent != 12 {
		t.Fatalf("report = %+v, err = %v", r, err)
	}
	if r.Extra == nil || r.Extra.Used != 4.5 || r.Extra.Limit != 20 || r.Extra.Unit != "USD" {
		t.Errorf("extra = %+v", r.Extra)
	}
	if saved := h.ReadUsage(); len(saved.Windows) != 1 {
		t.Errorf("the answer was not kept: %+v", saved)
	}
}

func TestRefreshUsageLoginStates(t *testing.T) {
	refused := `"error":{"code":-32600,"message":"usage unavailable"}`
	for name, tc := range map[string]struct {
		account string
		want    usage.Login
		err     string
	}{
		"logged out": {`"result":{"account":null,"requiresOpenaiAuth":true}`, usage.LoggedOut, ""},
		"API key":    {`"result":{"account":{"type":"apiKey"},"requiresOpenaiAuth":true}`, usage.NoPlan, ""},
		"gateway":    {`"result":{"account":null,"requiresOpenaiAuth":false}`, usage.NoPlan, ""},
		"plan error": {`"result":{"account":{"type":"chatgpt"},"requiresOpenaiAuth":true}`, usage.LoggedIn, "usage unavailable"},
	} {
		h := fakeServer(t, tc.account, refused)
		_ = usage.Save(h.usagePath, usage.Report{ReadAt: time.Now(), Windows: []usage.Window{{Label: "5h"}}})
		r, err := h.RefreshUsage(context.Background())
		if r.Login != tc.want || (err == nil) != (tc.err == "") || (err != nil && !strings.Contains(err.Error(), tc.err)) {
			t.Errorf("%s: report = %+v, err = %v", name, r, err)
		}
		if tc.err == "" && h.ReadUsage().HasNumbers() {
			t.Errorf("%s: numbers of the old login were kept", name)
		}
	}
}
