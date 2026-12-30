package drive

import (
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// scripted is a pane whose screen only changes when a test's handler says so.
type scripted struct {
	mu     sync.Mutex
	screen string
	keys   []string
	copy   bool
	on     func(p *scripted, key string) // key is a name, "text:…" or "paste:…"
}

func (p *scripted) CapturePaneOutput(string) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.screen, nil
}

func (p *scripted) input(k string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.keys = append(p.keys, k)
	if p.on != nil {
		p.on(p, k)
	}
	return nil
}

func (p *scripted) SendKeys(_, key string) error   { return p.input(key) }
func (p *scripted) SendText(_, text string) error  { return p.input("text:" + text) }
func (p *scripted) PasteText(_, text string) error { return p.input("paste:" + text) }
func (p *scripted) InCopyMode(string) bool         { return p.copy }

func newDriver(tm Tmux) *Driver {
	d := NewWith(tm)
	d.poll, d.step, d.settle = time.Millisecond, 30*time.Millisecond, time.Millisecond
	return d
}

var panes int

// pane names are unique so tests never share a lock or a stop timer.
func pane(t *testing.T) string {
	panes++
	return fmt.Sprintf("%%%s-%d", t.Name(), panes)
}

const rule = "────────────────────────────────────────────────────────────"

func idleScreen(footer string) string {
	return "⏺ done\n\n" + rule + "\n❯ \n" + rule + "\n  " + footer
}

type simAgent struct {
	desc    string
	running bool
}

// sim is just enough of Claude Code's main view, subagent panel and /tasks dialog.
type sim struct {
	agents []simAgent
	view   int // 0 main, n = agents[n-1]
	cursor int // panel cursor, -1 = input box
	tasks  bool
	task   int // /tasks cursor
	input  string
	dialog string

	delivered  map[string]string
	violations []string
	keys       []string
	hook       func(s *sim, key string) bool // true swallows the key
	label      func(desc string) string      // rule label of an agent's view
}

func newSim(agents ...simAgent) *sim {
	return &sim{agents: agents, cursor: -1, delivered: map[string]string{}}
}

// panel lists main and then the running agents, plus the one being viewed.
func (s *sim) panel() []int {
	rows := []int{0}
	for i, a := range s.agents {
		if a.running || s.view == i+1 {
			rows = append(rows, i+1)
		}
	}
	if len(rows) == 1 {
		return nil
	}
	return rows
}

// listed is the /tasks order: running first.
func (s *sim) listed() []int {
	var out []int
	for _, running := range []bool{true, false} {
		for i, a := range s.agents {
			if a.running == running {
				out = append(out, i)
			}
		}
	}
	return out
}

func (s *sim) CapturePaneOutput(string) (string, error) {
	if s.dialog != "" {
		return s.dialog, nil
	}
	var b strings.Builder
	b.WriteString("⏺ launched\n\n")
	if s.tasks && len(s.agents) == 1 && s.agents[0].running { // one task opens straight into its detail
		return "⏺ launched\n\n" + strings.Repeat("▔", 60) + "\n  " + s.agents[0].desc +
			"\n  general-purpose · 20s · 25.1k tokens\n\n  Progress\n  › Bash(sleep 100)\n\n" +
			"  ← to go back · x to stop · f to foreground · enter/space\n  to close · esc to close", nil
	}
	if s.tasks {
		b.WriteString(strings.Repeat("▔", 60) + "\n  Background\n\n    Completed\n")
		for n, i := range s.listed() {
			mark, state := "  ", "done · Haiku"
			if n == s.task {
				mark = "❯ "
			}
			if s.agents[i].running {
				state = "running · Haiku"
			}
			name := []rune(s.agents[i].desc)
			if len(name) > 30 {
				name = append(name[:29], '…')
			}
			fmt.Fprintf(&b, "  %s✔ %s     %s\n", mark, string(name), state)
		}
		b.WriteString("\n  x to stop · f to foreground · enter to view · esc to\n  close")
		return b.String(), nil
	}
	label, hint := "", ""
	if s.view > 0 {
		label, hint = s.agents[s.view-1].desc, "\x1b[2mMessage @general-purpose…\x1b[0m"
		if s.label != nil {
			label = s.label(label)
		}
	}
	text := s.input
	if text == "" {
		text = hint
	}
	if label != "" {
		fmt.Fprintf(&b, " %s ─\n", label)
	} else {
		b.WriteString(rule + "\n")
	}
	b.WriteString("❯ " + strings.ReplaceAll(text, "\n", "\n  ") + "\n" + rule + "\n  ⏸ manual mode on\n")
	if rows := s.panel(); rows != nil {
		b.WriteString("\n")
		for n, i := range rows {
			mark, dot, name := "  ", "◯", "main"
			if n == s.cursor {
				mark = "❯ "
			}
			if i == s.view {
				dot = "⏺"
			}
			if i > 0 {
				name = "general-purpose  Running sleep 6…  3s"
			}
			fmt.Fprintf(&b, "%s%s %s\n", mark, dot, name)
		}
	}
	return b.String(), nil
}

func (s *sim) bad(what string) { s.violations = append(s.violations, what) }

func (s *sim) key(k string) error {
	s.keys = append(s.keys, k)
	if s.hook != nil && s.hook(s, k) {
		return nil
	}
	if s.dialog != "" {
		s.bad("key into a prompt: " + k)
		return nil
	}
	if text, ok := strings.CutPrefix(k, "text:"); ok {
		s.input += text
		return nil
	}
	rows := s.panel()
	switch {
	case k == "Left" || k == "C-c":
		s.bad(k)
	case s.tasks && k == "Escape":
		s.tasks = false
	case s.tasks && k == "Down":
		s.task = min(s.task+1, len(s.agents)-1)
	case s.tasks && k == "Up":
		s.task = max(s.task-1, 0)
	case s.tasks && k == "Enter":
		s.tasks, s.view, s.cursor = false, s.listed()[s.task]+1, -1
	case k == "Escape":
		s.bad("Escape outside a dialog")
	case k == "Down" && len(rows) > 0:
		s.cursor = min(s.cursor+1, len(rows)-1)
	case k == "Up" && s.cursor >= 0:
		s.cursor--
	case k == "Up" && s.input == "":
		s.bad("Up on an empty prompt")
	case k == "Enter" && s.cursor >= 0:
		s.view = rows[s.cursor]
		s.cursor = slices.Index(s.panel(), s.view)
	case k == "Enter" && s.input == "/tasks" && s.view == 0:
		s.input, s.tasks, s.task = "", true, 0
	case k == "Enter" && s.input != "":
		if s.view == 0 {
			s.bad("sent to main: " + s.input)
		} else {
			s.delivered[s.agents[s.view-1].desc] += s.input
		}
		s.input = ""
	case k == "C-u" || k == "BSpace":
		s.input = ""
	}
	return nil
}

func (s *sim) SendKeys(_, k string) error     { return s.key(k) }
func (s *sim) SendText(_, text string) error  { return s.key("text:" + text) }
func (s *sim) PasteText(_, text string) error { return s.key("paste:" + text) }
func (s *sim) InCopyMode(string) bool         { return false }
