package attention

import (
	"github.com/thbits/naviClaude/internal/hookfile"
)

// hookMarker tags the hook commands naviClaude owns in settings.json.
const hookMarker = hookfile.Marker

// HookVersion is stamped after hookMarker in the Claude hook command.
const HookVersion = hookfile.ClaudeVersion

// hookEvents are the Claude Code events naviClaude registers, with matchers.
var hookEvents = hookfile.Claude("").Events

// SettingsPath is the user-level Claude Code settings file.
func SettingsPath() string { return hookfile.ClaudeSettingsPath() }

// HookCommand is the shell command registered for every Claude event.
func HookCommand(exe string) string { return hookfile.Claude(SettingsPath()).Command(exe) }

// InstallHooks registers (or re-points) Claude's hooks at path; the previous file is backed up.
func InstallHooks(path, exe string) error { return hookfile.Claude(path).Install(exe) }

// UninstallHooks removes naviClaude's entries from the Claude settings file at path.
func UninstallHooks(path string) error { return hookfile.Claude(path).Uninstall() }

// InstalledHooks lists the Claude events that carry a naviClaude hook, and the command for them.
func InstalledHooks(path string) (events []string, command string, err error) {
	return hookfile.Claude(path).Installed()
}
