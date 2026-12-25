package codex

import (
	"encoding/json"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/thbits/naviClaude/internal/session"
)

func itoa(n int) string { return strconv.Itoa(n) }

// targetMax keeps a tool target to one short line.
const targetMax = 80

// questionTool is the tool name the UI shows as a question to the user, whichever agent asks.
const questionTool = "AskUserQuestion"

var (
	scriptToolRe = regexp.MustCompile(`\btools\.([A-Za-z_][A-Za-z0-9_]*)`)
	patchFileRe  = regexp.MustCompile(`\*\*\* (?:Add|Update|Delete) File: ([^\n\\]+)`)
	stepRe       = regexp.MustCompile(`step\s*:\s*`)
	sessionIDRe  = regexp.MustCompile(`session_id\s*:\s*(\d+)`)
)

// describeScript names the tool a code-mode "exec" call runs and a short target for it.
// The call's input is JavaScript such as text(await tools.exec_command({cmd:"ls"})).
func describeScript(js string) pendingCall {
	tool, target, cmd := scriptCall(js)
	call := pendingCall{tool: tool, target: target, cmd: cmd}
	if tool == "write_stdin" {
		if id := sessionIDRe.FindStringSubmatch(js); id != nil {
			call.terminal, call.poll = id[1], jsField(js, "chars") == ""
		}
	}
	return call
}

func scriptCall(js string) (tool, target, cmd string) {
	m := scriptToolRe.FindStringSubmatchIndex(js)
	if m == nil {
		return "exec", oneLine(js), ""
	}
	name, rest := js[m[2]:m[3]], js[m[3]:]
	if strings.Contains(name, "request_user_input") {
		return questionTool, oneLine(jsField(rest, "question", "title")), ""
	}
	switch name {
	case "exec_command", "shell", "shell_command":
		cmd = jsField(rest, "cmd", "command")
		tool, target = describeCommand(cmd)
		return tool, target, cmd
	case "apply_patch":
		return "apply_patch", patchTarget(rest), ""
	case "write_stdin":
		if id := sessionIDRe.FindStringSubmatch(rest); id != nil {
			return "write_stdin", "terminal " + id[1], ""
		}
	case "update_plan":
		// The step in progress says most; the first step is the fallback.
		if i := strings.Index(rest, `"in_progress"`); i > 0 {
			if locs := stepRe.FindAllStringIndex(rest[:i], -1); locs != nil {
				if s, ok := jsString(rest[locs[len(locs)-1][1]:]); ok {
					return name, oneLine(s), ""
				}
			}
		}
		return name, oneLine(jsField(rest, "step")), ""
	}
	return name, "", ""
}

// describeCommand names a shell command; apply_patch run through the shell is still a patch.
func describeCommand(cmd string) (tool, target string) {
	if strings.HasPrefix(strings.TrimSpace(cmd), "apply_patch") {
		return "apply_patch", patchTarget(cmd)
	}
	return "Bash", oneLine(cmd)
}

// patchTarget lists the files a patch touches: the first by name, the rest as a count.
func patchTarget(patch string) string {
	files := patchFileRe.FindAllStringSubmatch(patch, -1)
	if len(files) == 0 {
		return ""
	}
	target := filepath.Base(strings.TrimSpace(files[0][1]))
	if len(files) > 1 {
		target += " +" + itoa(len(files)-1)
	}
	return target
}

// describeFunction names a plain function call and its target from the JSON arguments.
func describeFunction(name, arguments string) pendingCall {
	tool, target, cmd := functionCall(name, arguments)
	return pendingCall{tool: tool, target: target, cmd: cmd}
}

func functionCall(name, arguments string) (tool, target, cmd string) {
	var args struct {
		Cmd      json.RawMessage `json:"cmd"`
		Command  json.RawMessage `json:"command"`
		Input    string          `json:"input"`
		TaskName string          `json:"task_name"`
		CellID   string          `json:"cell_id"`
	}
	_ = json.Unmarshal([]byte(arguments), &args)
	if strings.Contains(name, "request_user_input") {
		var in struct {
			Questions []struct {
				Question string `json:"question"`
				Title    string `json:"title"`
			} `json:"questions"`
		}
		_ = json.Unmarshal([]byte(arguments), &in)
		if len(in.Questions) > 0 {
			target = oneLine(in.Questions[0].Question + in.Questions[0].Title)
		}
		return questionTool, target, ""
	}
	switch name {
	case "exec_command", "shell", "shell_command", "local_shell":
		cmd = commandText(args.Cmd)
		if cmd == "" {
			cmd = commandText(args.Command)
		}
		tool, target = describeCommand(cmd)
		return tool, target, cmd
	case "apply_patch":
		return name, patchTarget(args.Input + arguments), ""
	case "spawn_agent":
		return name, args.TaskName, ""
	case "wait":
		if args.CellID != "" {
			return name, "cell " + args.CellID, ""
		}
	}
	return name, "", ""
}

// commandText reads a command given as a string or as an argv array.
func commandText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var argv []string
	if json.Unmarshal(raw, &argv) == nil && len(argv) > 0 {
		// ["/bin/zsh","-lc","cmd"] carries the command in its last word.
		if len(argv) >= 3 && strings.HasPrefix(argv[1], "-") {
			return argv[len(argv)-1]
		}
		return strings.Join(argv, " ")
	}
	return ""
}

// jsField returns the string literal assigned to the first of keys in a JS object literal.
func jsField(js string, keys ...string) string {
	for _, key := range keys {
		for from := 0; ; {
			i := strings.Index(js[from:], key)
			if i < 0 {
				break
			}
			i += from
			from = i + len(key)
			if i > 0 && isIdentByte(js[i-1]) {
				continue
			}
			rest := strings.TrimLeft(js[from:], " \t\n\"'")
			if !strings.HasPrefix(rest, ":") {
				continue
			}
			if s, ok := jsString(strings.TrimLeft(rest[1:], " \t\n")); ok {
				return s
			}
		}
	}
	return ""
}

func isIdentByte(b byte) bool {
	return b == '_' || b == '$' || b == '.' || (b >= '0' && b <= '9') || (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

// jsString decodes the JavaScript string literal (", ' or backtick quoted) that js starts with.
func jsString(js string) (string, bool) {
	if js == "" {
		return "", false
	}
	quote := js[0]
	if quote != '"' && quote != '\'' && quote != '`' {
		return "", false
	}
	var b strings.Builder
	for i := 1; i < len(js); i++ {
		c := js[i]
		switch {
		case c == quote:
			return b.String(), true
		case c == '\\' && i+1 < len(js):
			i++
			switch js[i] {
			case 'n':
				b.WriteByte('\n')
			case 'r', 't':
				b.WriteByte(' ')
			default:
				b.WriteByte(js[i])
			}
		default:
			b.WriteByte(c)
		}
	}
	return b.String(), true // cut off mid-literal: keep what there is
}

// oneLine flattens s to a single line of at most targetMax runes.
func oneLine(s string) string { return oneLineN(s, targetMax) }

func oneLineN(s string, n int) string {
	s = session.PlainLine(s)
	if r := []rune(s); len(r) > n {
		s = strings.TrimSpace(string(r[:n-1])) + "…"
	}
	return s
}
