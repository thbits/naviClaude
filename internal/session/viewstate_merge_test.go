package session

import (
	"maps"
	"path/filepath"
	"slices"
	"testing"
)

// Two instances start from one state and both change it; a saves first.
func TestTwoInstancesCombineByPolicy(t *testing.T) {
	start := ViewState{GroupOrder: []string{"x", "y", "z"}, Pinned: []string{"p0", "p1"}, PinnedGroups: []string{"g0"}}
	first := ViewState{GroupOrder: []string{"z", "x", "y", "new-a"}, Pinned: []string{"p0", "p1", "pa"}, PinnedGroups: []string{"g0"}}
	second := ViewState{GroupOrder: []string{"y", "x", "z", "new-b"}, Pinned: []string{"p1", "pb"}, PinnedGroups: []string{"g0", "gb"}}
	merged := ViewState{Pinned: []string{"p1", "pa", "pb"}, PinnedGroups: []string{"g0", "gb"}}
	with := func(vs ViewState, order ...string) ViewState {
		vs.GroupOrder = order
		return vs
	}
	tests := []struct {
		name    string
		policy  LayoutPolicy
		want    ViewState
		yielded bool
	}{
		{"merge, latest", LayoutPolicy{}, with(merged, "y", "x", "z", "new-b", "new-a"), false},
		{"merge, first", LayoutPolicy{FirstWins: true}, with(merged, "z", "x", "y", "new-a", "new-b"), true},
		{"replace, latest", LayoutPolicy{Replace: true}, second, false},
		{"replace, first", LayoutPolicy{Replace: true, FirstWins: true}, first, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "view-state.json")
			if err := NewViewStateStore(path).Save(start); err != nil {
				t.Fatal(err)
			}
			a, b := NewViewStateStore(path), NewViewStateStore(path)
			a.SetPolicy(tt.policy)
			b.SetPolicy(tt.policy)
			if _, yielded, err := a.SaveLayout(first); err != nil || yielded {
				t.Fatalf("first save: yielded %v, err %v", yielded, err)
			}
			got, yielded, err := b.SaveLayout(second)
			if err != nil || yielded != tt.yielded {
				t.Errorf("yielded = %v, err %v; want %v", yielded, err, tt.yielded)
			}
			if !sameLayout(got, tt.want) {
				t.Errorf("combined = %+v\nwant %+v", got, tt.want)
			}

			// Quitting with nothing new changed leaves the file alone, whoever goes last.
			for _, s := range []*ViewStateStore{b, a} {
				vs := s.Get()
				vs.LastSessionID = "last"
				if err := s.Save(vs); err != nil {
					t.Fatal(err)
				}
			}
			if disk := NewViewStateStore(path).Get(); !sameLayout(disk, tt.want) || disk.LastSessionID != "last" {
				t.Errorf("after both quit = %+v\nwant %+v", disk, tt.want)
			}

			// A yielded change can be made again: it now starts from the kept version.
			again := with(got, "y", "z", "x")
			if redo, yielded, _ := b.SaveLayout(again); yielded || !slices.Equal(redo.GroupOrder, again.GroupOrder) {
				t.Errorf("second try: order %v, yielded %v", redo.GroupOrder, yielded)
			}
		})
	}
}

func TestTwoInstancesCombineOpenGroups(t *testing.T) {
	start := map[string]bool{"both": true, "gone": true, "same": true}
	first := map[string]bool{"both": false, "gone": true, "same": true, "a": true, "clash": true}
	second := map[string]bool{"both": true, "same": true, "b": false, "clash": false}
	tests := []struct {
		name   string
		policy LayoutPolicy
		want   map[string]bool
	}{
		{"merge, latest", LayoutPolicy{}, map[string]bool{"both": false, "same": true, "a": true, "b": false, "clash": false}},
		{"merge, first", LayoutPolicy{FirstWins: true}, map[string]bool{"both": false, "same": true, "a": true, "b": false, "clash": true}},
		{"replace, latest", LayoutPolicy{Replace: true}, second},
		{"replace, first", LayoutPolicy{Replace: true, FirstWins: true}, first},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := mergeGroups(start, first, second, tt.policy); !maps.Equal(got, tt.want) {
				t.Errorf("groups = %v, want %v", got, tt.want)
			}
			if got := mergeGroups(start, first, start, tt.policy); !maps.Equal(got, first) {
				t.Errorf("an unchanged instance turned %v into %v", first, got)
			}
		})
	}
}
