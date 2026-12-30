package ui

import (
	"context"
	"os"
	"sync"

	"github.com/junegunn/fzf/src/util"
)

// DirIndex is the directory picker's candidate pool without the popup, for choosing a
// directory somewhere other than the terminal: the same sources, order and matching.
type DirIndex struct {
	mu         sync.Mutex // the matcher keeps scratch space
	candidates []DirCandidate
	display    []string
	chars      []util.Chars
	matcher    *fzfMatcher
}

// DirMatch is a directory and the ~-shortened path it is shown and matched by.
type DirMatch struct {
	Path  string
	Label string
}

// NewDirIndex gathers the picker's candidates for base: its subdirectories, zoxide's directories
// and the sessions'. With walk it adds the trees under base and $HOME, which takes a while.
func NewDirIndex(ctx context.Context, base string, sessionDirs []string, walk bool) *DirIndex {
	base = absClean(base)
	home, _ := os.UserHomeDir()
	var walked []string
	if walk {
		walked = defaultWalkDirs(ctx, base, walkBaseDepth)
		if home != "" && home != base {
			walked = append(append(walked, home), defaultWalkDirs(ctx, home, walkHomeDepth)...)
		}
	}
	d := &DirIndex{
		candidates: buildCandidates(base, listSubdirs(base), defaultZoxideDirs(), sessionDirs, walked),
		matcher:    newFzfMatcher(),
	}
	d.display = make([]string, len(d.candidates))
	d.chars = make([]util.Chars, len(d.candidates))
	for i, c := range d.candidates {
		d.display[i] = displayDir(c.Path, home)
		d.chars[i] = util.ToChars([]byte(d.display[i]))
	}
	return d
}

// Len is the number of directories indexed.
func (d *DirIndex) Len() int { return len(d.candidates) }

// Match returns the best limit directories for query, ranked as the picker ranks them; an
// empty query keeps the pool's order.
func (d *DirIndex) Match(query string, limit int) []DirMatch {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := make([]DirMatch, 0, limit)
	add := func(i int) bool {
		out = append(out, DirMatch{Path: d.candidates[i].Path, Label: d.display[i]})
		return len(out) < limit
	}
	terms := parseFzfQuery(query)
	if len(terms) == 0 {
		for i := range d.candidates {
			if !add(i) {
				break
			}
		}
		return out
	}
	for _, mt := range d.matcher.match(terms, d.chars) {
		if !add(mt.index) {
			break
		}
	}
	return out
}
