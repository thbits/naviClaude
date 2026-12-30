package claude

import (
	"bytes"
	"encoding/json"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/thbits/naviClaude/internal/harness"
	"github.com/thbits/naviClaude/internal/hookfile"
	"github.com/thbits/naviClaude/internal/session"
)

// Payload is the subset of the Claude Code hook input naviClaude reads.
type Payload struct {
	HookEventName    string            `json:"hook_event_name"`
	SessionID        string            `json:"session_id"`
	NotificationType string            `json:"notification_type"`
	ToolName         string            `json:"tool_name"`
	Message          string            `json:"message"`
	Cwd              string            `json:"cwd"`
	TranscriptPath   string            `json:"transcript_path"`
	ToolInput        json.RawMessage   `json:"tool_input"`
	LastMessage      string            `json:"last_assistant_message"` // Stop / StopFailure
	Error            string            `json:"error"`                  // StopFailure
	ErrorDetails     string            `json:"error_details"`          // StopFailure
	BackgroundTasks  []json.RawMessage `json:"background_tasks"`
}

// Classify maps a Claude hook event to what the engine should do with it.
func Classify(p Payload) harness.EventKind {
	switch p.HookEventName {
	case "PermissionRequest":
		return harness.EventAttention
	case "Notification":
		switch p.NotificationType {
		case "permission_prompt", "elicitation_dialog", "elicitation_url_dialog", "agent_needs_input":
			return harness.EventAttention
		}
	case "PreToolUse":
		// Under bypass/auto modes these dialogs fire no PermissionRequest.
		if p.ToolName == "AskUserQuestion" || p.ToolName == "ExitPlanMode" {
			return harness.EventAttention
		}
	case "Stop":
		// Background work will wake the session again; it is not done yet.
		if len(p.BackgroundTasks) == 0 {
			return harness.EventDone
		}
	case "StopFailure":
		return harness.EventDone
	case "UserPromptSubmit":
		return harness.EventBusy
	case "SessionEnd":
		return harness.EventClear
	}
	return harness.EventIgnore
}

// ParseHook implements harness.HookParser for a Claude Code hook payload.
func (h *Harness) ParseHook(payload []byte, getenv func(string) string) (harness.HookEvent, error) {
	var p Payload
	if err := json.NewDecoder(bytes.NewReader(payload)).Decode(&p); err != nil {
		return harness.HookEvent{}, fmt.Errorf("decode payload: %w", err)
	}
	ev := harness.HookEvent{Kind: Classify(p), SessionID: p.SessionID}
	// An interactive claude can inherit the sdk-* entrypoint, so its session must confirm.
	ev.Headless = strings.HasPrefix(getenv("CLAUDE_CODE_ENTRYPOINT"), "sdk-") && HeadlessSession(p.SessionID)
	switch ev.Kind {
	case harness.EventBusy:
		if m, ok := readSessionMetadataByID(p.SessionID); ok {
			ev.PID = m.PID
		}
	case harness.EventAttention, harness.EventDone:
		ev.Title = bannerTitle(p)
		if ev.Title == "" {
			ev.Title = "Claude Code"
		}
		ev.Subtitle = bannerSubtitle(p)
		ev.Detail = bannerDetail(p)
	}
	return ev, nil
}

// LiveState implements harness.StateProvider from Claude's own status files.
func (h *Harness) LiveState(q harness.LiveQuery) (harness.LiveState, bool) {
	pid := q.PID
	if !processAlive(pid) {
		pid = 0 // a killed claude leaves its file behind; the session may run elsewhere by now
	}
	st, ok := ReadNativeState(pid, q.SessionID)
	if !ok {
		return harness.LiveState{}, false
	}
	return harness.LiveState{Status: st.Status, WaitingFor: st.WaitingFor, UpdatedAt: st.UpdatedAt}, true
}

// Install registers naviClaude's hooks in Claude's settings file; exe is the binary they call.
func (h *Harness) Install(exe string) ([]string, error) {
	spec := hookfile.Claude(hookfile.ClaudeSettingsPath())
	if err := spec.Install(exe); err != nil {
		return nil, err
	}
	return []string{
		fmt.Sprintf("Installed naviClaude hooks (v%d) in %s", spec.Version, spec.Path),
		"  command: " + spec.Command(exe),
		"Restart running Claude sessions to pick them up.",
	}, nil
}

// Uninstall removes naviClaude's hooks from Claude's settings file.
func (h *Harness) Uninstall() ([]string, error) {
	spec := hookfile.Claude(hookfile.ClaudeSettingsPath())
	if err := spec.Uninstall(); err != nil {
		return nil, err
	}
	return []string{"Removed naviClaude hooks from " + spec.Path}, nil
}

// Check reports the state of naviClaude's hooks in Claude's settings file.
func (h *Harness) Check() (hookfile.Report, error) {
	return hookfile.Claude(hookfile.ClaudeSettingsPath()).Check()
}

// bannerMessageMax keeps a banner's body to the two lines Notification Center shows.
const bannerMessageMax = 160

// bannerTitle names the session as the sidebar does: your rename, Claude's
// title, then the project directory.
func bannerTitle(p Payload) string {
	if p.SessionID != "" {
		if alias := session.NewAliasStore(session.DefaultAliasPath()).All()[p.SessionID]; alias != "" {
			return alias
		}
		if t := SessionTitle(p.SessionID, p.TranscriptPath); t != "" {
			return t
		}
	}
	return projectName(p.Cwd)
}

// bannerSubtitle says where the session runs, e.g. "naviClaude ⎇ main".
func bannerSubtitle(p Payload) string {
	sub := projectName(p.Cwd)
	if ref, ok := session.CurrentBranch(p.Cwd); ok && ref.Branch != "" {
		sub = strings.TrimSpace(sub + " ⎇ " + ref.Branch)
	}
	return sub
}

func projectName(cwd string) string {
	if cwd == "" || cwd == "/" {
		return ""
	}
	return filepath.Base(cwd)
}

// bannerDetail says what happened or what the event wants from the user; ""
// lets the banner fall back to Claude's own waitingFor.
func bannerDetail(p Payload) string {
	switch p.HookEventName {
	case "PermissionRequest":
		return approvalDetail(p)
	case "Notification":
		if p.Message != "" {
			return condense(p.Message)
		}
		switch p.NotificationType {
		case "permission_prompt":
			return "Needs approval"
		case "elicitation_dialog", "elicitation_url_dialog":
			return "Input requested"
		}
	case "PreToolUse":
		switch p.ToolName {
		case "AskUserQuestion":
			if q := firstQuestion(p.ToolInput); q != "" {
				return condense("Question: " + q)
			}
			return "Has a question for you"
		case "ExitPlanMode":
			var in struct {
				Plan string `json:"plan"`
			}
			_ = json.Unmarshal(p.ToolInput, &in)
			if head := condense(in.Plan); head != "" {
				return condense("Plan ready: " + head)
			}
			return "Plan ready for review"
		}
	case "Stop":
		if msg := condense(p.LastMessage); msg != "" {
			return msg
		}
		return "Finished"
	case "StopFailure":
		why := p.ErrorDetails
		if why == "" {
			why = p.Error
		}
		if why = condense(why); why != "" {
			return condense("Failed: " + why)
		}
		return "Turn failed"
	}
	return ""
}

func approvalDetail(p Payload) string {
	if p.ToolName == "" {
		return "Needs approval"
	}
	name, target := ToolSummary(p.ToolName, p.ToolInput)
	if target == "" {
		return "Approve " + name
	}
	return condense("Approve " + name + ": " + target)
}

func firstQuestion(input json.RawMessage) string {
	var in struct {
		Questions []struct {
			Question string `json:"question"`
		} `json:"questions"`
	}
	_ = json.Unmarshal(input, &in)
	if len(in.Questions) == 0 {
		return ""
	}
	return in.Questions[0].Question
}

func condense(s string) string { return Condense(s, bannerMessageMax) }

// Condense flattens markdown to one line of plain text, cut at n runes.
func Condense(s string, n int) string {
	return cutText(strings.Join(strings.Fields(strings.ReplaceAll("\n"+strings.Join(plainLines(s), "\n"), "\n• ", "\n")), " "), n)
}

// Excerpt is Condense with the text's lines kept, for where there is room to read them.
func Excerpt(s string, n int) string { return cutText(strings.Join(plainLines(s), "\n"), n) }

func cutText(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return strings.TrimSpace(string(r[:n-1])) + "…"
	}
	return s
}

var markdownMarks = strings.NewReplacer("**", "", "__", "", "`", "")

var bulletRe = regexp.MustCompile(`^[-*+] `)

// plainLines are the lines of markdown s without its marks, code blocks and empty lines.
func plainLines(s string) []string {
	var parts []string
	inFence := false
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "```") {
			inFence = !inFence
			continue
		}
		if inFence || line == "" || strings.Trim(line, "-*_|: ") == "" {
			continue
		}
		bullet := ""
		if bulletRe.MatchString(line) {
			bullet = "• "
		}
		line = markdownMarks.Replace(strings.TrimLeft(line, "#>*-+ "))
		parts = append(parts, bullet+strings.Join(strings.Fields(line), " "))
	}
	return parts
}
