package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/thbits/naviClaude/internal/usage"
)

type fakeUsage struct {
	saved   usage.Report
	refresh func() (usage.Report, error)
	asked   chan struct{}
}

func (f *fakeUsage) ReadUsage() usage.Report { return f.saved }
func (f *fakeUsage) RefreshUsage(context.Context) (usage.Report, error) {
	defer func() { f.asked <- struct{}{} }()
	return f.refresh()
}
func (f *fakeUsage) LoginCommand() *exec.Cmd { return exec.Command("true") }

func fakeWebUsage(f *fakeUsage) *webUsage {
	f.asked = make(chan struct{}, 4)
	return &webUsage{on: func() bool { return true }, claim: func(string, time.Time, time.Duration) bool { return true },
		agents: []*webUsageSource{{name: "claude", label: "Claude", provider: f}}}
}

// settled waits until the refresh under way has been taken in.
func settled(t *testing.T, u *webUsage, f *fakeUsage) {
	t.Helper()
	select {
	case <-f.asked:
	case <-time.After(5 * time.Second):
		t.Fatal("the agent was not asked")
	}
	for range 500 {
		u.mu.Lock()
		busy := u.agents[0].refreshing
		u.mu.Unlock()
		if !busy {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("the refresh did not end")
}

func TestUsageAnswer(t *testing.T) {
	now := time.Now()
	f := &fakeUsage{saved: usage.Report{Plan: "Team", ReadAt: now, Extra: &usage.Extra{Used: 119.75, Limit: 150, Unit: "USD"}, Windows: []usage.Window{
		{Label: "5h", Percent: 90, ResetsAt: now.Add(4 * time.Hour), Length: 5 * time.Hour},
		{Label: "week", Percent: 4, ResetsAt: now.Add(24 * time.Hour), Length: 7 * 24 * time.Hour},
		{Label: "week", Model: "Fable", Percent: 35},
	}}}
	s := &webServer{usage: fakeWebUsage(f)}
	w := httptest.NewRecorder()
	s.readUsage(w, httptest.NewRequest("GET", "/api/usage", nil))
	var got struct{ Agents []webUsageAgent }
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || len(got.Agents) != 1 {
		t.Fatalf("answered %s, %v", w.Body, err)
	}
	a := got.Agents[0]
	if a.Plan != "Team" || a.Refreshing || len(a.Windows) != 3 || a.Windows[0].Level != "over" || a.Windows[1].Level != "calm" || a.Windows[2].Model != "Fable" {
		t.Errorf("agent: %+v", a)
	}
	if p := a.Windows[0].Pace; p == nil || *p < 19 || *p > 21 || a.Windows[2].Pace != nil {
		t.Errorf("pace: %v, %v", p, a.Windows[2].Pace)
	}
	if e := a.Extra; e == nil || e.Used != 119.75 || e.Level != "near" {
		t.Errorf("extra: %+v", e)
	}
	if len(f.asked) > 0 {
		t.Error("fresh numbers were asked for again")
	}
}

func TestUsageRefresh(t *testing.T) {
	old := usage.Report{ReadAt: time.Now().Add(-time.Hour), Windows: []usage.Window{{Label: "5h", Percent: 10}}}
	f := &fakeUsage{saved: old, refresh: func() (usage.Report, error) { return usage.Report{}, errors.New("no network") }}
	u := fakeWebUsage(f)
	if a := u.read(false); !a[0].Refreshing || len(a[0].Windows) != 1 {
		t.Errorf("old numbers: %+v, want them shown and refreshed", a)
	}
	settled(t, u, f)
	if a := u.read(false); a[0].Refreshing || a[0].Note == "" || len(a[0].Windows) != 1 {
		t.Errorf("after a failure: %+v, want the last numbers, a note and no retry yet", a)
	}
	f.refresh = func() (usage.Report, error) { return usage.Report{Login: usage.LoggedOut}, nil }
	if a := u.read(true); !a[0].Refreshing {
		t.Error("asking by hand did not refresh")
	}
	settled(t, u, f)
	if a := u.read(false); !strings.Contains(a[0].Note, "Not logged in") || len(a[0].Windows) != 0 {
		t.Errorf("logged out: %+v", a)
	}
	u.agents[0].login, f.saved = usage.LoginUnknown, usage.Report{}
	f.refresh = func() (usage.Report, error) { return usage.Report{}, errors.New("not installed") }
	u.read(true)
	settled(t, u, f)
	if a := u.read(false); a[0].Note != "" || a[0].ReadAt != "" {
		t.Errorf("an agent without numbers: %+v, want nothing to show", a)
	}
	u.on = func() bool { return false }
	if a := u.read(true); len(a) != 0 || len(f.asked) != 0 {
		t.Errorf("turned off: %+v", a)
	}
}

func TestSuggestionAnswer(t *testing.T) {
	var calls []string
	s := fakeWeb(t, &calls)
	for _, c := range []struct {
		text string
		err  error
		want string
	}{{"run the tests", nil, `{"text":"run the tests"}`}, {"", errors.New("copy mode"), `{"text":""}`}} {
		s.suggest = func(context.Context, webSession) (string, error) { return c.text, c.err }
		w := httptest.NewRecorder()
		s.readSuggestion(w, httptest.NewRequest("GET", "/api/suggestion?pane=%251&session=s1", nil))
		if got := strings.TrimSpace(w.Body.String()); w.Code != 200 || got != c.want {
			t.Errorf("answered %d %s, want %s", w.Code, got, c.want)
		}
	}
}
