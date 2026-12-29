package codex

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/thbits/naviClaude/internal/harness"
	"github.com/thbits/naviClaude/internal/usage"
)

var _ harness.UsageProvider = (*Harness)(nil)

const (
	limitFiles = 4         // newest rollouts searched for rate limits
	limitTail  = 512 << 10 // bytes read from the end of each
)

// limitsEntry is what the end of one rollout said about rate limits.
type limitsEntry struct {
	size   int64
	report usage.Report
}

// rawLimits is a rate limit snapshot. Rollouts spell its keys in snake case, the app server
// in camel case.
type rawLimits struct {
	ID         string    `json:"limit_id"`
	Primary    *rawLimit `json:"primary"`
	Secondary  *rawLimit `json:"secondary"`
	Plan       string    `json:"plan_type"`
	Individual *rawSpend `json:"individual_limit"`

	CamelID         string    `json:"limitId"`
	CamelPlan       string    `json:"planType"`
	CamelIndividual *rawSpend `json:"individualLimit"`
}

type rawLimit struct {
	Used    float64 `json:"used_percent"`
	Minutes int64   `json:"window_minutes"`
	Resets  int64   `json:"resets_at"`

	CamelUsed    float64 `json:"usedPercent"`
	CamelMinutes int64   `json:"windowDurationMins"`
	CamelResets  int64   `json:"resetsAt"`
}

// rawSpend is a spend limit; its amounts are decimal strings, and the limit may be "unlimited".
type rawSpend struct {
	Unit  string `json:"unit"`
	Used  string `json:"used"`
	Limit string `json:"limit"`
}

func (l rawLimits) report(at time.Time) usage.Report {
	r := usage.Report{ReadAt: at}
	if id := l.ID + l.CamelID; id != "" && id != Name {
		return r // a separate allowance, such as one model's
	}
	for _, w := range []*rawLimit{l.Primary, l.Secondary} {
		if w == nil {
			continue
		}
		minutes := w.Minutes + w.CamelMinutes
		win := usage.Window{Label: windowLabel(minutes), Percent: w.Used + w.CamelUsed, Length: time.Duration(minutes) * time.Minute}
		if at := w.Resets + w.CamelResets; at > 0 {
			win.ResetsAt = time.Unix(at, 0)
		}
		r.Windows = append(r.Windows, win)
	}
	if plan := l.Plan + l.CamelPlan; plan != "" && plan != "unknown" {
		r.Plan = "ChatGPT " + strings.ToUpper(plan[:1]) + plan[1:]
	}
	spend := l.Individual
	if spend == nil {
		spend = l.CamelIndividual
	}
	if spend != nil {
		if used, err := strconv.ParseFloat(spend.Used, 64); err == nil && used > 0 {
			r.Extra = &usage.Extra{Used: used, Unit: "credits"}
			if strings.EqualFold(spend.Unit, "usd") {
				r.Extra.Unit = "USD"
			}
			r.Extra.Limit, _ = strconv.ParseFloat(spend.Limit, 64)
		}
	}
	return r
}

// windowLabel names a window by its length, which Codex may report a minute short.
func windowLabel(minutes int64) string {
	hours := (minutes + 30) / 60
	switch {
	case hours <= 0:
		return "limit"
	case hours == 7*24:
		return "week"
	case hours >= 28*24 && hours <= 31*24:
		return "month"
	case hours%24 == 0:
		return fmt.Sprintf("%dd", hours/24)
	}
	return fmt.Sprintf("%dh", hours)
}

// ReadUsage returns the newest limits found in the rollouts or in the last app server answer.
func (h *Harness) ReadUsage() usage.Report {
	var best usage.Report
	if h.usagePath != "" {
		best = usage.Load(h.usagePath)
	}
	type file struct {
		path string
		fi   os.FileInfo
	}
	var files []file
	for _, f := range h.catalog() {
		if fi, err := os.Stat(f.path); err == nil {
			files = append(files, file{f.path, fi})
		}
	}
	sort.Slice(files, func(i, j int) bool { return files[i].fi.ModTime().After(files[j].fi.ModTime()) })
	files = files[:min(len(files), limitFiles)]

	seen := make(map[string]limitsEntry, len(files))
	for _, f := range files {
		h.mu.Lock()
		e, ok := h.limits[f.path]
		h.mu.Unlock()
		if !ok || e.size != f.fi.Size() {
			e = limitsEntry{size: f.fi.Size(), report: lastLimits(f.path)}
		}
		seen[f.path] = e
		if e.report.HasNumbers() && e.report.ReadAt.After(best.ReadAt) {
			best = e.report
		}
	}
	h.mu.Lock()
	h.limits = seen
	h.mu.Unlock()
	return best
}

// lastLimits returns the last rate limits recorded near the end of a rollout.
func lastLimits(path string) usage.Report {
	f, err := os.Open(path)
	if err != nil {
		return usage.Report{}
	}
	defer f.Close()
	if fi, err := f.Stat(); err == nil && fi.Size() > limitTail {
		_, _ = f.Seek(-limitTail, io.SeekEnd)
	}
	data, err := io.ReadAll(f)
	if err != nil {
		return usage.Report{}
	}
	lines := bytes.Split(data, []byte("\n"))
	for i := len(lines) - 1; i >= 0; i-- {
		if !bytes.Contains(lines[i], []byte(`"rate_limits"`)) {
			continue
		}
		var rec struct {
			Timestamp string `json:"timestamp"`
			Payload   struct {
				Type   string     `json:"type"`
				Limits *rawLimits `json:"rate_limits"`
			} `json:"payload"`
		}
		if json.Unmarshal(lines[i], &rec) != nil || rec.Payload.Type != "token_count" || rec.Payload.Limits == nil {
			continue
		}
		if r := rec.Payload.Limits.report(parseTime(rec.Timestamp)); r.HasNumbers() {
			return r
		}
	}
	return usage.Report{}
}

// RefreshUsage asks a short-lived Codex app server, which uses Codex's own login.
func (h *Harness) RefreshUsage(ctx context.Context) (usage.Report, error) {
	if _, err := exec.LookPath(Name); err != nil && h.scriptCommand() == Name {
		return usage.Report{}, errors.New("codex is not installed")
	}
	r, err := h.askAppServer(ctx)
	if err != nil {
		return usage.Report{Login: r.Login}, fmt.Errorf("codex app-server: %w", err)
	}
	if h.usagePath != "" {
		if r.HasNumbers() {
			_ = usage.Save(h.usagePath, r)
		} else {
			_ = os.Remove(h.usagePath) // the account it described is gone
		}
	}
	return r, nil
}

type rpcReply struct {
	ID     *int            `json:"id"`
	Result json.RawMessage `json:"result"`
	Error  *struct {
		Message string `json:"message"`
	} `json:"error"`
}

func (h *Harness) askAppServer(ctx context.Context) (usage.Report, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := usage.Command(ctx, "sh", "-c", h.scriptCommand()+" app-server")
	in, err := cmd.StdinPipe()
	if err != nil {
		return usage.Report{}, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return usage.Report{}, err
	}
	if err := cmd.Start(); err != nil {
		return usage.Report{}, err
	}
	defer func() {
		in.Close()
		cancel() // it has nothing left to do, so there is no need to wait for a clean exit
		_ = cmd.Wait()
	}()

	rd := bufio.NewReader(out)
	// ask returns the reply to request id, skipping notifications.
	ask := func(id int, method, params string) (rpcReply, error) {
		if _, err := fmt.Fprintf(in, "{\"id\":%d,\"method\":%q%s}\n", id, method, params); err != nil {
			return rpcReply{}, err
		}
		for {
			line, err := rd.ReadBytes('\n')
			if err != nil {
				return rpcReply{}, errors.New("no answer")
			}
			var rep rpcReply
			if json.Unmarshal(line, &rep) == nil && rep.ID != nil && *rep.ID == id && (rep.Result != nil || rep.Error != nil) {
				return rep, nil
			}
		}
	}

	rep, err := ask(0, "initialize", `,"params":{"clientInfo":{"name":"naviclaude","title":"naviClaude","version":"1"}}`)
	if err != nil {
		return usage.Report{}, err
	}
	if rep.Error != nil {
		return usage.Report{}, errors.New(rep.Error.Message)
	}
	if _, err := io.WriteString(in, "{\"method\":\"initialized\"}\n"); err != nil {
		return usage.Report{}, err
	}
	rep, err = ask(1, "account/read", `,"params":{}`)
	if err != nil {
		return usage.Report{}, err
	}
	if rep.Error != nil {
		return usage.Report{}, errors.New(rep.Error.Message)
	}
	var acct struct {
		Account *struct {
			Type string `json:"type"`
		} `json:"account"`
		NeedsLogin bool `json:"requiresOpenaiAuth"`
	}
	if err := json.Unmarshal(rep.Result, &acct); err != nil {
		return usage.Report{}, err
	}
	if acct.Account == nil && acct.NeedsLogin {
		return usage.Report{Login: usage.LoggedOut}, nil
	}
	chatGPT := acct.Account != nil && acct.Account.Type == "chatgpt"

	rep, err = ask(2, "account/rateLimits/read", "")
	if err != nil {
		return usage.Report{}, err
	}
	var limits struct {
		Limits rawLimits `json:"rateLimits"`
	}
	if rep.Error == nil {
		if err := json.Unmarshal(rep.Result, &limits); err != nil {
			return usage.Report{}, err
		}
		if r := limits.Limits.report(time.Now()); r.HasNumbers() {
			r.Login = usage.LoggedIn
			return r, nil
		}
	}
	switch {
	case !chatGPT:
		return usage.Report{Login: usage.NoPlan}, nil
	case rep.Error != nil:
		return usage.Report{Login: usage.LoggedIn}, errors.New(rep.Error.Message)
	}
	return usage.Report{Login: usage.LoggedIn}, errors.New("it reported no limits")
}

// LoginCommand implements harness.UsageProvider.
func (h *Harness) LoginCommand() *exec.Cmd {
	return exec.Command("sh", "-c", h.scriptCommand()+" login")
}
