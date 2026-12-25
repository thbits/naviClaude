package codex

import (
	"encoding/gob"
	"fmt"
	"hash/fnv"
	"maps"
	"os"
	"path/filepath"
	"time"

	"github.com/thbits/naviClaude/internal/stats"
)

// statsCacheVersion is bumped whenever cachedUsage or the rules that fill it change, so
// stale summaries are discarded rather than trusted.
const statsCacheVersion = 1

type statsCacheFile struct {
	Version int
	Zone    string // tokens are summed per local day
	Files   map[string]cachedUsage
}

// cachedUsage is a usageSummary on disk.
type cachedUsage struct {
	Prompts      []int64
	Tokens       []cachedTokens
	Size         int64
	ModTime      int64 // unix nanoseconds
	Main         bool
	Thread, Cwd  string
	Recorded     bool
	Counted      int64
	Offset       int64
	Tail         uint64
	Model        string
	HistoryStart int64
}

type cachedTokens struct {
	Day    int64
	Model  string
	Tokens stats.Tokens
}

func defaultStatsPath() string {
	dir, err := os.UserCacheDir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, "naviclaude", "codex-stats.gob")
}

// zoneKey tells time zones apart by this year's winter and summer offsets.
func zoneKey() string {
	year := time.Now().Year()
	_, winter := time.Date(year, 1, 1, 0, 0, 0, 0, time.Local).Zone()
	_, summer := time.Date(year, 7, 1, 0, 0, 0, 0, time.Local).Zone()
	return fmt.Sprintf("%d/%d", winter, summer)
}

// loadStats fills h.stats from disk the first time stats are asked for.
func (h *Harness) loadStats() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.statsLoaded {
		return
	}
	h.statsLoaded = true
	for path, c := range h.readStatsCache() {
		u := &usageSummary{
			prompts: c.Prompts, size: c.Size, mtime: time.Unix(0, c.ModTime), main: c.Main, thread: c.Thread, cwd: c.Cwd,
			recorded: c.Recorded, counted: c.Counted, offset: c.Offset, tail: c.Tail, model: c.Model, historyStart: c.HistoryStart,
		}
		if len(c.Tokens) > 0 {
			u.tokens = make(map[usageKey]stats.Tokens, len(c.Tokens))
		}
		for _, t := range c.Tokens {
			u.tokens[usageKey{day: t.Day, model: t.Model}] = t.Tokens
		}
		h.stats[path] = u
	}
}

// readStatsCache returns the summaries on disk, none when the file is missing, corrupt or
// was written under other rules.
func (h *Harness) readStatsCache() map[string]cachedUsage {
	if h.statsPath == "" {
		return nil
	}
	f, err := os.Open(h.statsPath)
	if err != nil {
		return nil
	}
	defer f.Close()
	var data statsCacheFile
	if gob.NewDecoder(f).Decode(&data) != nil || data.Version != statsCacheVersion || data.Zone != zoneKey() {
		return nil
	}
	return data.Files
}

// saveStats writes the summaries when any changed. A lost write only costs a re-read.
func (h *Harness) saveStats() {
	h.mu.Lock()
	if h.statsPath == "" || !h.statsDirty {
		h.mu.Unlock()
		return
	}
	h.statsDirty = false
	sums := maps.Clone(h.stats) // the summaries themselves never change once stored
	h.mu.Unlock()

	data := statsCacheFile{Version: statsCacheVersion, Zone: zoneKey(), Files: make(map[string]cachedUsage, len(sums))}
	for path, u := range sums {
		c := cachedUsage{
			Prompts: u.prompts, Size: u.size, ModTime: u.mtime.UnixNano(), Main: u.main, Thread: u.thread, Cwd: u.cwd,
			Recorded: u.recorded, Counted: u.counted, Offset: u.offset, Tail: u.tail, Model: u.model, HistoryStart: u.historyStart,
		}
		for key, t := range u.tokens {
			c.Tokens = append(c.Tokens, cachedTokens{Day: key.day, Model: key.model, Tokens: t})
		}
		data.Files[path] = c
	}
	_ = writeStatsCache(h.statsPath, data)
}

// writeStatsCache replaces the file atomically, so a concurrent naviClaude never reads a torn one.
func writeStatsCache(path string, data statsCacheFile) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "codex-stats-*.tmp")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if err := gob.NewEncoder(tmp).Encode(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// tailBytesHashed is how much before a resume offset has to be unchanged for the file to
// count as only appended to.
const tailBytesHashed = 256

// tailHash hashes the bytes of path just before offset; ok is false when they cannot be read.
func tailHash(path string, offset int64) (sum uint64, ok bool) {
	f, err := os.Open(path)
	if err != nil {
		return 0, false
	}
	defer f.Close()
	start := max(offset-tailBytesHashed, 0)
	buf := make([]byte, offset-start)
	if n, _ := f.ReadAt(buf, start); n < len(buf) {
		return 0, false
	}
	h := fnv.New64a()
	_, _ = h.Write(buf)
	return h.Sum64(), true
}
