package claude

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/thbits/naviClaude/internal/usage"
)

// account is a .claude.json with invented numbers, fetched at the given second.
func account(fetched string) string {
	return `{"oauthAccount":{"accountUuid":"acct-1","organizationType":"claude_team"},
"cachedUsageUtilization":{"fetchedAtMs":` + fetched + `000,"accountUuid":"acct-1","utilization":{
"five_hour":{"utilization":34,"resets_at":"2030-01-01T17:40:00+00:00"},
"seven_day":{"utilization":52,"resets_at":"2030-01-05T21:00:00+00:00"},
"seven_day_opus":null,
"limits":[{"kind":"session","percent":34,"scope":null},
 {"kind":"weekly_scoped","percent":78,"resets_at":"2030-01-05T21:00:00+00:00","scope":{"model":{"id":null,"display_name":"Fable"},"surface":null}},
 {"kind":"weekly_scoped","percent":9,"scope":{"model":null}}],
"extra_usage":{"is_enabled":true,"monthly_limit":10000,"used_credits":2810,"currency":"USD","decimal_places":2}}}}`
}

func writeAccount(t *testing.T, body string) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", dir)
	if err := os.WriteFile(filepath.Join(dir, ".claude.json"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

// fakeClaude puts a claude on the PATH that logs its arguments and runs script.
func fakeClaude(t *testing.T, script string) (calls string) {
	t.Helper()
	bin := t.TempDir()
	calls = filepath.Join(bin, "calls")
	body := "#!/bin/sh\necho \"$*\" >> '" + calls + "'\n" + script
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":/usr/bin:/bin")
	return calls
}

func TestReadUsage(t *testing.T) {
	writeAccount(t, account("1800000000"))
	r := New(Options{}).ReadUsage()
	if r.Plan != "Team" || !r.ReadAt.Equal(time.Unix(1800000000, 0)) || len(r.Windows) != 3 {
		t.Fatalf("report = %+v", r)
	}
	for i, want := range []usage.Window{{Label: "5h", Percent: 34}, {Label: "week", Percent: 52}, {Label: "week", Model: "Fable", Percent: 78}} {
		got := r.Windows[i]
		if got.Label != want.Label || got.Model != want.Model || got.Percent != want.Percent || got.ResetsAt.IsZero() || got.Length == 0 {
			t.Errorf("window %d = %+v, want %+v with a reset", i, got, want)
		}
	}
	if r.Extra == nil || r.Extra.Used != 28.10 || r.Extra.Limit != 100 || r.Extra.Unit != "USD" {
		t.Errorf("extra = %+v", r.Extra)
	}
}

func TestReadUsageWithoutUsableNumbers(t *testing.T) {
	for name, body := range map[string]string{
		"not json":        "{",
		"never fetched":   `{"oauthAccount":{"accountUuid":"acct-1"}}`,
		"another account": `{"oauthAccount":{"accountUuid":"acct-2"},"cachedUsageUtilization":{"fetchedAtMs":1,"accountUuid":"acct-1","utilization":{"five_hour":{"utilization":3}}}}`,
		"logged out":      `{"cachedUsageUtilization":{"fetchedAtMs":1,"accountUuid":"acct-1","utilization":{"five_hour":{"utilization":3}}}}`,
		"null fields":     `{"oauthAccount":{"accountUuid":"a"},"cachedUsageUtilization":{"fetchedAtMs":1,"accountUuid":"a","utilization":{"five_hour":null,"limits":null,"extra_usage":null}}}`,
	} {
		writeAccount(t, body)
		if r := New(Options{}).ReadUsage(); r.HasNumbers() {
			t.Errorf("%s: got %+v", name, r)
		}
	}
}

func TestRefreshUsageReadsWhatClaudeSaves(t *testing.T) {
	dir := writeAccount(t, account("1800000000"))
	next := filepath.Join(t.TempDir(), "next.json")
	if err := os.WriteFile(next, []byte(account("1800000900")), 0o600); err != nil {
		t.Fatal(err)
	}
	fakeClaude(t, `[ "$2" = /usage ] && cp '`+next+`' '`+dir+`/.claude.json'`)
	r, err := New(Options{}).RefreshUsage(context.Background())
	if err != nil || r.Login != usage.LoggedIn || !r.ReadAt.Equal(time.Unix(1800000900, 0)) {
		t.Errorf("report = %+v, err = %v", r, err)
	}
}

func TestRefreshUsageLoginStates(t *testing.T) {
	for name, tc := range map[string]struct {
		script string
		want   usage.Login
		fails  bool
	}{
		"logged out":    {`echo '{"loggedIn":false,"authMethod":"none"}'; exit 1`, usage.LoggedOut, false},
		"API key":       {`echo '{"loggedIn":true,"authMethod":"api_key"}'`, usage.NoPlan, false},
		"broken":        {`echo oops; exit 1`, usage.LoginUnknown, true},
		"saves nothing": {`echo '{"loggedIn":true,"authMethod":"claude.ai"}'`, usage.LoggedIn, true},
	} {
		writeAccount(t, "{}")
		calls := fakeClaude(t, tc.script)
		r, err := New(Options{}).RefreshUsage(context.Background())
		if r.Login != tc.want || (err != nil) != tc.fails || r.HasNumbers() {
			t.Errorf("%s: report = %+v, err = %v", name, r, err)
		}
		if !tc.fails {
			if data, _ := os.ReadFile(calls); string(data) != "auth status --json\n" {
				t.Errorf("%s: ran %q, want only the login check", name, data)
			}
		}
	}
}
