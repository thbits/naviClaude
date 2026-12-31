package main

import (
	"compress/gzip"
	"encoding/json"
	"hash/fnv"
	"io"
	"maps"
	"mime"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/thbits/naviClaude/internal/harness/claude"
)

// A page asks for the list, a chat and its tasks with the last answer's mark and a wait: the
// request is then held until there is something new, so nothing is sent while nothing happens.

const (
	webMaxWait     = 25 * time.Second // under the server's read timeout, which ends a held request
	webMaxHeld     = 24               // requests held at a time; any more are answered at once
	webMaxHeldHere = 4                // of these by one browser on this computer, which has six connections for all its windows
	webStateTick   = 500 * time.Millisecond
	webChatTick    = 100 * time.Millisecond // a stat of the transcript
	webTasksTick   = time.Second
	webVisibleFor  = 5 * time.Second // how long a page counts as on screen after its last request
	webGzipMin     = 1 << 10
)

// hold asks changed every tick until it says yes, the wait the request asked for is over or the
// client has left. held is false for a request that asked for no wait or is one too many.
func (s *webServer) hold(r *http.Request, every time.Duration, changed func() bool) (yes, held bool) {
	n, _ := strconv.Atoi(r.FormValue("wait"))
	wait := min(time.Duration(max(n, 0))*time.Second, webMaxWait)
	if wait == 0 {
		return false, false
	}
	if s.held.Add(1) > webMaxHeld {
		s.held.Add(-1)
		return false, false
	}
	defer s.held.Add(-1)
	if device, _ := r.Context().Value(signedInAs{}).(string); device != "" && isLoopbackHost(r.Host) {
		if !s.holdHere(device, 1) {
			return false, false
		}
		defer s.holdHere(device, -1)
	}
	over := time.NewTimer(wait)
	defer over.Stop()
	tick := time.NewTicker(every)
	defer tick.Stop()
	for {
		select {
		case <-r.Context().Done():
			return false, true
		case <-over.C:
			return false, true
		case <-tick.C:
			s.cutOff(r)
			if changed() {
				return true, true
			}
		}
	}
}

// holdHere counts device's held requests on this computer's plain address up or down, and
// refuses one too many: with all its connections held, the browser could not even send a message.
func (s *webServer) holdHere(device string, by int) bool {
	s.viewMu.Lock()
	defer s.viewMu.Unlock()
	if by > 0 && s.here[device] >= webMaxHeldHere {
		return false
	}
	if s.here == nil {
		s.here = map[string]int{}
	}
	s.here[device] += by
	return true
}

// withRev writes v, a JSON object, with a "rev" member first: a hash of steady, which is v
// without what changes while nothing happens.
func withRev(v, steady any) (body []byte, rev string, err error) {
	if body, err = json.Marshal(v); err != nil {
		return nil, "", err
	}
	hashed, err := json.Marshal(steady)
	if err != nil {
		return nil, "", err
	}
	sum := fnv.New64a()
	sum.Write(hashed)
	rev = strconv.FormatUint(sum.Sum64(), 36)
	return append([]byte(`{"rev":"`+rev+`",`), body[1:]...), rev, nil
}

func writeBody(w http.ResponseWriter, body []byte) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(body)
}

// steady is the list with its times to half a minute: a working session's moves every second,
// and the page shows minutes, so it is told often enough to never show a wrong one.
func (st webState) steady() webState {
	st.Groups = slices.Clone(st.Groups)
	for i, g := range st.Groups {
		g.Rows = slices.Clone(g.Rows)
		for j, r := range g.Rows {
			if t, err := time.Parse(time.RFC3339, r.LastActivity); err == nil {
				g.Rows[j].LastActivity = strconv.FormatInt(t.Unix()/30, 10)
			}
		}
		st.Groups[i] = g
	}
	return st
}

// steady is the tasks without the running agents' last move, which the page shows of none.
func (t webTasks) steady() webTasks {
	t.Agents = slices.Clone(t.Agents)
	for i, a := range t.Agents {
		if a.Running {
			t.Agents[i].LastActivity = ""
		}
	}
	return t
}

// webView is one session, or the list, that a device has on screen.
type webView struct {
	held int       // the requests under way that say so
	last time.Time // when the last one ended
}

func (v *webView) onScreen() bool {
	return v != nil && (v.held > 0 || time.Since(v.last) < webVisibleFor)
}

// watching notes that device has a page on screen with pane open, for as long as its request lasts.
func (s *webServer) watching(device, pane string) (done func()) {
	s.viewMu.Lock()
	defer s.viewMu.Unlock()
	if s.views == nil {
		s.views = map[string]map[string]*webView{}
	}
	views := s.views[device]
	if views == nil {
		views = map[string]*webView{}
		s.views[device] = views
	}
	maps.DeleteFunc(views, func(_ string, v *webView) bool { return !v.onScreen() })
	v := views[pane]
	if v == nil {
		v = &webView{}
		views[pane] = v
	}
	v.held++
	return func() {
		s.viewMu.Lock()
		defer s.viewMu.Unlock()
		v.held--
		v.last = time.Now()
	}
}

// looksAt reports whether device has pane's session, or the list of them all, on screen: a
// notification would only repeat what it shows.
func (s *webServer) looksAt(device, pane string) bool {
	s.viewMu.Lock()
	defer s.viewMu.Unlock()
	return s.views[device][pane].onScreen() || s.views[device][""].onScreen()
}

func (s *webServer) readState(w http.ResponseWriter, r *http.Request) {
	if r.FormValue("visible") != "" {
		device, _ := r.Context().Value(signedInAs{}).(string)
		defer s.watching(device, r.FormValue("open"))()
	}
	var (
		body []byte
		rev  string
		err  error
	)
	read := func() bool {
		var st webState
		if st, err = s.state(); err == nil {
			body, rev, err = withRev(st, st.steady())
		}
		return err != nil || rev != r.FormValue("rev")
	}
	if !read() {
		if yes, held := s.hold(r, webStateTick, read); held && !yes {
			w.WriteHeader(http.StatusNoContent)
			return
		}
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeBody(w, body)
}

func (s *webServer) readTasks(w http.ResponseWriter, r *http.Request) {
	pane, id := r.FormValue("pane"), r.FormValue("session")
	ws, ok := s.session(w, pane, id, false)
	if !ok {
		return
	}
	var (
		body []byte
		rev  string
		err  error
	)
	read := func() bool {
		t := s.tasks(ws)
		body, rev, err = withRev(t, t.steady())
		return err != nil || rev != r.FormValue("rev")
	}
	if !read() {
		gone := false
		yes, held := s.hold(r, webTasksTick, func() bool {
			now, found, _ := s.find(pane, false)
			if gone = !found || now.s.ID != id; gone {
				return true
			}
			ws = now
			return read()
		})
		if gone {
			if _, ok := s.session(w, pane, id, false); !ok {
				return // which said that the session is gone or replaced
			}
		} else if held && !yes {
			w.WriteHeader(http.StatusNoContent)
			return
		}
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeBody(w, body)
}

// awaitChat holds a chat request that found nothing new until the transcript grows: a stat a
// tick, and a look at whether the pane still runs the session every tenth. ok is false once
// the answer, that the session is gone or replaced, has been written.
func (s *webServer) awaitChat(w http.ResponseWriter, r *http.Request, ws webSession, chat claude.Chat) (claude.Chat, bool, error) {
	pane, id, agent := ws.s.TmuxPaneID, ws.s.ID, r.FormValue("agent")
	var err error
	file, size, ticks, gone := s.file(&ws.s, agent), int64(-1), 0, false
	s.hold(r, webChatTick, func() bool {
		if ticks++; ticks%10 == 0 {
			now, found, _ := s.find(pane, false)
			if gone = !found || now.s.ID != id; gone {
				return true
			}
			ws, file = now, s.file(&now.s, agent)
		}
		var at int64
		if fi, err := os.Stat(file); err == nil {
			at = fi.Size()
		}
		if at == size {
			return false
		}
		size = at
		from := chat.End
		if chat, err = s.chat(&ws.s, agent, from); err != nil {
			return true
		}
		// With nothing to show it is still read up to a later point. A session's first read,
		// before it has a transcript, is a fresh one every time and no news.
		return len(chat.Items) > 0 || (chat.Reset && from > 0)
	})
	if gone {
		if _, ok := s.session(w, pane, id, false); !ok {
			return chat, false, nil
		}
	}
	return chat, true, err
}

var gzipWriters = sync.Pool{New: func() any { return gzip.NewWriter(io.Discard) }}

// gzipped compresses the text answers of next that are over a kilobyte, for a client that takes gzip.
func gzipped(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodHead || r.Header.Get("Range") != "" || !strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
			next.ServeHTTP(w, r)
			return
		}
		gw := &gzipWriter{ResponseWriter: w}
		defer gw.end()
		next.ServeHTTP(gw, r)
	})
}

// gzipWriter keeps an answer's first kilobyte back until it is known whether more follows.
type gzipWriter struct {
	http.ResponseWriter
	code    int
	buf     []byte
	gz      *gzip.Writer
	decided bool
}

// Unwrap lets a handler reach the connection's own controls, such as its read deadline.
func (g *gzipWriter) Unwrap() http.ResponseWriter { return g.ResponseWriter }

func (g *gzipWriter) WriteHeader(code int) {
	if g.code == 0 {
		g.code = code
	}
}

func (g *gzipWriter) Write(p []byte) (int, error) {
	if !g.decided {
		if g.buf = append(g.buf, p...); len(g.buf) <= webGzipMin {
			return len(p), nil
		}
		if err := g.decide(true); err != nil {
			return 0, err
		}
		return len(p), nil
	}
	if g.gz != nil {
		return g.gz.Write(p)
	}
	return g.ResponseWriter.Write(p)
}

// decide sends the header and what was kept back, compressed when the answer is long text.
func (g *gzipWriter) decide(long bool) error {
	g.decided = true
	h := g.Header()
	if g.code == 0 {
		g.code = http.StatusOK
	}
	if h.Get("Content-Type") == "" && len(g.buf) > 0 {
		h.Set("Content-Type", http.DetectContentType(g.buf))
	}
	kind, _, _ := mime.ParseMediaType(h.Get("Content-Type"))
	text := strings.HasPrefix(kind, "text/") || strings.HasSuffix(kind, "json") || strings.HasSuffix(kind, "javascript") || strings.HasSuffix(kind, "xml")
	if long && text && g.code == http.StatusOK && h.Get("Content-Encoding") == "" {
		h.Set("Content-Encoding", "gzip")
		h.Add("Vary", "Accept-Encoding")
		h.Del("Content-Length")
		h.Del("Accept-Ranges")
		g.gz = gzipWriters.Get().(*gzip.Writer)
		g.gz.Reset(g.ResponseWriter)
	}
	g.ResponseWriter.WriteHeader(g.code)
	var err error
	if g.gz != nil {
		_, err = g.gz.Write(g.buf)
	} else if len(g.buf) > 0 {
		_, err = g.ResponseWriter.Write(g.buf)
	}
	g.buf = nil
	return err
}

func (g *gzipWriter) end() {
	if !g.decided {
		if g.code == 0 && len(g.buf) == 0 {
			return // the handler wrote nothing; the server answers for it
		}
		_ = g.decide(false)
	}
	if g.gz != nil {
		_ = g.gz.Close()
		g.gz.Reset(io.Discard)
		gzipWriters.Put(g.gz)
	}
}
