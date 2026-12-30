package session

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sync"
)

// ViewState is the persisted UI state restored when naviClaude reopens.
type ViewState struct {
	// LastSessionID is the ID of the session focused when the app last closed.
	LastSessionID string `json:"last_session_id"`
	// CollapsedGroups maps a manually-toggled group name to its collapsed value.
	// Only groups the user explicitly toggled are stored.
	CollapsedGroups map[string]bool `json:"collapsed_groups"`
	// GroupOrder is the dragged order of tmux session groups, used when
	// group_sort_order is "manual"; tmux itself has no session order.
	GroupOrder []string `json:"group_order,omitempty"`
	// Pinned holds the keys of sessions pinned to the top of their group.
	Pinned []string `json:"pinned,omitempty"`
	// PinnedGroups holds the tmux sessions pinned to the top of the list.
	PinnedGroups []string `json:"pinned_groups,omitempty"`
}

// ViewStateStore persists ViewState as JSON at
// ~/.config/naviclaude/view-state.json, mirroring AliasStore.
type ViewStateStore struct {
	path    string
	mu      sync.RWMutex
	state   ViewState // as loaded or last saved; what an instance changed is measured from it
	policy  LayoutPolicy
	loadErr error
	stamp   fileStamp // the file as Sync last left it
}

// fileStamp tells one version of a file from the next.
type fileStamp struct{ mod, size int64 }

func stampOf(path string) fileStamp {
	fi, err := os.Stat(path)
	if err != nil {
		return fileStamp{}
	}
	return fileStamp{fi.ModTime().UnixNano(), fi.Size()}
}

// LayoutPolicy says how pins, group order and open groups combine when another
// naviClaude instance changed them too. The zero value merges, newest change first.
type LayoutPolicy struct {
	Replace   bool // keep one instance's version whole instead of merging the two
	FirstWins bool // on a clash the version already saved stays, not the newer one
}

// NewViewStateStore creates a store that reads/writes to path. If path is empty,
// DefaultViewStatePath() is used. Loads any existing state on construction.
func NewViewStateStore(path string) *ViewStateStore {
	if path == "" {
		path = DefaultViewStatePath()
	}
	s := &ViewStateStore{path: path}
	s.load()
	return s
}

// DefaultViewStatePath returns ~/.config/naviclaude/view-state.json.
func DefaultViewStatePath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".config", "naviclaude", "view-state.json")
}

// Get returns a deep copy of the current view state.
func (s *ViewStateStore) Get() ViewState {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := ViewState{LastSessionID: s.state.LastSessionID, GroupOrder: slices.Clone(s.state.GroupOrder), Pinned: slices.Clone(s.state.Pinned),
		PinnedGroups: slices.Clone(s.state.PinnedGroups)}
	if s.state.CollapsedGroups != nil {
		out.CollapsedGroups = make(map[string]bool, len(s.state.CollapsedGroups))
		for k, v := range s.state.CollapsedGroups {
			out.CollapsedGroups[k] = v
		}
	}
	return out
}

// SetPolicy sets how changes combine with those of another instance.
func (s *ViewStateStore) SetPolicy(p LayoutPolicy) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.policy = p
}

// Save persists the state at quit, on top of what other instances saved meanwhile.
func (s *ViewStateStore) Save(vs ViewState) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	defer s.lockFile()()
	disk := s.onDisk()
	// SaveLayout already saved every pin and drag; what is left is a pin that
	// moved from its pane to the session's ID, which never overrules anyone.
	next, _ := mergeLayout(s.state, disk, vs, LayoutPolicy{})
	next.CollapsedGroups = mergeGroups(s.state.CollapsedGroups, disk.CollapsedGroups, vs.CollapsedGroups, s.policy)
	next.LastSessionID = vs.LastSessionID
	if err := s.save(next); err != nil {
		return err
	}
	s.state = next
	return nil
}

// SaveLayout persists vs's pins and group order and returns the combined result.
// yielded reports that another instance's version was kept over a change in vs.
func (s *ViewStateStore) SaveLayout(vs ViewState) (saved ViewState, yielded bool, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	defer s.lockFile()()
	next, yielded := mergeLayout(s.state, s.onDisk(), vs, s.policy)
	if err := s.save(next); err != nil {
		return vs, false, err
	}
	// The other fields stay as loaded: this instance has not taken them over.
	s.state.setLayout(next)
	return next, yielded, nil
}

// Sync saves what mine changed in pins, group order and open groups on top of what other running
// instances saved; changed reports that merged differs from mine. An unchanged file is left alone.
func (s *ViewStateStore) Sync(mine ViewState) (merged ViewState, changed bool, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	same := func(a, b ViewState) bool { return sameLayout(a, b) && maps.Equal(a.CollapsedGroups, b.CollapsedGroups) }
	if s.path == "" || (stampOf(s.path) == s.stamp && same(mine, s.state)) {
		return mine, false, nil
	}
	defer s.lockFile()()
	disk := s.onDisk()
	next, _ := mergeLayout(s.state, disk, mine, s.policy)
	next.CollapsedGroups = mergeGroups(s.state.CollapsedGroups, disk.CollapsedGroups, mine.CollapsedGroups, s.policy)
	if !same(next, disk) {
		if err := s.save(next); err != nil {
			return mine, false, err
		}
	}
	s.state.setLayout(next)
	s.state.CollapsedGroups = maps.Clone(next.CollapsedGroups)
	s.stamp = stampOf(s.path)
	return next, !same(next, mine), nil
}

// lockFile keeps other instances out until the returned func runs. Some network
// homes can't lock a directory; saving still has to work there.
func (s *ViewStateStore) lockFile() func() {
	if s.path != "" {
		if unlock, err := lockDir(filepath.Dir(s.path)); err == nil {
			return unlock
		}
	}
	return func() {}
}

// onDisk is the file as it is now, or the last known state when it is missing or broken.
func (s *ViewStateStore) onDisk() ViewState {
	var vs ViewState
	data, err := os.ReadFile(s.path)
	if err != nil || json.Unmarshal(data, &vs) != nil {
		return s.state
	}
	return vs
}

func (vs *ViewState) setLayout(from ViewState) {
	vs.GroupOrder = slices.Clone(from.GroupOrder)
	vs.Pinned = slices.Clone(from.Pinned)
	vs.PinnedGroups = slices.Clone(from.PinnedGroups)
}

func sameLayout(a, b ViewState) bool {
	return slices.Equal(a.GroupOrder, b.GroupOrder) && slices.Equal(a.Pinned, b.Pinned) && slices.Equal(a.PinnedGroups, b.PinnedGroups)
}

// mergeLayout returns disk with the pins and group order of mine worked in; base
// is what mine started from. yielded reports a change in mine that lost to disk.
func mergeLayout(base, disk, mine ViewState, p LayoutPolicy) (out ViewState, yielded bool) {
	out = disk
	if p.Replace {
		if sameLayout(mine, base) {
			return out, false
		}
		if p.FirstWins && !sameLayout(disk, base) {
			return out, !sameLayout(mine, disk)
		}
		out.setLayout(mine)
		return out, false
	}
	out.Pinned = mergeSet(base.Pinned, disk.Pinned, mine.Pinned)
	out.PinnedGroups = mergeSet(base.PinnedGroups, disk.PinnedGroups, mine.PinnedGroups)
	out.GroupOrder, yielded = mergeOrder(base.GroupOrder, disk.GroupOrder, mine.GroupOrder, p.FirstWins)
	return out, yielded
}

// mergeSet applies what mine added to and removed from base onto disk. Two
// instances can't clash here: both can only have made the same change.
func mergeSet(base, disk, mine []string) []string {
	var out []string
	for _, k := range disk {
		if slices.Contains(mine, k) || !slices.Contains(base, k) {
			out = append(out, k)
		}
	}
	for _, k := range mine {
		if !slices.Contains(base, k) && !slices.Contains(out, k) {
			out = append(out, k)
		}
	}
	return out
}

// mergeOrder picks the order of the side that changed it. When both did, one wins
// and groups only the other one knows follow at the end.
func mergeOrder(base, disk, mine []string, firstWins bool) (out []string, yielded bool) {
	if slices.Equal(mine, base) || slices.Equal(mine, disk) {
		return slices.Clone(disk), false
	}
	if slices.Equal(disk, base) {
		return slices.Clone(mine), false
	}
	win, lose := mine, disk
	if firstWins {
		win, lose = disk, mine
	}
	out = slices.Clone(win)
	for _, n := range lose {
		if !slices.Contains(out, n) && !slices.Contains(base, n) {
			out = append(out, n)
		}
	}
	return out, firstWins
}

// mergeGroups combines the open/closed groups the way mergeLayout does the layout.
func mergeGroups(base, disk, mine map[string]bool, p LayoutPolicy) map[string]bool {
	if p.Replace {
		if maps.Equal(mine, base) || (p.FirstWins && !maps.Equal(disk, base)) {
			return maps.Clone(disk)
		}
		return maps.Clone(mine)
	}
	out := make(map[string]bool, len(disk))
	maps.Copy(out, disk)
	differs := func(a, b map[string]bool, k string) bool {
		va, oka := a[k]
		vb, okb := b[k]
		return va != vb || oka != okb
	}
	for _, side := range []map[string]bool{base, mine} {
		for k := range side {
			if !differs(mine, base, k) || (p.FirstWins && differs(disk, base, k)) {
				continue
			}
			if v, ok := mine[k]; ok {
				out[k] = v
			} else {
				delete(out, k)
			}
		}
	}
	return out
}

// LoadErr returns the error (if any) from the most recent load attempt. It is
// nil when the last load succeeded or the file did not exist.
func (s *ViewStateStore) LoadErr() error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.loadErr
}

func (s *ViewStateStore) load() {
	data, err := os.ReadFile(s.path)
	if err != nil {
		// A missing file is the normal first-run case, not corruption.
		s.loadErr = nil
		return
	}
	if err := json.Unmarshal(data, &s.state); err != nil {
		s.loadErr = err
		return
	}
	s.loadErr = nil
}

// save writes the state atomically: serialize to a temp file in the target's
// directory, then os.Rename over the target. Callers hold s.mu.
func (s *ViewStateStore) save(vs ViewState) error {
	if s.path == "" {
		return nil
	}
	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(vs, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".view-state-*.json.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() {
		if tmpName != "" {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, s.path); err != nil {
		return err
	}
	tmpName = ""
	return nil
}
