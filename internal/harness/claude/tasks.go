package claude

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/thbits/naviClaude/internal/session"
)

// BackgroundTask is a background shell or monitor a session started, running or ended.
type BackgroundTask struct {
	ID          string
	Command     string
	Description string
	Monitor     bool
	Running     bool
	Started     time.Time
	output      string
}

var (
	// ErrNotRead reports a session whose transcripts are still being read for the first time.
	ErrNotRead = errors.New("the session's transcript is still being read")
	// ErrNoTask reports a task id the session never started, or one with no output file.
	ErrNoTask = errors.New("no such background task")
)

// shellOutputMax is how much of a shell's output is returned, from its end.
const shellOutputMax = 64 << 10

// SessionTasks lists the background shells and monitors of s, newest first, as LoadActivity last
// read them. It reads no transcript itself: ok is false until that first, possibly long, read is done.
func SessionTasks(s *session.Session) (tasks []BackgroundTask, ok bool) {
	path := transcriptPath(s)
	if path == "" {
		return nil, true
	}
	var since time.Time
	if s.PID > 0 {
		since = lookupProc(s.PID).start
	}
	files := []string{path}
	for _, f := range viewRoster(path, since).files {
		files = append(files, f.path)
	}
	shellMu.Lock()
	defer shellMu.Unlock()
	if readLedger(path, since) == nil {
		return nil, false
	}
	launched := map[string]bgTask{}
	ended := map[string]bool{}
	for _, f := range files {
		l := readLedger(f, since)
		if l == nil {
			continue
		}
		for task, bt := range l.launched {
			launched[task] = bt
		}
		for id := range l.ended {
			ended[id] = true
		}
	}
	now := time.Now()
	for task, bt := range launched {
		tasks = append(tasks, BackgroundTask{
			ID:          task,
			Command:     session.Printable(bt.call.command),
			Description: session.Printable(bt.call.description),
			Monitor:     bt.monitor,
			Running:     bt.running(task, ended, now),
			Started:     bt.at,
			output:      bt.output,
		})
	}
	slices.SortFunc(tasks, func(a, b BackgroundTask) int {
		if c := b.Started.Compare(a.Started); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	return tasks, true
}

// lastResume is when a message last started the subagent with this transcript again, as its
// ledger last read it; zero when it never was, or that is not known right now.
func lastResume(file string, since time.Time) time.Time {
	shellMu.Lock()
	defer shellMu.Unlock()
	if l := readLedger(file, since); l != nil {
		return l.resumed
	}
	return time.Time{}
}

// ShellOutput returns the end of the output of background shell id of s and whether it still
// runs. Only a file the session's own transcript recorded for that task is read.
func ShellOutput(s *session.Session, id string) (out string, running bool, err error) {
	tasks, ok := SessionTasks(s)
	if !ok {
		return "", false, ErrNotRead
	}
	i := slices.IndexFunc(tasks, func(t BackgroundTask) bool { return t.ID == id })
	if i < 0 || id == "" || filepath.Base(tasks[i].output) != id+".output" {
		return "", false, ErrNoTask
	}
	f, err := os.Open(tasks[i].output)
	if os.IsNotExist(err) {
		return "", tasks[i].Running, nil // cleaned up, or nothing written yet
	}
	if err != nil {
		return "", false, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() {
		return "", false, ErrNoTask
	}
	from := max(0, fi.Size()-shellOutputMax)
	data, err := io.ReadAll(io.NewSectionReader(f, from, fi.Size()-from))
	if err != nil {
		return "", false, err
	}
	text := strings.ToValidUTF8(string(data), "")
	if from > 0 {
		// Start at a line, since the cut most likely fell inside one.
		if nl := strings.IndexByte(text, '\n'); nl >= 0 {
			text = text[nl+1:]
		}
	}
	return stripANSIBasic(text), tasks[i].Running, nil
}
