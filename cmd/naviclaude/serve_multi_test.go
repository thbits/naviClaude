package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/thbits/naviClaude/internal/session"
	"github.com/thbits/naviClaude/internal/tmux"
)

// Grouped tmux sessions and linked windows list one pane under several names.
func TestAPaneInTwoTmuxSessionsIsListedOnce(t *testing.T) {
	twin := live("a", "ab", session.StatusWaiting)
	h, _ := testHub(t, nil, live("a", "aa", session.StatusWaiting), twin, live("b", "ab", session.StatusIdle))
	st := mustState(t, h)
	if got, want := rows(st), []string{"aa: a/waiting", "ab: b/idle"}; !slices.Equal(got, want) {
		t.Errorf("rows = %q, want %q", got, want)
	}
	if st.Counts[stWaiting] != 1 {
		t.Errorf("counts = %v, want the session counted once", st.Counts)
	}
}

func TestNoTmuxServerIsAnEmptyList(t *testing.T) {
	h, _ := testHub(t, nil, live("a", "aa", session.StatusIdle))
	mustState(t, h)
	h.scan = func() ([]*session.Session, error) { return nil, fmt.Errorf("list: %w", tmux.ErrNoServer) }
	if st := mustState(t, h); len(st.Groups) != 0 {
		t.Errorf("groups = %+v, want none", st.Groups)
	}
	h.scan = func() ([]*session.Session, error) { return nil, errors.New("tmux is broken") }
	h.stale()
	if _, err := h.state(); err == nil {
		t.Error("another failure must still be told")
	}
}

// A detection that began before an action must not answer for the time after it.
func TestADetectionUnderWayDoesNotHideAnAction(t *testing.T) {
	h, _ := testHub(t, nil)
	began, release := make(chan struct{}, 8), make(chan struct{})
	n := 0
	h.scan = func() ([]*session.Session, error) {
		n++
		group := "old"
		if n > 1 {
			group = "new"
		}
		began <- struct{}{}
		<-release
		return []*session.Session{live("a", group, session.StatusIdle)}, nil
	}
	go h.refresh(0, waitDone)
	<-began
	h.stale() // the session was moved
	time.AfterFunc(50*time.Millisecond, func() { close(release) })
	st, err := h.state()
	if err != nil {
		t.Fatal(err)
	}
	if got := rows(st); !slices.Equal(got, []string{"new: a/idle"}) {
		t.Errorf("rows = %q, want the list as it is after the action", got)
	}
}

func TestRowNamesItsProcess(t *testing.T) {
	s := live("a", "aa", session.StatusIdle)
	s.PID = 4242
	h, _ := testHub(t, nil, s)
	if r := mustState(t, h).Groups[0].Rows[0]; r.PID != 4242 {
		t.Errorf("pid = %d, want 4242", r.PID)
	}
}

// A browser opens six connections at most to a plain address, for all its windows together.
func TestHeldRequestsLeaveABrowserHereSomeConnections(t *testing.T) {
	var calls []string
	web := fakeWeb(t, &calls)
	held := func(host, device string) (*http.Request, func()) {
		ctx, leave := context.WithCancel(context.WithValue(context.Background(), signedInAs{}, device))
		r := httptest.NewRequest("GET", "http://"+host+"/api/state?wait=20", nil).WithContext(ctx)
		return r, leave
	}
	// The device must be on the list, or the hold ends itself.
	a, _ := web.auth.devices.Access()
	me := a.Devices[0].ID
	hold := func(host string) (stop func(), was func() bool) {
		r, leave := held(host, me)
		out := make(chan bool, 1)
		go func() {
			_, h := web.hold(r, time.Hour, func() bool { return false })
			out <- h
		}()
		return leave, func() bool {
			select {
			case h := <-out:
				return h
			case <-time.After(100 * time.Millisecond):
				return true // still held
			}
		}
	}
	var stops []func()
	for i := range webMaxHeldHere {
		stop, was := hold("127.0.0.1:8377")
		stops = append(stops, stop)
		if !was() {
			t.Fatalf("request %d was not held", i+1)
		}
	}
	if stop, was := hold("127.0.0.1:8377"); was() {
		t.Error("one more took a connection the page needs to send with")
		stop()
	}
	stop, was := hold("naviclaude-x.example.com")
	if !was() {
		t.Error("the tunnel carries every request on one connection, so it has no such limit")
	}
	stop()
	stops[0]()
	time.Sleep(50 * time.Millisecond)
	if stop, was := hold("127.0.0.1:8377"); !was() {
		t.Error("a request that ended must make room for the next")
	} else {
		stop()
	}
	for _, s := range stops {
		s()
	}
}

func TestADeviceCanLookAtTwoSessions(t *testing.T) {
	var calls []string
	web := fakeWeb(t, &calls)
	one, two := web.watching("mac", "%1"), web.watching("mac", "%2")
	if !web.looksAt("mac", "%1") || !web.looksAt("mac", "%2") || web.looksAt("mac", "%3") {
		t.Error("each of two windows has its own session on screen")
	}
	one()
	two()
	if !web.looksAt("mac", "%1") {
		t.Error("a window counts for a moment after its request ends")
	}
	web.views["mac"]["%1"].last = time.Now().Add(-time.Minute)
	if web.looksAt("mac", "%1") {
		t.Error("a window closed a minute ago still counts")
	}
	web.watching("mac", "%2")()
	if _, kept := web.views["mac"]["%1"]; kept {
		t.Error("what is not on screen any more is still remembered")
	}
}

// tmux reads these as something other than a name, and would act on another session.
func TestGroupNameRefusesWhatTmuxReadsOtherwise(t *testing.T) {
	for _, name := range []string{"$1", "=x", "x;"} {
		if _, err := groupName(name); err == nil {
			t.Errorf("groupName(%q) was taken", name)
		}
	}
	for _, name := range []string{"a b", "it's", "a;b", "a$1", "#S"} {
		if got, err := groupName(name); err != nil || got != name {
			t.Errorf("groupName(%q) = %q, %v", name, got, err)
		}
	}
}
