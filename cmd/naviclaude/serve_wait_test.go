package main

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/thbits/naviClaude/internal/harness/claude"
	"github.com/thbits/naviClaude/internal/session"
)

// get asks h as a signed-in browser.
func get(h http.Handler, ctx context.Context, url string, hdr ...string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("GET", url, nil).WithContext(ctx)
	r.AddCookie(&http.Cookie{Name: webCookieHost, Value: "the-key"})
	for i := 0; i+1 < len(hdr); i += 2 {
		r.Header.Set(hdr[i], hdr[i+1])
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func revOf(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	var out struct{ Rev string }
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || out.Rev == "" {
		t.Fatalf("answer %d %q has no rev (%v)", w.Code, w.Body, err)
	}
	return out.Rev
}

func TestStateIsHeldUntilItChanges(t *testing.T) {
	var calls []string
	web := fakeWeb(t, &calls)
	var mu sync.Mutex
	rows := []webRow{{PaneID: "%1", ID: "s1", Status: stIdle, LastActivity: "2026-01-02T03:04:05Z"}}
	set := func(change func(r *webRow)) {
		mu.Lock()
		defer mu.Unlock()
		rows = []webRow{rows[0]}
		change(&rows[0])
	}
	web.state = func() (webState, error) {
		mu.Lock()
		defer mu.Unlock()
		return webState{Groups: []webGroup{{Name: "work", Rows: rows}}}, nil
	}
	h := web.pages()
	ctx := context.Background()

	first := get(h, ctx, "/api/state")
	rev := revOf(t, first)
	if again := get(h, ctx, "/api/state?rev="+rev); again.Code != 200 || revOf(t, again) != rev {
		t.Errorf("without a wait the same list is not answered at once: %d", again.Code)
	}

	start := time.Now()
	if w := get(h, ctx, "/api/state?wait=1&rev="+rev); w.Code != http.StatusNoContent || time.Since(start) < 900*time.Millisecond {
		t.Errorf("nothing changed: answered %d after %v, want 204 after the wait", w.Code, time.Since(start))
	}

	// A time some seconds on is no change; a new status is, and is answered while the wait runs.
	set(func(r *webRow) { r.LastActivity = "2026-01-02T03:04:09Z" })
	time.AfterFunc(200*time.Millisecond, func() { set(func(r *webRow) { r.Status = stWorking }) })
	start = time.Now()
	w := get(h, ctx, "/api/state?wait=20&visible=1&open=%251&rev="+rev)
	if d := time.Since(start); w.Code != 200 || revOf(t, w) == rev || !strings.Contains(w.Body.String(), stWorking) || d > 2*time.Second {
		t.Errorf("a change was answered with %d %q after %v", w.Code, w.Body, d)
	}
	me := web.auth.devices
	a, _ := me.Access()
	if id := a.Devices[0].ID; !web.looksAt(id, "%1") || web.looksAt(id, "%2") || web.looksAt("another", "%1") {
		t.Error("a page with %1 open must count as looking at that session, on that device")
	}
	get(h, ctx, "/api/state?visible=1")
	if !web.looksAt(a.Devices[0].ID, "%2") {
		t.Error("a page that shows the list looks at every session")
	}

	// A client that leaves ends its request at once, and is not counted as held any more.
	gone, leave := context.WithCancel(ctx)
	time.AfterFunc(100*time.Millisecond, leave)
	start = time.Now()
	get(h, gone, "/api/state?wait=20&rev="+revOf(t, w))
	if d := time.Since(start); d > time.Second || web.held.Load() != 0 {
		t.Errorf("a request whose client left ran %v; %d still held", d, web.held.Load())
	}

	// One request too many is answered like one that asked for no wait.
	web.held.Store(webMaxHeld)
	start = time.Now()
	if over := get(h, ctx, "/api/state?wait=20&rev="+revOf(t, w)); over.Code != 200 || time.Since(start) > 500*time.Millisecond {
		t.Errorf("past the cap: %d after %v, want the list at once", over.Code, time.Since(start))
	}
	if web.held.Load() != webMaxHeld {
		t.Errorf("held = %d after a refused hold, want it unchanged", web.held.Load())
	}
}

func TestPageIsNotVisibleUntilOneSaysSo(t *testing.T) {
	var calls []string
	web := fakeWeb(t, &calls)
	h := web.pages()
	get(h, context.Background(), "/api/state")
	if a, _ := web.auth.devices.Access(); web.looksAt(a.Devices[0].ID, "%1") {
		t.Error("a request that did not say visible=1 counts as a page on screen")
	}
}

func TestTasksAreHeldUntilTheyChange(t *testing.T) {
	var calls []string
	web := fakeWeb(t, &calls)
	var mu sync.Mutex
	agents := []webAgent{{ID: "a1", Running: true, LastActivity: "2026-01-02T03:04:05Z"}}
	replaced := false
	web.tasks = func(webSession) webTasks {
		mu.Lock()
		defer mu.Unlock()
		return webTasks{Agents: agents}
	}
	find := web.find
	web.find = func(pane string, fresh bool) (webSession, bool, error) {
		ws, ok, err := find(pane, fresh)
		mu.Lock()
		defer mu.Unlock()
		if replaced {
			ws.s.ID = "s9"
		}
		return ws, ok, err
	}
	h := web.pages()
	ctx := context.Background()
	const url = "/api/tasks?pane=%251&session=s1"
	rev := revOf(t, get(h, ctx, url))

	// A running agent's last move is no news; its end is.
	time.AfterFunc(100*time.Millisecond, func() {
		mu.Lock()
		agents = []webAgent{{ID: "a1", Running: true, LastActivity: "2026-01-02T03:04:30Z"}}
		mu.Unlock()
	})
	start := time.Now()
	if w := get(h, ctx, url+"&wait=2&rev="+rev); w.Code != http.StatusNoContent || time.Since(start) < 1900*time.Millisecond {
		t.Errorf("an agent still running: answered %d after %v, want 204 after the wait", w.Code, time.Since(start))
	}
	time.AfterFunc(100*time.Millisecond, func() {
		mu.Lock()
		agents = []webAgent{{ID: "a1", LastActivity: "2026-01-02T03:04:31Z"}}
		mu.Unlock()
	})
	if w := get(h, ctx, url+"&wait=20&rev="+rev); w.Code != 200 || revOf(t, w) == rev {
		t.Errorf("an agent that ended: answered %d %q", w.Code, w.Body)
	} else {
		rev = revOf(t, w)
	}
	time.AfterFunc(100*time.Millisecond, func() {
		mu.Lock()
		replaced = true
		mu.Unlock()
	})
	if w := get(h, ctx, url+"&wait=20&rev="+rev); w.Code != http.StatusConflict {
		t.Errorf("the pane took another session while held: answered %d %q, want 409", w.Code, w.Body)
	}
}

func TestChatIsHeldUntilTheTranscriptGrows(t *testing.T) {
	var calls []string
	web := fakeWeb(t, &calls)
	file := filepath.Join(t.TempDir(), "s1.jsonl")
	add := func(line string) {
		f, err := os.OpenFile(file, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		if err != nil {
			t.Error(err)
			return
		}
		defer f.Close()
		_, _ = f.WriteString(line + "\n")
	}
	var mu sync.Mutex
	replaced := false
	find := web.find
	web.find = func(pane string, fresh bool) (webSession, bool, error) {
		ws, ok, err := find(pane, fresh)
		mu.Lock()
		defer mu.Unlock()
		if replaced {
			ws.s.ID = "s9"
		}
		return ws, ok, err
	}
	web.file = func(*session.Session, string) string { return file }
	// A line that starts with "say" is a message; any other is bookkeeping the chat leaves out.
	web.chat = func(_ *session.Session, _ string, offset int64) (claude.Chat, error) {
		data, err := os.ReadFile(file)
		if err != nil || offset < 0 || offset > int64(len(data)) {
			return claude.Chat{Reset: true, End: int64(len(data))}, nil
		}
		c := claude.Chat{Start: offset, End: int64(len(data))}
		for _, l := range strings.Split(strings.TrimSpace(string(data[offset:])), "\n") {
			if strings.HasPrefix(l, "say") {
				c.Items = append(c.Items, claude.ChatItem{Role: "assistant", Text: l})
			}
		}
		return c, nil
	}
	h := web.pages()
	ctx := context.Background()
	read := func(offset int64, wait int) (claude.Chat, int, time.Time) {
		t.Helper()
		w := get(h, ctx, "/api/chat?pane=%251&session=s1&offset="+strconv.FormatInt(offset, 10)+"&wait="+strconv.Itoa(wait))
		var c claude.Chat
		if w.Code == 200 {
			if err := json.Unmarshal(w.Body.Bytes(), &c); err != nil {
				t.Fatal(err)
			}
		}
		return c, w.Code, time.Now()
	}
	size := func() int64 {
		fi, err := os.Stat(file)
		if err != nil {
			t.Fatal(err)
		}
		return fi.Size()
	}

	// A new session has no transcript until its first message: nothing to say until then.
	start := time.Now()
	if c, code, at := read(0, 1); code != 200 || len(c.Items) != 0 || at.Sub(start) < 900*time.Millisecond {
		t.Errorf("a session with no transcript yet: %d %+v after %v, want no items after the wait", code, c, at.Sub(start))
	}
	time.AfterFunc(150*time.Millisecond, func() { add("say first") })
	start = time.Now()
	if c, code, at := read(0, 20); code != 200 || len(c.Items) != 1 || at.Sub(start) > time.Second {
		t.Fatalf("a chat with something new was held: %d %+v after %v", code, c, at.Sub(start))
	}
	end := size()
	start = time.Now()
	if c, code, at := read(end, 1); code != 200 || len(c.Items) != 0 || c.End != end || at.Sub(start) < 900*time.Millisecond {
		t.Errorf("nothing new: %d %+v after %v, want no items after the wait", code, c, at.Sub(start))
	}

	// Bookkeeping alone is not answered; the message after it is, within the promised time.
	var wrote time.Time
	time.AfterFunc(150*time.Millisecond, func() { add("meta") })
	time.AfterFunc(600*time.Millisecond, func() {
		add("say more")
		mu.Lock()
		wrote = time.Now()
		mu.Unlock()
	})
	c, code, at := read(end, 20)
	mu.Lock()
	late := at.Sub(wrote)
	mu.Unlock()
	if code != 200 || len(c.Items) != 1 || c.Items[0].Text != "say more" || c.End != size() || late > 300*time.Millisecond {
		t.Errorf("a new message: %d %+v, %v after it was written", code, c, late)
	}

	time.AfterFunc(100*time.Millisecond, func() {
		mu.Lock()
		replaced = true
		mu.Unlock()
	})
	start = time.Now()
	if _, code, at := read(size(), 20); code != http.StatusConflict || at.Sub(start) > 3*time.Second {
		t.Errorf("the pane took another session while held: %d after %v, want 409", code, at.Sub(start))
	}
	if web.held.Load() != 0 {
		t.Errorf("%d requests still count as held", web.held.Load())
	}
}

func TestLongTextAnswersAreCompressed(t *testing.T) {
	var calls []string
	web := fakeWeb(t, &calls)
	long := strings.Repeat("a session with a long title ", 100)
	rows := 1
	web.state = func() (webState, error) {
		return webState{Groups: []webGroup{{Name: "work", Rows: make([]webRow, rows)}}, Counts: map[string]int{long[:rows]: 1}}, nil
	}
	h := web.pages()
	ctx := context.Background()
	unzip := func(w *httptest.ResponseRecorder) string {
		t.Helper()
		if w.Header().Get("Content-Encoding") != "gzip" {
			return ""
		}
		z, err := gzip.NewReader(w.Body)
		if err != nil {
			t.Fatal(err)
		}
		out, err := io.ReadAll(z)
		if err != nil {
			t.Fatal(err)
		}
		return string(out)
	}

	plain := get(h, ctx, "/api/state")
	rows = 40
	big := get(h, ctx, "/api/state", "Accept-Encoding", "gzip, br")
	if got := unzip(big); !json.Valid([]byte(got)) || !strings.Contains(got, `"rev"`) || big.Header().Get("Content-Length") != "" || big.Header().Get("Vary") != "Accept-Encoding" {
		t.Errorf("a long list for a browser that takes gzip: headers %v, body %q", big.Header(), got)
	}
	if unasked := get(h, ctx, "/api/state"); unasked.Header().Get("Content-Encoding") != "" || !json.Valid(unasked.Body.Bytes()) {
		t.Errorf("a browser that did not ask got %v", unasked.Header())
	}
	rows = 1
	if small := get(h, ctx, "/api/state", "Accept-Encoding", "gzip"); small.Header().Get("Content-Encoding") != "" || small.Body.String() != plain.Body.String() {
		t.Errorf("a short answer was changed: %v %q", small.Header(), small.Body)
	}
	page, _ := webFiles.ReadFile("web/app.js")
	if js := get(h, ctx, "/app.js", "Accept-Encoding", "gzip"); unzip(js) != string(page) || !strings.Contains(js.Header().Get("Content-Type"), "javascript") {
		t.Errorf("the page's script: headers %v", js.Header())
	}
	if part := get(h, ctx, "/app.js", "Accept-Encoding", "gzip", "Range", "bytes=0-9"); part.Code != http.StatusPartialContent || part.Body.Len() != 10 {
		t.Errorf("a part of a file: %d, %d bytes", part.Code, part.Body.Len())
	}
	if none := get(h, ctx, "/api/prompt?pane=%251&session=s1", "Accept-Encoding", "gzip"); none.Code != http.StatusNoContent || none.Body.Len() != 0 {
		t.Errorf("an answer with no body: %d %q", none.Code, none.Body)
	}
	if missing := get(h, ctx, "/api/chat?pane=%259&session=s1", "Accept-Encoding", "gzip"); missing.Code != http.StatusNotFound || missing.Header().Get("Content-Encoding") != "" {
		t.Errorf("an error: %d %v", missing.Code, missing.Header())
	}
}
