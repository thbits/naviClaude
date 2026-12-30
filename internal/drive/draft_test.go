package drive

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
)

// draftPane holds rows in its box; BSpace takes the last one away.
func draftPane(footer string, rows ...string) *scripted {
	show := func() string {
		return "working\n\n" + rule + "\n❯ " + strings.Join(rows, "\n  ") + "\n" + rule + "\n  " + footer
	}
	p := &scripted{screen: show()}
	p.on = func(p *scripted, key string) {
		if key == "BSpace" && len(rows) > 0 {
			rows = rows[:len(rows)-1]
			p.screen = show()
		}
	}
	return p
}

func prompts(t *testing.T, contents ...string) string {
	log := emptyLog(t)
	f, _ := os.OpenFile(log, os.O_APPEND|os.O_WRONLY, 0o600)
	defer f.Close()
	for _, c := range contents {
		f.WriteString(`{"type":"user","message":{"role":"user","content":` + c + `}}` + "\n")
	}
	f.WriteString(`{"type":"user","message":{"role":"user","content":[{"type":"text","text":"[Request interrupted by user]"}]}}` + "\n")
	return log
}

const full = "⏵⏵ auto mode on (shift+tab to cycle)"

func TestTakeDraftExactFromTheTranscript(t *testing.T) {
	long := strings.Repeat("word ", 10) + "end\n\nשלום עולם"
	log := prompts(t, `"old"`, `"word word word word word word word word word word end\n\nשלום עולם"`)
	p := draftPane(full, "word word word word word word word word", "word word end", "", "שלום עולם")
	got, err := newDriver(p).TakeDraft(context.Background(), pane(t), nil, log)
	if got != long || err != nil {
		t.Fatalf("got %q, %v", got, err)
	}
}

func TestTakeDraftFromTheScreen(t *testing.T) {
	// 60 columns leave 56 for text: a row is wrapped only when the next word didn't fit
	p := draftPane(full, strings.Repeat("x", 56), strings.Repeat("x", 10),
		strings.TrimSpace(strings.Repeat("aaaa ", 11)), "bbbb cc", "second line")
	got, err := newDriver(p).TakeDraft(context.Background(), pane(t), nil, prompts(t, `"something else"`))
	want := strings.Repeat("x", 66) + "\n" + strings.Repeat("aaaa ", 11) + "bbbb cc\nsecond line"
	if got != want || err != nil {
		t.Fatalf("got %q, %v; want %q", got, err, want)
	}
}

func TestTakeDraftLeavesWhatItCannotRead(t *testing.T) {
	for _, row := range []string{"[Pasted text #1 +20 lines]", "look [Image #2] here"} {
		p := draftPane(full, row)
		got, err := newDriver(p).TakeDraft(context.Background(), pane(t), nil, prompts(t))
		if got != "" || !errors.Is(err, ErrScreen) || len(p.keys) > 0 {
			t.Errorf("%s: got %q, %v, keys %v", row, got, err, p.keys)
		}
	}
	// a box taller than the screen shows only its end, so only the transcript can give it
	tall := &scripted{screen: "─── ↑ 9 more " + strings.Repeat("─", 40) + "\n  the end\n" + rule + "\n  " + full}
	got, err := newDriver(tall).TakeDraft(context.Background(), pane(t), nil, prompts(t))
	if got != "" || err == nil || len(tall.keys) > 0 {
		t.Errorf("tall: got %q, %v, keys %v", got, err, tall.keys)
	}
}

func TestTakeDraftNeverInAPromptOrAnEmptyBox(t *testing.T) {
	for _, screen := range []string{permAsk, idleScreen(full)} {
		p := &scripted{screen: screen}
		if _, err := newDriver(p).TakeDraft(context.Background(), pane(t), nil, prompts(t)); err == nil || len(p.keys) > 0 {
			t.Errorf("err %v, keys %v", err, p.keys)
		}
	}
}

func TestTakeDraftCutShortStillReturnsTheText(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	p := draftPane(full, "alpha", "beta", "gamma")
	erase := p.on
	p.on = func(p *scripted, key string) {
		cancel() // the phone leaving does not stop it, the prompt does
		erase(p, key)
		if key == "BSpace" {
			p.screen = permAsk
		}
	}
	got, err := newDriver(p).TakeDraft(ctx, pane(t), nil, prompts(t))
	if got != "alpha\nbeta\ngamma" || err == nil {
		t.Fatalf("got %q, %v", got, err)
	}
}

// Erasing from mid-text leaves the two ends side by side, which is still ours and nobody's typing.
func TestEraseFromTheMiddle(t *testing.T) {
	box := []string{"first second", "third"}
	p := &scripted{screen: transcriptScreen("working", strings.Join(box, "\n  "))}
	p.on = func(p *scripted, key string) {
		switch key {
		case "C-u":
			box = []string{"ond", "third"}
		case "BSpace":
			box = nil
		}
		p.screen = transcriptScreen("working", strings.Join(box, "\n  "))
		if len(box) == 2 {
			p.screen = transcriptScreen("working", "first\n  ond\n  third")
		}
	}
	if !newDriver(p).erase(context.Background(), pane(t), "first second\nthird", mainBox) {
		t.Fatalf("gave up after %v", p.keys)
	}
}

func TestEraseStopsAtSomeoneElsesTyping(t *testing.T) {
	p := &scripted{screen: transcriptScreen("working", "my draft")}
	p.on = func(p *scripted, key string) { p.screen = transcriptScreen("working", "my draXYZ") }
	if newDriver(p).erase(context.Background(), pane(t), "my draft", mainBox) || len(p.keys) != 1 {
		t.Fatalf("keys %v", p.keys)
	}
}

// With the cursor mid-text, Ctrl+U and BSpace only clear what is before it.
func TestEraseClearsAfterTheCursor(t *testing.T) {
	left, right := "ab", "cd"
	p := &scripted{screen: transcriptScreen("working", left+right)}
	p.on = func(p *scripted, key string) {
		switch key {
		case "C-u":
			left = ""
		case "C-k":
			right = ""
		}
		p.screen = transcriptScreen("working", left+right)
	}
	if !newDriver(p).erase(context.Background(), pane(t), "abcd", mainBox) {
		t.Fatalf("left %q%q after %v", left, right, p.keys)
	}
}

func TestDraftErrorsAreRecognisable(t *testing.T) {
	p := draftPane(full, "half typed")
	err := newDriver(p).Type(context.Background(), pane(t), "hi")
	if !errors.Is(err, ErrDraft) || !errors.Is(err, ErrScreen) || err.Error() != "There is unsent text in the terminal's message box." {
		t.Fatalf("err %v", err)
	}
}
