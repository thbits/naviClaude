package codex

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/thbits/naviClaude/internal/session"
)

const (
	missRetry    = time.Second      // how often an unknown thread id, or a new rollout, is looked for
	fullScanWait = 30 * time.Second // how often a miss may walk the whole sessions tree
)

// threadIndex maps thread ids to rollout files and remembers the ids that have none yet.
type threadIndex struct {
	current  map[string]rolloutFile // thread id -> the rollout it uses now
	rollouts map[string]string      // rollout id -> path
	prefixes map[string]string      // id prefix from a pane title -> thread id
	missed   map[string]time.Time   // prefix -> last failed lookup
	walked   time.Time              // last full walk of the sessions tree
	checked  time.Time              // last look for new rollouts
	dirs     map[string]time.Time   // recent day directory -> its mtime when last listed
}

// rolloutIDs extracts the ids from a rollout file name, "" when it has none. They are the
// same until the user edits an earlier prompt: the thread then goes on in a new file,
// named <thread id>_<rollout id>.
func rolloutIDs(name string) (thread, rollout string) {
	name, ok := strings.CutSuffix(strings.TrimSuffix(name, ".zst"), ".jsonl")
	if !ok || !strings.HasPrefix(name, "rollout-") {
		return "", ""
	}
	rest, rollout := cutID(name)
	if rest, ok = strings.CutSuffix(rest, "_"); !ok || rollout == "" {
		return rollout, rollout
	}
	if _, thread = cutID(rest); thread == "" {
		return "", ""
	}
	return thread, rollout
}

// cutID splits the full id off the end of s; id is "" when there is none.
func cutID(s string) (rest, id string) {
	if len(s) < 36 || !fullIDRe.MatchString(s[len(s)-36:]) {
		return s, ""
	}
	return s[:len(s)-36], s[len(s)-36:]
}

// idTime is the creation time a UUIDv7 thread id carries in its first 48 bits.
func idTime(id string) (time.Time, bool) {
	hex := strings.ReplaceAll(id, "-", "")
	if len(hex) < 12 {
		return time.Time{}, false
	}
	ms, err := strconv.ParseInt(hex[:12], 16, 64)
	if err != nil {
		return time.Time{}, false
	}
	return time.UnixMilli(ms), true
}

// resolveThread turns a thread id or its title prefix into the full id and its rollout
// path. path is "" for a thread that has not run a turn yet; ok is false when unknown.
func (h *Harness) resolveThread(prefix string) (id, path string, ok bool) {
	if prefix == "" {
		return "", "", false
	}
	home := h.home()
	h.mu.Lock()
	defer h.mu.Unlock()
	t := &h.threads
	t.refresh(home)
	id = t.prefixes[prefix]
	if id == "" && fullIDRe.MatchString(prefix) {
		id = prefix
	}
	if id != "" {
		if p := t.current[id].path; p != "" {
			return id, p, true
		}
	}
	// Rollouts are created at the first turn, so a miss is normal for a fresh thread.
	if last, miss := t.missed[prefix]; miss && time.Since(last) < missRetry {
		return id, "", id != ""
	}
	for _, dir := range dayDirs(home, prefix) {
		t.addDir(dir)
	}
	if found := t.match(prefix); found != "" {
		id = found
	} else if time.Since(t.walked) > fullScanWait {
		// The date in the id can disagree with the directory across a timezone change.
		t.walk(home)
		id = t.match(prefix)
	}
	if id == "" {
		id = lockedThread(home, prefix)
	}
	if id == "" {
		t.missed[prefix] = time.Now()
		return "", "", false
	}
	t.prefixes[prefix] = id
	path = t.current[id].path
	if path == "" {
		t.missed[prefix] = time.Now()
	} else {
		delete(t.missed, prefix)
	}
	return id, path, true
}

// rolloutByID returns the file of a rollout id, "" when there is none. A history base names
// its rollout, which need not be the one its thread uses now.
func (h *Harness) rolloutByID(id string) string {
	home := h.home()
	h.mu.Lock()
	defer h.mu.Unlock()
	t := &h.threads
	t.refresh(home)
	if path := t.rollouts[id]; path != "" {
		if _, err := os.Stat(path); err == nil {
			return path
		}
	}
	if time.Since(t.walked) > fullScanWait {
		t.walk(home) // archived or unarchived since
	}
	return t.rollouts[id]
}

// refresh lists every rollout once, then only those that appear: a reverted thread moves to
// a new file, in today's directory, that its id does not lead to.
func (t *threadIndex) refresh(home string) {
	if t.current == nil {
		t.prefixes, t.missed, t.dirs = map[string]string{}, map[string]time.Time{}, map[string]time.Time{}
		t.walk(home)
	}
	if time.Since(t.checked) < missRetry {
		return
	}
	t.checked = time.Now()
	for _, dir := range daysAround(home, t.checked) {
		if fi, err := os.Stat(dir); err == nil && !fi.ModTime().Equal(t.dirs[dir]) {
			t.dirs[dir] = fi.ModTime()
			t.addDir(dir)
		}
	}
}

// walk rebuilds the index from the whole sessions tree and the archive.
func (t *threadIndex) walk(home string) {
	t.walked = time.Now()
	t.current, t.rollouts = map[string]rolloutFile{}, map[string]string{}
	for _, f := range listRollouts(home, true) {
		t.add(f)
	}
}

// add indexes a rollout; rollout ids are UUIDv7, so the thread's newest file has the highest.
func (t *threadIndex) add(f rolloutFile) {
	if t.rollouts[f.rollout] == "" {
		t.rollouts[f.rollout] = f.path
	}
	if cur, ok := t.current[f.id]; !ok || f.rollout > cur.rollout {
		t.current[f.id] = f
	}
}

// match returns the one indexed thread whose id starts with prefix.
func (t *threadIndex) match(prefix string) string {
	if _, ok := t.current[prefix]; ok {
		return prefix
	}
	found := ""
	for id := range t.current {
		if strings.HasPrefix(id, prefix) {
			if found != "" {
				return "" // ambiguous: better unidentified than a guess
			}
			found = id
		}
	}
	return found
}

func (t *threadIndex) addDir(dir string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if id, rollout := rolloutIDs(e.Name()); id != "" {
			t.add(rolloutFile{id: id, rollout: rollout, path: filepath.Join(dir, e.Name())})
		}
	}
}

// forget drops a rollout path that no longer exists, e.g. after "codex archive".
func (h *Harness) forget(id string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.threads.rollouts, h.threads.current[id].rollout)
	delete(h.threads.current, id)
	h.threads.walked = time.Time{}
}

// dayDirs lists the session directories a thread created at the id's time can be in.
func dayDirs(home, prefix string) []string {
	t, ok := idTime(prefix)
	if !ok {
		return nil
	}
	return daysAround(home, t)
}

// daysAround lists the session directories of t's day and its neighbours, the exact one first.
func daysAround(home string, t time.Time) []string {
	var dirs []string
	for _, d := range []int{0, -1, 1} {
		day := t.Local().AddDate(0, 0, d)
		dirs = append(dirs, filepath.Join(home, "sessions", day.Format("2006"), day.Format("01"), day.Format("02")))
	}
	return dirs
}

// lockDir is where the process that runs a thread holds its lock file.
const lockDir = "thread-writer-locks"

// lockedThread finds a thread that has no rollout yet by the lock file Codex creates at launch.
func lockedThread(home, prefix string) string {
	entries, err := os.ReadDir(filepath.Join(home, lockDir))
	if err != nil {
		return ""
	}
	found := ""
	for _, e := range entries {
		id := strings.TrimSuffix(e.Name(), ".lock")
		if !strings.HasPrefix(id, prefix) || !fullIDRe.MatchString(id) {
			continue
		}
		if found != "" {
			return ""
		}
		found = id
	}
	return found
}

// rolloutFile is one rollout on disk.
type rolloutFile struct {
	id       string // thread id
	rollout  string // rollout id
	path     string
	archived bool
}

// currentRollouts keeps the one file each thread uses now, in the order given.
func currentRollouts(files []rolloutFile) []rolloutFile {
	newest := make(map[string]string, len(files))
	for _, f := range files {
		newest[f.id] = max(newest[f.id], f.rollout)
	}
	kept := files[:0]
	for _, f := range files {
		if f.rollout == newest[f.id] {
			kept = append(kept, f)
			newest[f.id] = "" // a compressed copy next to it is the same rollout
		}
	}
	return kept
}

// listRollouts walks sessions/YYYY/MM/DD, and archived_sessions when asked.
func listRollouts(home string, archived bool) []rolloutFile {
	var out []rolloutFile
	years, _ := os.ReadDir(filepath.Join(home, "sessions"))
	for _, y := range years {
		months, _ := os.ReadDir(filepath.Join(home, "sessions", y.Name()))
		for _, m := range months {
			days, _ := os.ReadDir(filepath.Join(home, "sessions", y.Name(), m.Name()))
			for _, d := range days {
				dir := filepath.Join(home, "sessions", y.Name(), m.Name(), d.Name())
				files, _ := os.ReadDir(dir)
				for _, f := range files {
					if id, rollout := rolloutIDs(f.Name()); id != "" {
						out = append(out, rolloutFile{id: id, rollout: rollout, path: filepath.Join(dir, f.Name())})
					}
				}
			}
		}
	}
	if archived {
		dir := filepath.Join(home, "archived_sessions")
		files, _ := os.ReadDir(dir)
		for _, f := range files {
			if id, rollout := rolloutIDs(f.Name()); id != "" {
				out = append(out, rolloutFile{id: id, rollout: rollout, path: filepath.Join(dir, f.Name()), archived: true})
			}
		}
	}
	return out
}

// nameIndex caches session_index.jsonl, where Codex appends thread names; the last entry wins.
type nameIndex struct {
	size  int64
	mtime time.Time
	names map[string]string // thread id -> name; never mutated once published
}

// threadNames returns every thread's current name.
func (h *Harness) threadNames() map[string]string {
	path := filepath.Join(h.home(), "session_index.jsonl")
	fi, err := os.Stat(path)
	h.mu.Lock()
	defer h.mu.Unlock()
	if err != nil {
		return nil
	}
	if h.names.names != nil && h.names.size == fi.Size() && h.names.mtime.Equal(fi.ModTime()) {
		return h.names.names
	}
	f, err := os.Open(path)
	if err != nil {
		return h.names.names
	}
	defer f.Close()
	names := make(map[string]string)
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64<<10), 1<<20)
	for sc.Scan() {
		var e struct {
			ID   string `json:"id"`
			Name string `json:"thread_name"`
		}
		if json.Unmarshal(sc.Bytes(), &e) == nil && e.ID != "" {
			names[e.ID] = session.PlainLine(e.Name)
		}
	}
	h.names = nameIndex{size: fi.Size(), mtime: fi.ModTime(), names: names}
	return names
}
