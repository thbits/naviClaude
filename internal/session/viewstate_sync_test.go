package session

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func groups(kv ...any) ViewState {
	vs := ViewState{CollapsedGroups: map[string]bool{}}
	for i := 0; i+1 < len(kv); i += 2 {
		vs.CollapsedGroups[kv[i].(string)] = kv[i+1].(bool)
	}
	return vs
}

// Two instances open at once see each other's toggles and pins, and an unchanged file is
// neither read nor written again, so they do not wake each other forever.
func TestSyncSharesChangesWhileBothRun(t *testing.T) {
	path := filepath.Join(t.TempDir(), "view-state.json")
	a, b := NewViewStateStore(path), NewViewStateStore(path)

	mineA := groups("work", true)
	mineA.Pinned = []string{"s1"}
	if got, changed, err := a.Sync(mineA); err != nil || changed || !got.CollapsedGroups["work"] {
		t.Fatalf("a's own change: %+v changed=%v err=%v", got, changed, err)
	}
	got, changed, err := b.Sync(groups())
	if err != nil || !changed || !got.CollapsedGroups["work"] || !slices.Equal(got.Pinned, []string{"s1"}) {
		t.Fatalf("b did not get a's change: %+v changed=%v err=%v", got, changed, err)
	}

	before, _ := os.Stat(path)
	for _, s := range []*ViewStateStore{a, b, a, b} {
		if _, changed, err := s.Sync(got); err != nil || changed {
			t.Fatalf("a settled state changed again: changed=%v err=%v", changed, err)
		}
	}
	if after, _ := os.Stat(path); !after.ModTime().Equal(before.ModTime()) {
		t.Error("the file was written again though nothing changed")
	}

	// b opens the group; a, with no change of its own, follows.
	got.CollapsedGroups["work"] = false
	if _, changed, _ := b.Sync(got); changed {
		t.Error("b's own toggle came back changed")
	}
	if got, changed, _ := a.Sync(mineA); !changed || got.CollapsedGroups["work"] {
		t.Errorf("a did not follow b: %+v changed=%v", got, changed)
	}
}

// A toggle made here just before another instance's save of the same group stays, unless the
// policy says the first change wins.
func TestSyncKeepsAToggleJustMade(t *testing.T) {
	for _, firstWins := range []bool{false, true} {
		path := filepath.Join(t.TempDir(), "view-state.json")
		a, b := NewViewStateStore(path), NewViewStateStore(path)
		b.SetPolicy(LayoutPolicy{FirstWins: firstWins})
		if _, _, err := a.Sync(groups("work", true)); err != nil {
			t.Fatal(err)
		}
		got, changed, err := b.Sync(groups("work", false, "home", true))
		if err != nil || got.CollapsedGroups["work"] != firstWins || changed != firstWins || !got.CollapsedGroups["home"] {
			t.Errorf("firstWins=%v: %+v changed=%v err=%v", firstWins, got.CollapsedGroups, changed, err)
		}
	}
}

// Sync leaves the last focused session of the file alone: only quitting sets it.
func TestSyncKeepsTheSavedSelection(t *testing.T) {
	path := filepath.Join(t.TempDir(), "view-state.json")
	a := NewViewStateStore(path)
	if err := a.Save(ViewState{LastSessionID: "s9"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := NewViewStateStore(path).Sync(groups("work", true)); err != nil {
		t.Fatal(err)
	}
	if got := NewViewStateStore(path).Get(); got.LastSessionID != "s9" || !got.CollapsedGroups["work"] {
		t.Errorf("saved = %+v", got)
	}
}

func TestAliasesFollowAnotherInstance(t *testing.T) {
	path := filepath.Join(t.TempDir(), "names.json")
	a, b := NewAliasStore(path), NewAliasStore(path)
	if err := a.Set("s1", "mine"); err != nil {
		t.Fatal(err)
	}
	if got := b.All()["s1"]; got != "mine" {
		t.Errorf("the other instance reads %q, want the new name", got)
	}
	if err := b.Set("s1", ""); err != nil {
		t.Fatal(err)
	}
	if _, named := a.All()["s1"]; named {
		t.Error("a cleared name is still shown by the instance that set it")
	}
}
