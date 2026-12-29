package claude

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/thbits/naviClaude/internal/harness"
	"github.com/thbits/naviClaude/internal/usage"
)

var _ harness.UsageProvider = (*Harness)(nil)

// rawAccount is the part of .claude.json that holds the account and its usage. Claude Code
// does not document it, so every field may be missing.
type rawAccount struct {
	Account struct {
		UUID    string `json:"accountUuid"`
		OrgType string `json:"organizationType"` // "claude_team"
	} `json:"oauthAccount"`
	Cached struct {
		FetchedAtMs int64  `json:"fetchedAtMs"`
		AccountUUID string `json:"accountUuid"`
		Utilization struct {
			FiveHour *rawWindow `json:"five_hour"`
			SevenDay *rawWindow `json:"seven_day"`
			Limits   []struct {
				Kind     string     `json:"kind"`
				Percent  float64    `json:"percent"`
				ResetsAt *time.Time `json:"resets_at"`
				Scope    *struct {
					Model *struct {
						Name string `json:"display_name"`
					} `json:"model"`
				} `json:"scope"`
			} `json:"limits"`
			Extra *struct {
				Enabled  bool     `json:"is_enabled"`
				Limit    *float64 `json:"monthly_limit"`
				Used     *float64 `json:"used_credits"`
				Currency string   `json:"currency"`
				Decimals *int     `json:"decimal_places"`
			} `json:"extra_usage"`
		} `json:"utilization"`
	} `json:"cachedUsageUtilization"`
}

type rawWindow struct {
	Percent  float64    `json:"utilization"`
	ResetsAt *time.Time `json:"resets_at"`
}

const (
	sessionLength = 5 * time.Hour
	weekLength    = 7 * 24 * time.Hour
)

func (w *rawWindow) window(label string, length time.Duration) usage.Window {
	out := usage.Window{Label: label, Percent: w.Percent, Length: length}
	if w.ResetsAt != nil {
		out.ResetsAt = *w.ResetsAt
	}
	return out
}

// accountPath is Claude Code's global state file.
func accountPath() string {
	if dir := os.Getenv("CLAUDE_CONFIG_DIR"); dir != "" {
		return filepath.Join(dir, ".claude.json")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".claude.json")
}

// ReadUsage returns the account usage Claude Code last saved.
func (h *Harness) ReadUsage() usage.Report {
	data, err := os.ReadFile(accountPath())
	if err != nil {
		return usage.Report{}
	}
	var raw rawAccount
	if json.Unmarshal(data, &raw) != nil {
		return usage.Report{}
	}
	return raw.report()
}

func (raw rawAccount) report() usage.Report {
	r := usage.Report{Plan: planName(raw.Account.OrgType)}
	c := raw.Cached
	// Numbers left by an account the user has since logged out of are not this one's.
	if c.FetchedAtMs == 0 || c.AccountUUID == "" || c.AccountUUID != raw.Account.UUID {
		return r
	}
	r.ReadAt = time.UnixMilli(c.FetchedAtMs)
	if w := c.Utilization.FiveHour; w != nil {
		r.Windows = append(r.Windows, w.window("5h", sessionLength))
	}
	if w := c.Utilization.SevenDay; w != nil {
		r.Windows = append(r.Windows, w.window("week", weekLength))
	}
	for _, l := range c.Utilization.Limits {
		if l.Kind != "weekly_scoped" || l.Scope == nil || l.Scope.Model == nil || l.Scope.Model.Name == "" {
			continue
		}
		w := (&rawWindow{l.Percent, l.ResetsAt}).window("week", weekLength)
		w.Model = l.Scope.Model.Name
		r.Windows = append(r.Windows, w)
	}
	if e := c.Utilization.Extra; e != nil && e.Enabled && e.Used != nil && *e.Used > 0 {
		unit, scale := e.Currency, 100.0
		if unit == "" {
			unit = "USD"
		}
		if e.Decimals != nil {
			scale = math.Pow10(*e.Decimals)
		}
		r.Extra = &usage.Extra{Used: *e.Used / scale, Unit: unit}
		if e.Limit != nil {
			r.Extra.Limit = *e.Limit / scale
		}
	}
	return r
}

// planName turns "claude_team" into "Team".
func planName(orgType string) string {
	name := strings.ReplaceAll(strings.TrimPrefix(orgType, "claude_"), "_", " ")
	if name == "" {
		return ""
	}
	return strings.ToUpper(name[:1]) + name[1:]
}

// RefreshUsage has Claude Code fetch the usage again. Its /usage command saves the numbers
// ReadUsage reads and calls no model; what it prints is ignored.
func (h *Harness) RefreshUsage(ctx context.Context) (usage.Report, error) {
	if _, err := exec.LookPath("claude"); err != nil {
		return usage.Report{}, errors.New("claude is not on the PATH")
	}
	before := h.ReadUsage()
	if !before.HasNumbers() {
		if login, err := loginState(ctx); err != nil || login != usage.LoggedIn {
			return usage.Report{Login: login}, err
		}
	}
	runErr := usage.Command(ctx, "claude", "-p", "/usage", "--output-format", "json", "--no-session-persistence",
		"--strict-mcp-config", "--settings", `{"disableAllHooks":true}`).Run()
	after := h.ReadUsage()
	if after.HasNumbers() && after.ReadAt.After(before.ReadAt) {
		after.Login = usage.LoggedIn
		return after, nil
	}
	login, err := loginState(ctx)
	if err == nil && login != usage.LoggedIn {
		return usage.Report{Login: login}, nil
	}
	if runErr != nil {
		return usage.Report{Login: login}, fmt.Errorf("claude /usage: %w", runErr)
	}
	return usage.Report{Login: login}, errors.New("Claude Code saved no usage")
}

// loginState asks Claude Code which kind of account it runs on.
func loginState(ctx context.Context) (usage.Login, error) {
	// Logged out may exit non-zero, so the answer counts before the exit code does.
	out, runErr := usage.Command(ctx, "claude", "auth", "status", "--json").Output()
	var st struct {
		LoggedIn *bool  `json:"loggedIn"`
		Method   string `json:"authMethod"`
	}
	if err := json.Unmarshal(out, &st); err != nil || st.LoggedIn == nil {
		if runErr == nil {
			runErr = errors.New("unexpected answer")
		}
		return usage.LoginUnknown, fmt.Errorf("claude auth status: %w", runErr)
	}
	switch {
	case !*st.LoggedIn:
		return usage.LoggedOut, nil
	case st.Method != "claude.ai":
		return usage.NoPlan, nil
	}
	return usage.LoggedIn, nil
}

// LoginCommand implements harness.UsageProvider.
func (h *Harness) LoginCommand() *exec.Cmd { return exec.Command("claude", "auth", "login") }
