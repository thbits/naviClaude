package codex

import (
	"errors"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/pelletier/go-toml/v2"
)

// errUnsafeTOML means config.toml is written in a way the line editor will not touch.
var errUnsafeTOML = errors.New("config.toml layout not supported")

var (
	tableRe     = regexp.MustCompile(`^\s*\[\s*([^\[\]]+?)\s*\]\s*(#.*)?$`)
	titleKeyRe  = regexp.MustCompile(`^\s*terminal_title\s*=\s*(.*)$`)
	dottedTuiRe = regexp.MustCompile(`^\s*"?tui"?\s*(\.|=)`)
)

// titleSetting is where [tui] terminal_title sits in a config.toml.
type titleSetting struct {
	lines    []string
	table    int      // line of the [tui] header, -1 when absent
	from, to int      // lines [from, to) holding the key; from is -1 when absent
	items    []string // its current value
}

// findTitle locates [tui] terminal_title. It refuses what it cannot edit line by line:
// dotted or inline tui keys, a repeated table, a value that is not a plain string array.
func findTitle(src string) (titleSetting, error) {
	t := titleSetting{lines: strings.Split(src, "\n"), table: -1, from: -1}
	current, multiline := "", ""
	for i := 0; i < len(t.lines); i++ {
		line := t.lines[i]
		if multiline != "" {
			multiline = openString(line, multiline)
			continue
		}
		if m := tableRe.FindStringSubmatch(line); m != nil {
			current = strings.ReplaceAll(m[1], " ", "")
			if current == "tui" {
				if t.table >= 0 {
					return t, errUnsafeTOML
				}
				t.table = i
			}
			continue
		}
		if strings.HasPrefix(strings.TrimSpace(line), "[[") {
			current = "[[]]"
			continue
		}
		if current == "" && dottedTuiRe.MatchString(line) {
			return t, errUnsafeTOML
		}
		if m := titleKeyRe.FindStringSubmatch(line); m != nil && current == "tui" {
			if t.from >= 0 {
				return t, errUnsafeTOML
			}
			value := m[1]
			end := i
			for !arrayClosed(value) {
				end++
				if end >= len(t.lines) {
					return t, errUnsafeTOML
				}
				value += "\n" + t.lines[end]
			}
			items, ok := parseStringArray(value)
			if !ok {
				return t, errUnsafeTOML
			}
			t.from, t.to, t.items = i, end+1, items
			i = end
			continue
		}
		multiline = openString(line, "")
	}
	return t, nil
}

// openString returns the delimiter of the multi-line string that is open at the end of line,
// "" for none; open is the one it starts in. Quotes in comments and other strings do not count.
func openString(line, open string) string {
	for i := 0; i < len(line); {
		rest := line[i:]
		switch {
		case open != "" && strings.HasPrefix(rest, open):
			i += len(open)
			for i < len(line) && line[i] == open[0] { // quotes that end the text itself
				i++
			}
			open = ""
		case open == `"""` && rest[0] == '\\':
			i += 2
		case open != "":
			i++
		case rest[0] == '#':
			return ""
		case strings.HasPrefix(rest, `"""`), strings.HasPrefix(rest, "'''"):
			open = rest[:3]
			i += 3
		case rest[0] == '"', rest[0] == '\'':
			for i++; i < len(line) && line[i] != rest[0]; i++ {
				if line[i] == '\\' && rest[0] == '"' {
					i++
				}
			}
			i++
		default:
			i++
		}
	}
	return open
}

// arrayClosed reports whether a TOML array value has its closing bracket.
func arrayClosed(v string) bool {
	depth, quote := 0, byte(0)
	for i := 0; i < len(v); i++ {
		c := v[i]
		switch {
		case quote != 0:
			if c == '\\' && quote == '"' {
				i++
			} else if c == quote {
				quote = 0
			}
		case c == '"' || c == '\'':
			quote = c
		case c == '#':
			for i < len(v) && v[i] != '\n' {
				i++
			}
		case c == '[':
			depth++
		case c == ']':
			depth--
			if depth == 0 {
				return true
			}
		}
	}
	return false
}

// parseStringArray reads a TOML array of plain strings; anything else, comments
// included, is not ok so a rewrite never drops what it did not understand.
func parseStringArray(v string) ([]string, bool) {
	v = strings.TrimSpace(v)
	if !strings.HasPrefix(v, "[") {
		return nil, false
	}
	end := strings.LastIndex(v, "]")
	if end < 0 || strings.TrimSpace(v[end+1:]) != "" {
		return nil, false
	}
	items := []string{}
	rest := strings.TrimSpace(v[1:end])
	for rest != "" {
		quote := rest[0]
		if quote != '"' && quote != '\'' {
			return nil, false
		}
		close := strings.IndexByte(rest[1:], quote)
		if close < 0 || strings.ContainsAny(rest[1:close+1], "\\\n") {
			return nil, false
		}
		items = append(items, rest[1:close+1])
		rest = strings.TrimSpace(rest[close+2:])
		if rest == "" {
			break
		}
		if rest[0] != ',' {
			return nil, false
		}
		rest = strings.TrimSpace(rest[1:])
	}
	return items, true
}

func formatTitle(items []string) string {
	quoted := make([]string, len(items))
	for i, it := range items {
		quoted[i] = strconv.Quote(it)
	}
	return "terminal_title = [" + strings.Join(quoted, ", ") + "]"
}

// set writes items as the terminal_title value, adding the key or the table when missing.
func (t titleSetting) set(items []string) string {
	line := formatTitle(items)
	lines := append([]string(nil), t.lines...)
	switch {
	case t.from >= 0:
		lines = append(lines[:t.from], append([]string{line}, t.lines[t.to:]...)...)
	case t.table >= 0:
		lines = append(lines[:t.table+1], append([]string{line}, t.lines[t.table+1:]...)...)
	default:
		for len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "" {
			lines = lines[:len(lines)-1]
		}
		if len(lines) > 0 {
			lines = append(lines, "")
		}
		lines = append(lines, "[tui]", line, "")
	}
	return strings.Join(lines, "\n")
}

// unset removes the terminal_title key, and the [tui] table too when dropTable is set
// and nothing else is left in it.
func (t titleSetting) unset(dropTable bool) string {
	if t.from < 0 {
		return strings.Join(t.lines, "\n")
	}
	lines := append(append([]string(nil), t.lines[:t.from]...), t.lines[t.to:]...)
	if dropTable && t.table >= 0 {
		empty := true
		end := t.table + 1
		for ; end < len(lines); end++ {
			s := strings.TrimSpace(lines[end])
			if strings.HasPrefix(s, "[") {
				break
			}
			if s != "" {
				empty = false
				break
			}
		}
		if empty {
			start := t.table
			if end == len(lines) {
				// The table was appended last: take the blank line before it as well.
				for start > 0 && strings.TrimSpace(lines[start-1]) == "" {
					start--
				}
				lines = append(lines[:start], "")
			} else {
				lines = append(lines[:start], lines[end:]...)
			}
		}
	}
	return strings.Join(lines, "\n")
}

// parseConfig reads config.toml with a real TOML parser; the line scanner above only finds
// where to edit.
func parseConfig(src string) (map[string]any, error) {
	doc := map[string]any{}
	// Codex accepts a byte order mark, this parser does not.
	err := toml.Unmarshal([]byte(strings.TrimPrefix(src, "\xef\xbb\xbf")), &doc)
	return doc, err
}

// titleItems returns the value of [tui] terminal_title however it is written; set is false when absent.
func titleItems(doc map[string]any) (items []string, set bool, err error) {
	tui, _ := doc["tui"].(map[string]any)
	value, set := tui["terminal_title"]
	if !set {
		return nil, false, nil
	}
	list, ok := value.([]any)
	if !ok {
		return nil, true, errUnsafeTOML
	}
	items = make([]string, len(list))
	for i, v := range list {
		if items[i], ok = v.(string); !ok {
			return nil, true, errUnsafeTOML
		}
	}
	return items, true, nil
}

// checkEdit makes sure an edited config still parses and differs from the original in
// nothing but terminal_title, now items (nil = absent): Codex does not start on a broken file.
func checkEdit(before, after string, items []string) error {
	old, err := parseConfig(before)
	if err != nil {
		return errUnsafeTOML
	}
	edited, err := parseConfig(after)
	if err != nil {
		return errUnsafeTOML
	}
	got, set, err := titleItems(edited)
	if err != nil || set != (items != nil) || !slices.Equal(got, items) {
		return errUnsafeTOML
	}
	for _, doc := range []map[string]any{old, edited} {
		if tui, ok := doc["tui"].(map[string]any); ok {
			delete(tui, "terminal_title")
			if len(tui) == 0 {
				delete(doc, "tui")
			}
		}
	}
	if !reflect.DeepEqual(old, edited) {
		return errUnsafeTOML
	}
	return nil
}

// title item names; Codex accepts the older aliases on the right.
var titleAliases = map[string]string{"spinner": "activity", "status": "run-state", "thread-id": "session-id"}

func canonicalItem(item string) string {
	if c, ok := titleAliases[item]; ok {
		return c
	}
	return item
}

func hasItem(items []string, want string) bool {
	for _, it := range items {
		if canonicalItem(it) == want {
			return true
		}
	}
	return false
}

// defaultTitle is what Codex shows when terminal_title is not set.
var defaultTitle = []string{"activity", "thread-name", "project-name"}

// withSessionID returns items with the thread id added, behind the activity and
// run-state items naviClaude reads the status from; the user's other items keep their order.
func withSessionID(items []string) []string {
	var missing []string
	for _, want := range []string{"run-state", "session-id"} {
		if !hasItem(items, want) {
			missing = append(missing, want)
		}
	}
	if len(missing) == 0 && hasItem(items, "activity") {
		return items
	}
	out := make([]string, 0, len(items)+3)
	// The activity item is joined by a space, so it has to lead for the rest to parse.
	if !hasItem(items, "activity") {
		out = append(out, "activity")
	}
	i := 0
	for i < len(items) && (canonicalItem(items[i]) == "activity" || canonicalItem(items[i]) == "run-state") {
		out = append(out, items[i])
		i++
	}
	out = append(out, missing...)
	return append(out, items[i:]...)
}

func sameItems(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if canonicalItem(a[i]) != canonicalItem(b[i]) {
			return false
		}
	}
	return true
}
