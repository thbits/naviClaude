package drive

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

const permAsk = "────────────────────────────────────────\n Bash command\n\n   rm -rf build\n\n Do you want to proceed?\n ❯ 1. Yes\n   2. No\n\n esc to cancel · tab to amend"

const onePending = "❯ first\n  ⎿  Queued · ctrl+enter to send now"

func popAll(log, content string) {
	f, _ := os.OpenFile(log, os.O_APPEND|os.O_WRONLY, 0o600)
	f.WriteString(`{"type":"queue-operation","operation":"popAll","content":"` + content + `"}` + "\n")
	f.Close()
}

func emptyLog(t *testing.T) string {
	log := filepath.Join(t.TempDir(), "s.jsonl")
	os.WriteFile(log, []byte("{}\n"), 0o600)
	return log
}

// A prompt that opens while the transcript is polled must not get the re-queueing Enter.
func TestUnqueuePasteNeverEntersAPrompt(t *testing.T) {
	log := emptyLog(t)
	p := &scripted{screen: transcriptScreen(onePending, "")}
	var hit []string
	p.on = func(p *scripted, key string) {
		if p.screen == permAsk {
			hit = append(hit, key)
		}
		if key == "Up" {
			p.screen = transcriptScreen("working", "[Pasted text #1 +20 lines]")
			go func() {
				time.Sleep(5 * time.Millisecond)
				p.mu.Lock()
				p.screen = permAsk
				p.mu.Unlock()
				popAll(log, "[Pasted text #1 +20 lines]")
			}()
		}
	}
	d := newDriver(p)
	d.step = 500 * time.Millisecond
	if _, err := d.Unqueue(context.Background(), pane(t), nil, log); err == nil || len(hit) > 0 {
		t.Fatalf("err %v, keys into the prompt %q", err, hit)
	}
}

// queuedBox is a pane holding three queued lines; each BSpace removes one.
func queuedBox(log string, onErase func(p *scripted, left int) bool) (*scripted, *[]string) {
	box := []string{"alpha", "beta", "gamma"}
	var into []string
	p := &scripted{screen: transcriptScreen(onePending, "")}
	p.on = func(p *scripted, key string) {
		if p.screen == permAsk {
			into = append(into, key)
			return
		}
		switch key {
		case "Up":
			popAll(log, `alpha\nbeta\ngamma`)
		case "BSpace":
			box = box[:max(len(box)-1, 0)]
			if onErase(p, len(box)) {
				return
			}
		default:
			return
		}
		p.screen = transcriptScreen("working", strings.Join(box, "\n  "))
	}
	return p, &into
}

func TestUnqueueCutShortStillReturnsTheText(t *testing.T) {
	log := emptyLog(t)
	p, into := queuedBox(log, func(p *scripted, left int) bool {
		if left == 1 {
			p.screen = permAsk
		}
		return left == 1
	})
	got, err := newDriver(p).Unqueue(context.Background(), pane(t), nil, log)
	if got != "alpha\nbeta\ngamma" || err == nil || len(*into) > 0 {
		t.Fatalf("got %q, err %v, keys into the prompt %q", got, err, *into)
	}
}

func TestUnqueueFinishesAfterThePhoneLeaves(t *testing.T) {
	log := emptyLog(t)
	ctx, cancel := context.WithCancel(context.Background())
	p, _ := queuedBox(log, func(*scripted, int) bool { cancel(); return false })
	got, err := newDriver(p).Unqueue(ctx, pane(t), nil, log)
	if got != "alpha\nbeta\ngamma" || err != nil {
		t.Fatalf("got %q, err %v", got, err)
	}
}

// Ctrl+U and BSpace are each checked: a prompt that opens between them gets neither.
func TestEraseLooksBeforeEveryKey(t *testing.T) {
	var into []string
	p := &scripted{screen: transcriptScreen("working", "draft")}
	p.on = func(p *scripted, key string) {
		if p.screen == permAsk {
			into = append(into, key)
		}
		p.screen = permAsk
	}
	newDriver(p).erase(context.Background(), pane(t), "draft", mainBox)
	if len(into) > 0 {
		t.Fatalf("keys into the prompt %q", into)
	}
}

func TestBackOutLooksFirst(t *testing.T) {
	p := &scripted{screen: permAsk}
	newDriver(p).backOut(context.Background(), pane(t))
	if len(p.keys) > 0 {
		t.Fatalf("keys %q", p.keys)
	}
}

func TestAutoOfferedAgainAfterAFailure(t *testing.T) {
	p, _ := modePane([]string{ModeManual, ModeAcceptEdits, ModePlan}, ModeManual)
	d := newDriver(p)
	d.bypass = func(string) bool { return false }
	id := pane(t)
	if err := d.SetMode(context.Background(), id, nil, ModeAuto); err == nil {
		t.Fatal("auto is not in this cycle")
	}
	d.tm, _ = modePane([]string{ModeManual, ModeAcceptEdits, ModePlan, ModeAuto}, ModeManual)
	if _, all, _ := d.Mode(context.Background(), id, nil); !slices.Contains(all, ModeAuto) {
		t.Fatalf("modes %v", all)
	}
	if err := d.SetMode(context.Background(), id, nil, ModeAuto); err != nil {
		t.Fatal(err)
	}
}
