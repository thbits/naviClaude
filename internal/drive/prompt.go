package drive

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Option is one choice of a prompt.
type Option struct {
	Key         string `json:"key"`
	Label       string `json:"label"`
	Description string `json:"description"`
	Text        bool   `json:"text"` // takes the user's own words
}

// Prompt is the question on a pane's screen.
type Prompt struct {
	ID      string   `json:"id"`
	Kind    string   `json:"kind"` // permission, question, plan or other
	Title   string   `json:"title"`
	Detail  string   `json:"detail"`
	Options []Option `json:"options"`
	Multi   bool     `json:"multi"`
	Step    string   `json:"step,omitempty"`
	Cut     bool     `json:"-"` // the terminal shows only part of it
}

type choice struct {
	key, label, desc                        string
	cursor, checkbox, checked, text, amends bool
}

// dialog is a prompt as parsed off the screen.
type dialog struct {
	kind, title, question, detail, hint string
	options                             []choice
	tabs                                []string
	active, navLabel                    string
	navCursor                           bool
	truncated, canAmend, review, trust  bool
	fromAgent, queue, planFile          string
}

var (
	optRe      = regexp.MustCompile(`^(\s*)(❯ )?\s*(\d+)\. (\[[ ✔]\] )?(.*)$`)
	navRe      = regexp.MustCompile(`^\s*(❯\s+)?(Next|Submit)\s*$`)
	moreRe     = regexp.MustCompile(`^\s*↑ \d+ more lines?$`)
	dashRe     = regexp.MustCompile(`^\s*╌+$`)
	escHintRe  = regexp.MustCompile(`\besc to (cancel|close)\b`)
	queueRe    = regexp.MustCompile(`\s{2,}(\d+ of \d+)$`)
	reportRe   = regexp.MustCompile(`\s{2,}ctrl\+x r to report.*$`)
	agentRe    = regexp.MustCompile(` · from the (.+) agent$`)
	planFileRe = regexp.MustCompile(`(?:plans/|…)([\w.-]*\.md)\b`)
	tabSplitRe = regexp.MustCompile(`\s{2,}`)
	fileRe     = regexp.MustCompile(`^Do you want to (?:make this edit to|create|overwrite|write to|read) (.+?)\?$`)
	reverseRe  = regexp.MustCompile("\x1b\\[(?:\\d+;)*7(?:;\\d+)*m ?([^\x1b]+?) ?\x1b\\[")
)

// hintBlock returns the screen's last paragraph, which narrow panes wrap, and where it starts.
func (s screen) hintBlock() (string, int) {
	end := len(s.lines)
	for end > 0 && (s.lines[end-1] == "" || isRule(s.lines[end-1])) {
		end--
	}
	start := end
	for start > 0 && end-start < 3 {
		above := s.lines[start-1]
		if above == "" || isRule(above) || moreRe.MatchString(above) || optRe.MatchString(above) || navRe.MatchString(above) {
			break
		}
		start--
	}
	var parts []string
	for _, l := range s.lines[start:end] {
		parts = append(parts, strings.TrimSpace(l))
	}
	return strings.Join(parts, " "), start
}

func indent(l string) int { return len(l) - len(strings.TrimLeft(l, " ")) }

// parseDialog reads the dialog at the bottom of the screen, nil when there is none.
func parseDialog(s screen) *dialog {
	hint, start := s.hintBlock()
	if !escHintRe.MatchString(hint) {
		return nil
	}
	if d := trustDialog(s, hint, start); d != nil {
		return d
	}
	d := &dialog{hint: hint, canAmend: strings.Contains(hint, "tab to amend")}
	var pending []string
	numCol, qIdx := -1, -1
	for i := start - 1; i >= 0; i-- {
		l := s.lines[i]
		if moreRe.MatchString(l) {
			d.truncated = true
			continue
		}
		if l == "" {
			continue
		}
		if isRule(l) {
			break
		}
		if m := navRe.FindStringSubmatch(l); m != nil && len(d.options) == 0 {
			d.navLabel, d.navCursor = m[2], m[1] != ""
			continue
		}
		if m := optRe.FindStringSubmatch(l); m != nil {
			col := len([]rune(l[:strings.Index(l, m[3]+".")]))
			if numCol < 0 || col == numCol {
				numCol = col
				d.options = append([]choice{{
					key: m[3], label: strings.TrimSpace(m[5]), desc: strings.Join(pending, " "),
					cursor: m[2] != "", checkbox: m[4] != "", checked: m[4] == "[✔] ",
				}}, d.options...)
				pending = nil
				continue
			}
		}
		if len(d.options) > 0 && indent(l) < numCol {
			qIdx = i
			break
		}
		pending = append([]string{strings.TrimSpace(l)}, pending...)
	}
	numbered := len(d.options) > 0 && qIdx >= 0
	for i, o := range d.options {
		numbered = numbered && o.key == strconv.Itoa(i+1)
	}
	if !numbered {
		return &dialog{kind: "other", hint: hint}
	}

	// the question may wrap over several lines
	qTop := qIdx
	for qTop > 0 {
		above := s.lines[qTop-1]
		if above == "" || isRule(above) || dashRe.MatchString(above) || strings.HasPrefix(strings.TrimSpace(above), "Ask ") {
			break
		}
		qTop--
	}
	var q []string
	for _, l := range s.lines[qTop : qIdx+1] {
		q = append(q, stripBar(l))
	}
	d.question = strings.Join(q, "\n")

	top := -1
	for k := qTop - 1; k >= 0; k-- {
		// the dialog's own edge starts in column 0; indented rules are its content
		if isRule(s.lines[k]) && !strings.HasPrefix(s.lines[k], " ") {
			top = k
			break
		}
	}
	var header []string
	titleIdx := -1
	if top < 0 {
		d.truncated = true
	} else {
		for k := top + 1; k < qTop; k++ {
			switch l := s.lines[k]; {
			case dashRe.MatchString(l), titleIdx < 0 && l == "":
			case titleIdx < 0:
				titleIdx, d.title = k, strings.TrimSpace(l)
			default:
				header = append(header, l)
			}
		}
	}
	d.title = reportRe.ReplaceAllString(d.title, "")
	if m := queueRe.FindStringSubmatch(d.title); m != nil {
		d.queue, d.title = m[1], strings.TrimSpace(strings.TrimSuffix(d.title, m[0]))
	}
	if m := agentRe.FindStringSubmatch(d.title); m != nil {
		d.fromAgent, d.title = m[1], strings.TrimSuffix(d.title, m[0])
	}
	d.classify(s, header, titleIdx, qTop)
	d.shapeOptions()
	return d
}

func (d *dialog) has(label string) bool {
	for _, o := range d.options {
		if o.label == label {
			return true
		}
	}
	return false
}

func (d *dialog) classify(s screen, header []string, titleIdx, qTop int) {
	isAsk := strings.HasPrefix(d.title, "Ask ·") || strings.HasPrefix(d.title, "Ask  ")
	planMD := planFileRe.FindStringSubmatch(d.hint)
	switch {
	case isAsk || d.has("Type something else"):
		d.kind = "question"
		d.review = len(d.options) == 2 && d.options[0].label == "Submit answers"
		if rest, ok := strings.CutPrefix(d.title, "Ask · "); ok {
			d.tabs, d.active = []string{rest}, rest
		} else if rest, ok := strings.CutPrefix(d.title, "Ask  "); ok {
			for _, t := range tabSplitRe.Split(strings.TrimSpace(rest), -1) {
				d.tabs = append(d.tabs, strings.TrimSuffix(t, " ✔"))
			}
			if m := reverseRe.FindStringSubmatch(s.ansi[titleIdx]); m != nil {
				d.active = strings.TrimSuffix(strings.TrimSpace(m[1]), " ✔")
			}
		}
		if d.review {
			d.active = "Submit"
			header = append(header, strings.Split(d.question, "\n")...)
			d.question = "Review your answers"
		} else if extra := dedent(header); extra != "" {
			d.question, header = extra+"\n"+d.question, nil
		}
		d.title = "Ask"
	case strings.HasPrefix(d.question, "Would you like to proceed?") && (planMD != nil || d.has("Tell Claude what to change")):
		d.kind, d.title = "plan", "Ready to code?"
		header = planBlock(s.lines[:qTop])
		if planMD != nil {
			d.planFile = planMD[1]
		}
	case d.title == "" && !strings.HasPrefix(d.question, "Do you want "):
		d.kind = "other"
	default:
		d.kind = "permission"
	}
	d.detail = dedent(header)
}

func (d *dialog) shapeOptions() {
	for i := range d.options {
		o := &d.options[i]
		last := i == len(d.options)-1
		switch d.kind {
		case "permission":
			if o.desc != "" {
				o.label, o.desc = o.label+" "+o.desc, ""
			}
			o.amends = d.canAmend && o.label == "No"
			o.text = o.amends
		case "plan":
			if last && !strings.HasPrefix(o.label, "Yes") {
				o.text = true
			}
		case "question":
			// Claude Code appends its free-text row last, and typing replaces its label
			o.text = last && !d.review
		}
	}
}

// trustDialog reads the folder trust question, whose choices carry no numbers.
func trustDialog(s screen, hint string, start int) *dialog {
	if !strings.Contains(hint, "enter to confirm") {
		return nil
	}
	top := start - 1
	for top >= 0 && s.lines[top] != " Trust this folder?" {
		top--
	}
	// only the dialog's own heading, right under its column-0 rule
	if top < 1 || !isRule(s.lines[top-1]) || strings.HasPrefix(s.lines[top-1], " ") {
		return nil
	}
	d := &dialog{kind: "permission", trust: true, title: "Trust this folder?", hint: hint}
	var folder, about []string
	for _, l := range s.lines[top+1 : start] {
		t := strings.TrimSpace(l)
		switch {
		case t == "":
		case strings.HasPrefix(t, "│"):
			folder = append(folder, stripBar(t)) // a long path is cut mid-word
		case len(folder)+len(about) == 0 && (strings.HasPrefix(t, "/") || strings.HasPrefix(t, "~")):
			folder = append(folder, t) // one that fits its line has no bar
		case strings.HasPrefix(t, "❯ ") || t == "No, exit" || strings.HasPrefix(t, "Yes, "):
			label, cursor := strings.CutPrefix(t, "❯ ")
			d.options = append(d.options, choice{key: strconv.Itoa(len(d.options) + 1), label: label, cursor: cursor})
		default:
			about = append(about, strings.TrimSpace(strings.TrimSuffix(t, "Learn more")))
		}
	}
	if len(d.options) < 2 || !slices.ContainsFunc(d.options, func(o choice) bool { return strings.HasPrefix(o.label, "Yes, I trust") }) {
		return nil
	}
	d.question = strings.Join(folder, "")
	d.detail = strings.TrimSpace(d.question + "\n" + strings.Join(about, " "))
	return d
}

// planBlock is the plan text between the dialog's dashed rules.
func planBlock(lines []string) []string {
	var dashes []int
	for i := len(lines) - 1; i >= 0 && len(dashes) < 2; i-- {
		if dashRe.MatchString(lines[i]) {
			dashes = append(dashes, i)
		}
	}
	if len(dashes) < 2 {
		return nil
	}
	return lines[dashes[1]+1 : dashes[0]]
}

func stripBar(l string) string {
	t := strings.TrimSpace(l)
	if rest, ok := strings.CutPrefix(t, "│"); ok {
		return strings.TrimPrefix(rest, " ")
	}
	return t
}

// dedent drops box drawing, permission boilerplate and the common indent.
func dedent(lines []string) string {
	var out []string
	common := -1
	for _, l := range lines {
		t := strings.TrimSpace(l)
		if isRule(l) || dashRe.MatchString(l) || t == "/permissions to update rules" {
			continue
		}
		if rest, ok := strings.CutPrefix(t, "│"); ok {
			l = " " + strings.TrimPrefix(rest, " ")
		}
		if t != "" && (common < 0 || indent(l) < common) {
			common = indent(l)
		}
		out = append(out, l)
	}
	for i, l := range out {
		out[i] = l[min(len(l), max(common, 0)):]
	}
	return strings.Trim(strings.Join(out, "\n"), "\n ")
}

// id names a prompt; cursor, ticks and typed text are left out so answering doesn't change it.
func (d *dialog) id(updatedAt int64) string {
	flat := func(s string) string { return strings.Join(strings.Fields(s), "") } // a resize only re-wraps
	b, _ := json.Marshal([]any{updatedAt, d.kind, d.title, flat(d.question), flat(d.detail), d.planFile,
		len(d.options), d.active, d.queue, d.fromAgent})
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:8])
}

// same reports the same prompt mid-answer, when a growing text row may push its top off screen.
func (d *dialog) same(o *dialog) bool {
	if o == nil || d.kind != o.kind || d.question != o.question || len(d.options) != len(o.options) ||
		d.active != o.active || d.queue != o.queue || d.planFile != o.planFile {
		return false
	}
	// a plan scrolls under its own feedback, so only its file names it
	return d.kind == "plan" || strings.HasSuffix(d.detail, o.detail) || strings.HasSuffix(o.detail, d.detail)
}

var verbs = map[string]string{
	"Edit file": "edit", "Create file": "create", "Write file": "write", "Overwrite file": "overwrite", "Read file": "read",
}

// wording turns the dialog's header into a title a phone user understands.
func (d *dialog) wording() (title, detail string) {
	who := "Claude"
	if d.fromAgent != "" {
		who = "The " + d.fromAgent + " subagent"
	}
	detail = d.detail
	first, _, _ := strings.Cut(detail, "\n")
	switch {
	case d.trust:
		return "Do you trust the folder “" + filepath.Base(d.question) + "”?", detail
	case d.title == "Bash command":
		return who + " wants to run a command", detail
	case verbs[d.title] != "":
		// the question names the file in one piece; the path above it may be wrapped
		if m := fileRe.FindStringSubmatch(strings.ReplaceAll(d.question, "\n", " ")); m != nil {
			return who + " wants to " + verbs[d.title] + " " + m[1], detail
		}
		return who + " wants to " + verbs[d.title] + " " + filepath.Base(first), detail
	case d.title == "Tool use":
		if server, tool, ok := strings.Cut(first, " — "); ok {
			tool, _, _ = strings.Cut(tool, "(")
			return who + " wants to use " + strings.TrimSuffix(strings.TrimSpace(tool), ":") + " (" + server + ")", detail
		}
		return who + " wants to use a tool", detail
	case d.title == "Fetch":
		return who + " wants to open a web page", detail
	case d.title == "":
		return who + " is asking: " + d.question, strings.TrimSpace(detail + "\n(The details are cut off in the terminal.)")
	}
	return who + " needs your permission: " + d.title, detail
}

func (d *dialog) prompt(updatedAt int64, plansDir string) *Prompt {
	p := &Prompt{ID: d.id(updatedAt), Kind: d.kind, Options: []Option{}, Step: d.queue, Cut: d.truncated}
	switch d.kind {
	case "other":
		p.Title, p.Detail = "Open the terminal to continue", "This screen can't be answered from here."
		return p
	case "question":
		p.Title = d.question
		if d.review {
			p.Title, p.Detail = "Submit your answers?", d.detail
		}
		for i, t := range d.tabs {
			if t == d.active && len(d.tabs) > 1 {
				p.Step = strconv.Itoa(i+1) + " of " + strconv.Itoa(len(d.tabs))
			}
		}
	case "plan":
		p.Title, p.Detail = "Claude has a plan ready. Go ahead?", d.detail
		if full := readPlan(plansDir, d.planFile); full != "" {
			p.Detail = full
		}
	default:
		p.Title, p.Detail = d.wording()
	}
	for _, o := range d.options {
		label := o.label
		if o.text && d.kind == "plan" {
			o.desc = "" // a keyboard shortcut hint
		}
		if o.amends {
			label = "No, and tell Claude what to do"
		}
		p.Options = append(p.Options, Option{Key: o.key, Label: label, Description: o.desc, Text: o.text})
		p.Multi = p.Multi || o.checkbox
	}
	return p
}

// readPlan returns the plan file whose name ends in suffix (narrow panes cut the path), if only one does.
func readPlan(dir, suffix string) string {
	if suffix == "" || strings.ContainsAny(suffix, `*?[\/`) {
		return ""
	}
	matches, _ := filepath.Glob(filepath.Join(dir, "*"+suffix))
	if exact := filepath.Join(dir, suffix); len(matches) > 1 {
		if _, err := os.Stat(exact); err == nil {
			matches = []string{exact}
		}
	}
	if len(matches) != 1 {
		return ""
	}
	f, err := os.Open(matches[0])
	if err != nil {
		return ""
	}
	defer f.Close()
	b, _ := io.ReadAll(io.LimitReader(f, 64<<10))
	return strings.TrimSpace(string(b))
}

func stamp(st State) int64 {
	if st == nil {
		return 0
	}
	return st()
}

// Read returns the prompt on screen now, nil when there is none.
func (d *Driver) Read(ctx context.Context, pane string, st State) (*Prompt, error) {
	if ctx.Err() != nil {
		return nil, errTimeout
	}
	s, err := d.capture(pane)
	if err != nil {
		return nil, err
	}
	dlg := parseDialog(s)
	if dlg == nil {
		return nil, nil
	}
	return dlg.prompt(stamp(st), d.plansDir), nil
}
