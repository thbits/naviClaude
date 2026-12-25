package codex

import (
	"sync"
	"testing"

	"github.com/thbits/naviClaude/internal/session"
)

// The detector, the activity poller and the history scan call in from separate goroutines.
func TestConcurrentReaders(t *testing.T) {
	h, home := newHome(t)
	path := rolloutOf(t, home, idParent)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				s := &session.Session{PaneTitle: titleOf("Ready", idParent, "Run sleep 20"), Args: "codex"}
				h.Enrich(s)
				if s.ID != idParent || s.SessionFile != path {
					t.Errorf("Enrich = %q %q", s.ID, s.SessionFile)
					return
				}
				h.NativeStatus(s)
				_, _ = h.LoadActivity(s)
				_, _ = h.LoadMetrics(s)
				_, _ = h.LoadChangedFiles(s)
				switch i % 4 {
				case 0:
					_, _, _ = h.ScanClosedAndAll(0, map[string]bool{idParent: true})
				case 1:
					_, _ = h.Summaries()
				case 2:
					_, _ = h.ComputeStats(1, "all")
				case 3:
					appendLine(t, path, `{"timestamp":"2026-12-24T21:00:00.000Z","ordinal":200,"type":"event_msg","payload":{"type":"token_count","info":null}}`)
				}
			}
		}(i)
	}
	wg.Wait()
}
