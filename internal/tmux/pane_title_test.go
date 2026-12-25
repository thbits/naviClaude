package tmux

import "testing"

func TestParsePanesReadsTitle(t *testing.T) {
	line := "main:1.0" + FieldSep + "node" + FieldSep + "42" + FieldSep + "%7" + FieldSep + "" + FieldSep + "Fix the parser" + FieldSep + "/Users/me/my proj"
	panes, err := ParsePanes(line + "\n")
	if err != nil || len(panes) != 1 {
		t.Fatalf("ParsePanes = %v, %v", panes, err)
	}
	p := panes[0]
	if p.Title != "Fix the parser" || p.PaneID != "%7" || p.CurrentPath != "/Users/me/my proj" || p.Attention != "" {
		t.Errorf("pane = %+v", p)
	}
}
