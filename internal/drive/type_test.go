package drive

import "testing"

func TestTypable(t *testing.T) {
	for in, want := range map[string]string{
		"look at @/tmp/a.png": "look at @/tmp/a.png ", // the open file list would take the Enter
		"@/tmp/a.png":         "@/tmp/a.png ",
		"see\n@/tmp/a.png":    "see\n@/tmp/a.png ",
		"@/tmp/a.png look":    "@/tmp/a.png look",
		"mail me@example.com": "mail me@example.com",
		"ends in \\":          "ends in \\ ",
		"!ls":                 " !ls",
	} {
		if got := typable(in); got != want {
			t.Errorf("typable(%q) = %q, want %q", in, got, want)
		}
	}
}
