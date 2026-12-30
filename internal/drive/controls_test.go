package drive

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

var footers = map[string]string{
	ModeManual:      "⏸ manual mode on · ? for shortcuts",
	ModeAcceptEdits: "⏵⏵ accept edits on (shift+tab to cycle)",
	ModePlan:        "⏸ plan mode on (shift+tab to cycle) · esc to interrupt",
	modeBypass:      "⏵⏵ bypass permissions on (shift+tab to cycle)",
	ModeAuto:        "⏵⏵ auto mode on (shift+tab to cycle) · ← for agents",
}

// modePane cycles through order on BTab, recording every mode it was ever in.
func modePane(order []string, start string) (*scripted, *[]string) {
	i := slices.Index(order, start)
	seen := []string{}
	p := &scripted{screen: idleScreen(footers[start])}
	p.on = func(p *scripted, key string) {
		if key == "BTab" {
			i = (i + 1) % len(order)
			seen = append(seen, order[i])
			p.screen = idleScreen(footers[order[i]])
		}
	}
	return p, &seen
}

func TestSetMode(t *testing.T) {
	four := []string{ModeManual, ModeAcceptEdits, ModePlan, ModeAuto}
	for _, bypass := range []bool{false, true} {
		order := four
		if bypass {
			order = cycle
		}
		for _, from := range order {
			for _, to := range four {
				p, seen := modePane(order, from)
				d := newDriver(p)
				d.bypass = func(string) bool { return bypass }
				id := pane(t)
				cur, all, err := d.Mode(context.Background(), id, nil)
				if err != nil || cur != from {
					t.Fatalf("Mode = %q, %v; want %q", cur, err, from)
				}
				err = d.SetMode(context.Background(), id, nil, to)
				if slices.Contains(*seen, modeBypass) {
					t.Fatalf("%s to %s passed through bypass", from, to)
				}
				if ok := from == to || slices.Contains(all, to); ok != (err == nil) {
					t.Errorf("bypass=%v %s to %s: offered %v, err %v", bypass, from, to, all, err)
				}
				if err != nil && len(*seen) > 0 {
					t.Errorf("%s to %s pressed keys and failed", from, to)
				}
			}
		}
	}
}

func TestSetModeWithoutAuto(t *testing.T) {
	p, _ := modePane([]string{ModeManual, ModeAcceptEdits, ModePlan}, ModePlan)
	d := newDriver(p)
	d.bypass = func(string) bool { return false }
	id := pane(t)
	if err := d.SetMode(context.Background(), id, nil, ModeAuto); !errors.Is(err, ErrInvalid) {
		t.Fatalf("err = %v", err)
	}
	if cur, _, _ := d.Mode(context.Background(), id, nil); cur != ModePlan {
		t.Errorf("after: %q", cur)
	}
}

func TestSetModeLeavesMissedBypass(t *testing.T) {
	p, seen := modePane(cycle, ModePlan)
	d := newDriver(p)
	d.bypass = func(string) bool { return false }
	if err := d.SetMode(context.Background(), pane(t), nil, ModeAuto); err == nil {
		t.Fatal("want an error")
	}
	if !slices.Equal(*seen, []string{modeBypass, ModeAuto}) {
		t.Errorf("seen %v", *seen)
	}
}

func TestSetModeNeverInADialog(t *testing.T) {
	out, err := os.ReadFile("testdata/trust-folder.txt")
	if err != nil {
		t.Fatal(err)
	}
	p := &scripted{screen: string(out)}
	if err := newDriver(p).SetMode(context.Background(), pane(t), nil, ModePlan); err == nil || len(p.keys) > 0 {
		t.Fatalf("err %v keys %v", err, p.keys)
	}
}

const switchAsk = "▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔\n  Switch model?\n\n  ❯ 1. Yes, switch to Sonnet 5.6\n    2. No, go back\n\n  enter to confirm · esc to cancel"

func transcriptScreen(history, box string) string {
	return history + "\n\n" + rule + "\n❯ " + box + "\n" + rule + "\n  ⏸ manual mode on"
}

func TestSetModelConfirms(t *testing.T) {
	old := "❯ /model sonnet\n  ⎿  Kept model as Haiku 5.5"
	p := &scripted{screen: transcriptScreen(old, "")}
	p.on = func(p *scripted, key string) {
		switch {
		case strings.HasPrefix(key, "text:"):
			p.screen = transcriptScreen(old, key[5:])
		case key == "Enter" && p.screen != switchAsk:
			p.screen = switchAsk
		case key == "Enter":
			p.screen = transcriptScreen(old+"\n\n❯ /model sonnet\n  ⎿  Set model to Sonnet 5.6 and saved as your default for\n     new sessions", "")
		}
	}
	if err := newDriver(p).Type(context.Background(), pane(t), "/model sonnet"); err != nil {
		t.Fatal(err, p.keys)
	}
}

func TestSetEffortRefusals(t *testing.T) {
	p := &scripted{screen: idleScreen("⏸ manual mode on · esc to interrupt")}
	d := newDriver(p)
	for _, err := range []error{
		d.SetEffort(context.Background(), pane(t), nil, "low"),
		d.SetEffort(context.Background(), pane(t), nil, "ultracode"),
		d.SetModel(context.Background(), pane(t), nil, "bogus"),
		d.Type(context.Background(), pane(t), "/help"),
	} {
		if err == nil {
			t.Error("want an error")
		}
	}
	if len(p.keys) > 0 {
		t.Errorf("keys %v", p.keys)
	}
}

func TestUnqueue(t *testing.T) {
	waiting := transcriptScreen("❯ first\n\n❯ second\n  ⎿  Queued · ctrl+enter to send now", "")
	log := filepath.Join(t.TempDir(), "s.jsonl")
	for name, popAll := range map[string]bool{"queued": true, "history": false} {
		os.WriteFile(log, []byte("{}\n"), 0o600)
		p := &scripted{screen: waiting}
		box := []string{"first", "second"}
		p.on = func(p *scripted, key string) {
			switch key {
			case "Up":
				if popAll {
					f, _ := os.OpenFile(log, os.O_APPEND|os.O_WRONLY, 0o600)
					for _, m := range box {
						f.WriteString(`{"type":"queue-operation","operation":"popAll","content":"` + m + `"}` + "\n")
					}
					f.Close()
				}
			case "BSpace":
				box = box[:max(len(box)-1, 0)]
			default:
				return
			}
			p.screen = transcriptScreen("working", strings.Join(box, "\n  "))
		}
		got, err := newDriver(p).Unqueue(context.Background(), pane(t), nil, log)
		if popAll && (got != "first\nsecond" || err != nil) {
			t.Errorf("%s: %q %v", name, got, err)
		}
		if !popAll && !errors.Is(err, ErrChanged) {
			t.Errorf("%s: %q %v", name, got, err)
		}
		if len(box) != 0 {
			t.Errorf("%s: left %v", name, box)
		}
	}
}
