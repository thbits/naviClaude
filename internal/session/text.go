package session

import (
	"slices"
	"strings"
	"unicode"
)

// zeroWidthJoiner is the one invisible character worth keeping: it builds emoji.
const zeroWidthJoiner = rune(0x200D)

// PlainLine puts s on one line without control and invisible format characters: a
// right-to-left override in a command would make an approval read as another command.
func PlainLine(s string) string {
	return strings.Map(func(r rune) rune {
		if r != zeroWidthJoiner && (unicode.IsControl(r) || unicode.Is(unicode.Cf, r)) {
			return -1
		}
		return r
	}, strings.Join(strings.Fields(s), " "))
}

// Printable is s unless it holds a control character other than a line break or tab,
// which a terminal would obey; then it is PlainLine(s).
func Printable(s string) string {
	for _, r := range s {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return PlainLine(s)
		}
	}
	return s
}

// MakePrintable cleans the fields shown for s: agents take names and prompts from
// transcripts, extensions and models, so an escape sequence can be in any of them.
func (s *Session) MakePrintable() {
	for _, f := range []*string{&s.DisplayName, &s.Summary, &s.Slug, &s.PeerName, &s.ProjectName,
		&s.GitBranch, &s.Model, &s.Version, &s.WaitingFor, &s.SubprocessParent} {
		*f = Printable(*f)
	}
}

// Printable returns a copy of a with every shown text cleaned as MakePrintable does.
func (a *SessionActivity) Printable() *SessionActivity {
	if a == nil {
		return nil
	}
	out := *a
	for _, f := range []*string{&out.Tool, &out.Target, &out.Failure, &out.Model} {
		*f = Printable(*f)
	}
	out.AgentRuns = slices.Clone(a.AgentRuns)
	for i := range out.AgentRuns {
		r := &out.AgentRuns[i]
		r.Name, r.Detail = Printable(r.Name), Printable(r.Detail)
	}
	out.Workflows = slices.Clone(a.Workflows)
	for i := range out.Workflows {
		w := &out.Workflows[i]
		w.Name, w.Phase, w.Agents = Printable(w.Name), Printable(w.Phase), slices.Clone(w.Agents)
		for j := range w.Agents {
			w.Agents[j] = Printable(w.Agents[j])
		}
	}
	return &out
}
